package term

// Differential-testing harness against a real xterm.
//
// The xterm side runs under Xvfb inside a container (see the ptyd/bridge
// service) and is driven over TCP: every session is one xterm whose child
// process relays its pty to the server, so bytes written by this client are
// parsed by xterm exactly like a program's output, and xterm's replies come
// straight back. This file owns the client, the readback queries, and the
// Go-side models of what xterm reports:
//
//   - Cursor position: DSR/CPR (CSI 6 n). Both terminals answer
//     "\x1b[row;colR"; go-term's answer comes from parser.cprPos, so the
//     pending-wrap and origin-mode rules are the ones users see.
//   - Characters: DECRQCRA (CSI Pid;Pp;t;l;b;r * y) run with the xterm
//     resource checksumExtension: 23, under which xterm's checksum is a
//     plain 16-bit sum of raw UCS character codes; erased cells count as a
//     space; wide-character continuation cells count 0; combining marks
//     that do not compose are skipped; video attributes contribute nothing.
//     The same model is computed over the go-term grid by xdChecksum.
//   - Attributes: XTREPORTSGR (CSI t;l;b;r # |), which answers with the SGR
//     codes common to every cell of the rectangle; for 1x1 rects that is
//     the cell's own rendition. xdSGRCodes renders a go-term cell in the
//     same code vocabulary.
//
// The comparison protocol per test case: one xterm session is reset with
// RIS, the case bytes go to both terminals, then CPR + a full-screen
// checksum (+ XTREPORTSGR samples for SGR cases) are queried from xterm and
// mirrored in-process. Mismatches drill down: per-row checksums, then
// per-cell checksums (a 1x1 checksum is that cell's xterm-visible
// character), and per-cell SGR reports.
//
// Nothing here runs unless XTERM_DIFF_ADDR names the service, so an
// ordinary "go test ./..." is unaffected.

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// xdNormalize applies NFC composition to a cell's text. xterm composes a
// base plus combining mark into the precomposed code point when one exists
// (probed: "e" + U+0301 checksums as U+00E9), and NFC is the general model
// of that table. Sequences without a precomposed form keep their order; the
// caller then counts only the first rune, which is what xterm's checksum
// sees (the marks live in its per-cell combining buffer, which
// checksumExtension: 23 skips).
func xdNormalize(s string) string { return norm.NFC.String(s) }

const (
	// xdRows/xdCols is the geometry every differential case uses. Both
	// terminals must agree on it; the container session is spawned with the
	// same -geometry.
	xdRows = 24
	xdCols = 80

	// xdRIS is the inter-case reset. RIS is the only sequence that restores
	// modes, margins, tab stops, SGR, protection and the screen at once on
	// both sides; go-term also drops scrollback, as xterm does.
	xdRIS = "\x1bc"
)

// xdAddr returns the harness service address, or "" when the harness is
// disabled (XTERM_DIFF_ADDR unset).
func xdAddr() string { return os.Getenv("XTERM_DIFF_ADDR") }

// xdClient speaks the ptyd management protocol: one JSON object per line.
type xdClient struct {
	conn net.Conn
	rd   *bufio.Reader
}

func xdDial(addr string) (*xdClient, error) {
	conn, err := net.DialTimeout("tcp", addr, 10*1000*1000*1000)
	if err != nil {
		return nil, err
	}
	return &xdClient{conn: conn, rd: bufio.NewReader(conn)}, nil
}

// rpc sends one request object and reads one response line.
func (c *xdClient) rpc(req map[string]any) (map[string]any, error) {
	blob, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := c.conn.Write(append(blob, '\n')); err != nil {
		return nil, err
	}
	line, err := c.rd.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(line, &out); err != nil {
		return nil, err
	}
	if e, ok := out["error"]; ok {
		return nil, fmt.Errorf("ptyd: %v", e)
	}
	return out, nil
}

func (c *xdClient) ping() (string, error) {
	out, err := c.rpc(map[string]any{"cmd": "ping"})
	if err != nil {
		return "", err
	}
	return fmt.Sprint(out["xterm_version"]), nil
}

// xdSession is one xterm under test.
type xdSession struct {
	c   *xdClient
	sid int
	pid int // DECRQCRA request id, incremented per query
}

func (c *xdClient) newSession(cols, rows int, resources []string) (*xdSession, error) {
	out, err := c.rpc(map[string]any{
		"cmd": "new", "cols": cols, "rows": rows, "resources": resources,
	})
	if err != nil {
		return nil, err
	}
	sidF, ok := out["sid"].(float64)
	if !ok {
		return nil, fmt.Errorf("ptyd: no sid in %v", out)
	}
	return &xdSession{c: c, sid: int(sidF)}, nil
}

func (s *xdSession) kill() {
	_, _ = s.c.rpc(map[string]any{"cmd": "kill", "sid": s.sid})
}

// send writes raw bytes to the session's pty and reads xterm's replies
// until expect complete reply sequences were counted (or the timeouts hit
// when expect is 0: quiet-drain mode). It returns everything xterm wrote.
func (s *xdSession) send(data []byte, expect int, quietMs, maxMs int) ([]byte, error) {
	out, err := s.c.rpc(map[string]any{
		"cmd":      "send",
		"sid":      s.sid,
		"b64":      base64.StdEncoding.EncodeToString(data),
		"expect":   expect,
		"quiet_ms": quietMs,
		"max_ms":   maxMs,
	})
	if err != nil {
		return nil, err
	}
	b64, _ := out["b64"].(string)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// ---- readback queries -----------------------------------------------------

// xdQueryCPR asks for the cursor position.
func xdQueryCPR() []byte { return []byte("\x1b[6n") }

// xdQueryChecksum asks for the DECRQCRA checksum of a 1-based rectangle.
// The page parameter is always 0 (single page).
func (s *xdSession) xdQueryChecksum(top, left, bottom, right int) []byte {
	s.pid++
	return []byte(fmt.Sprintf("\x1b[%d;0;%d;%d;%d;%d*y",
		s.pid, top, left, bottom, right))
}

// xdQuerySGR asks for the SGR rendition common to a 1-based rectangle.
func xdQuerySGR(top, left, bottom, right int) []byte {
	return []byte(fmt.Sprintf("\x1b[%d;%d;%d;%d#|", top, left, bottom, right))
}

// xdParseCPR finds a CPR reply in a reply stream.
func xdParseCPR(out []byte) (row, col int, ok bool) {
	i := strings.Index(string(out), "\x1b[")
	for i >= 0 {
		rest := out[i+2:]
		j := 0
		r, n1 := xdParseInt(rest, &j, ';')
		if n1 {
			c, n2 := xdParseInt(rest, &j, 'R')
			if n2 && j <= len(rest) {
				return r, c, true
			}
		}
		next := strings.Index(string(out[i+1:]), "\x1b[")
		if next < 0 {
			return 0, 0, false
		}
		i += 1 + next
	}
	return 0, 0, false
}

// xdParseInt reads a decimal number stopped by stop or end of slice. The
// stop byte must be present: a reply cut off mid-parameter ("\x1b[12;34"
// with no R) is an incomplete transfer, not a valid smaller number.
func xdParseInt(b []byte, j *int, stop byte) (int, bool) {
	start := *j
	for *j < len(b) && b[*j] >= '0' && b[*j] <= '9' {
		*j++
	}
	if *j == start {
		return 0, false
	}
	if *j >= len(b) || b[*j] != stop {
		return 0, false
	}
	*j++ // consume the stop byte
	n, err := strconv.Atoi(string(b[start : *j-1]))
	if err != nil {
		return 0, false
	}
	return n, true
}

// xdFindChecksum locates the DECCKSR reply for pid: DCS pid ! ~ hex ST.
func xdFindChecksum(out []byte, pid int) (int, bool) {
	prefix := fmt.Sprintf("\x1bP%d!~", pid)
	i := strings.Index(string(out), prefix)
	if i < 0 {
		return 0, false
	}
	rest := out[i+len(prefix):]
	end := strings.Index(string(rest), "\x1b\\")
	if end < 0 {
		return 0, false
	}
	v, err := strconv.ParseInt(string(rest[:end]), 16, 64)
	if err != nil {
		return 0, false
	}
	return int(v), true
}

// xdFindSGR locates an XTREPORTSGR reply (CSI params m) and splits it into
// SGR code groups ("38:5:196" stays one group). ok is false when absent.
func xdFindSGR(out []byte) ([]string, bool) {
	s := string(out)
	i := strings.Index(s, "\x1b[")
	for i >= 0 {
		j := i + 2
		for j < len(s) && (s[j] == ';' || s[j] == ':' ||
			(s[j] >= '0' && s[j] <= '9')) {
			j++
		}
		if j < len(s) && s[j] == 'm' && j > i+2 {
			body := s[i+2 : j]
			if body == "" {
				return nil, true
			}
			groups := strings.Split(body, ";")
			// xterm always leads with a literal 0 (meaning "settings
			// relative to reset"); drop it so a default cell compares as
			// the empty set.
			if groups[0] == "0" {
				groups = groups[1:]
			}
			return groups, true
		}
		next := strings.Index(s[i+1:], "\x1b[")
		if next < 0 {
			return nil, false
		}
		i += 1 + next
	}
	return nil, false
}

// xdSGRSet normalizes a code list to a sorted, deduplicated set string for
// comparison and reporting.
func xdSGRSet(codes []string) string {
	if len(codes) == 0 {
		return "(default)"
	}
	out := append([]string(nil), codes...)
	sort.Strings(out)
	return strings.Join(out, ";")
}

// ---- Go-side models of xterm's reports ------------------------------------

// xdCellChar returns the character value xterm's checksum counts for one
// cell: the first rune of the cell text under NFC composition (above).
//
// The value is masked to 16 bits because xterm stores cells in an IChar
// that is only 16 bits wide unless it was built with --enable-wider-ichar,
// and the Debian build in the container was not (probed: U+1F1FA checksums
// as U+F1FA, and ptyx.h shows IChar = unsigned short when
// OPT_WIDER_ICHAR is off). The mask mirrors the reference build's storage;
// the truncation itself is an xterm build artifact, not a go-term
// difference, and the report says so.
func xdCellChar(g *grid, r, c int) rune {
	cell := g.row(r)[c]
	if cell.Width == 0 && cell.Ch == 0 {
		return 0 // wide-character continuation cell counts 0
	}
	text := string(cell.Ch)
	if cell.clusterID != 0 && int(cell.clusterID) < len(g.clusters) {
		text = g.clusters[cell.clusterID]
	}
	norm := xdNormalize(text)
	if norm == "" {
		return ' '
	}
	r0, _ := utf8.DecodeRuneInString(norm)
	if r0 == 0 {
		return 0
	}
	return r0 & 0xFFFF
}

// xdChecksum computes the checksumExtension: 23 DECRQCRA value xterm would
// report for a 1-based rectangle of the grid: a plain sum of the cells'
// xterm-visible characters (see xdCellChar), truncated to 16 bits.
// Erased go-term cells hold ' ' and count 32, matching xterm's
// not-drawn-cells-count-as-space rule under csNOTRIM.
func xdChecksum(g *grid, top, left, bottom, right int) int {
	sum := 0
	for r := top - 1; r <= bottom-1 && r < g.Rows; r++ {
		if r < 0 {
			continue
		}
		for c := left - 1; c <= right-1 && c < g.Cols; c++ {
			if c < 0 {
				continue
			}
			sum += int(xdCellChar(g, r, c))
		}
	}
	return sum & 0xFFFF
}

// xdColorCode renders a packed cell color in xterm's XTREPORTSGR
// vocabulary: ANSI 3x/9x, 38:5:N, or 38:2::R:G:B (xterm emits the empty
// sub-parameter before the channels). bright shifts the 3x range by the
// bold attribute on the foreground, as xterm's bold-colors mapping does.
func xdColorCode(packed uint32, fg bool, bold bool) (string, bool) {
	if packed == defaultColor {
		return "", false
	}
	if packed&0xFF000000 == colorRGB {
		r := (packed >> 16) & 0xFF
		gg := (packed >> 8) & 0xFF
		b := packed & 0xFF
		if fg {
			return fmt.Sprintf("38:2::%d:%d:%d", r, gg, b), true
		}
		return fmt.Sprintf("48:2::%d:%d:%d", r, gg, b), true
	}
	idx := int(packed & 0xFF)
	if fg && bold && idx < 8 {
		idx += 8 // xterm's bold shifts 30-37 onto 90-97
	}
	switch {
	case idx < 8:
		if fg {
			return strconv.Itoa(30 + idx), true
		}
		return strconv.Itoa(40 + idx), true
	case idx < 16:
		if fg {
			return strconv.Itoa(90 + idx - 8), true
		}
		return strconv.Itoa(100 + idx - 8), true
	default:
		if fg {
			return fmt.Sprintf("38:5:%d", idx), true
		}
		return fmt.Sprintf("48:5:%d", idx), true
	}
}

// xdSGRCodes renders one go-term cell's rendition as the set of SGR codes
// xterm would report for it, in the vocabulary probed on xterm #398:
//
//	1 bold   2 dim   3 italic   4 underline (any style)   5 blink
//	7 inverse   8 conceal   9 strike   53 overline
//	30-37/90-97 fg   40-47/100-107 bg   38:5:N / 48:5:N
//	38:2::R:G:B / 48:2::R:G:B
//
// Attributes xterm #398 does not carry at all (underline styles beyond
// plain, underline color 58, overline 53) still appear here, so a cell that
// uses them shows up as a difference — that is intended: the difference is
// real, and the report labels it.
func xdSGRCodes(g *grid, r, c int) []string {
	cell := g.row(r)[c]
	var codes []string
	if cell.Attrs&attrBold != 0 {
		codes = append(codes, "1")
	}
	if cell.Attrs&attrDim != 0 {
		codes = append(codes, "2")
	}
	if cell.Attrs&attrItalic != 0 {
		codes = append(codes, "3")
	}
	if cell.ULStyle != ulNone {
		codes = append(codes, "4")
	}
	if cell.Attrs&attrBlink != 0 {
		codes = append(codes, "5")
	}
	if cell.Attrs&attrInverse != 0 {
		codes = append(codes, "7")
	}
	if cell.Attrs&attrConceal != 0 {
		codes = append(codes, "8")
	}
	if cell.Attrs&attrStrikethrough != 0 {
		codes = append(codes, "9")
	}
	if cell.Attrs&attrOverline != 0 {
		codes = append(codes, "53")
	}
	bold := cell.Attrs&attrBold != 0
	if s, ok := xdColorCode(cell.FG, true, bold); ok {
		codes = append(codes, s)
	}
	if s, ok := xdColorCode(cell.BG, false, false); ok {
		codes = append(codes, s)
	}
	return codes
}

// ---- the per-case comparison ----------------------------------------------

// xdMismatch describes one detected divergence. sample holds the SGR
// sample cells the case compared, so a later replay of the same input
// can reproduce an attribute-only mismatch.
type xdMismatch struct {
	kind    string // "cursor", "chars" or "sgr"
	input   string // the test-case bytes (already reset-excluded)
	detail  string // human-readable comparison
	xCells  string // xterm view per differing cell, for the report
	goCells string // go-term view per differing cell, for the report
	sample  [][2]int
}

// xdRunCase drives both terminals with input (a reset is applied first to
// both) and compares cursor, characters and — for the sampled cells —
// attributes. sgrSample lists 0-based (row, col) positions to compare
// attributes on (typically cells the case wrote plus fixed probes).
// Each call consumes one xterm send round-trip; drill-down queries use
// more.
func xdRunCase(s *xdSession, g *grid, p *parser, input []byte,
	sgrSample [][2]int) *xdMismatch {

	// Both sides: reset, then the case bytes, then the readback queries in
	// one batch (xterm processes them in order, so the reply stream holds
	// CPR first, then the checksum, then SGR samples in order).
	//
	// Before the rectangle queries the mode state is normalized with
	// "\e[?6l\e[r\e[?69l": xterm maps DECRQCRA/XTREPORTSGR rectangle
	// coordinates through the active margins when DECOM or DECLRMM are set
	// (probed: with DECOM + a 5..10 region, a 1..24 row query measures only
	// rows 5..10), which would compare different physical rows. The
	// normalization only touches modes and the cursor — never cells — and
	// the CPR query runs before it, so the cursor comparison still sees
	// the case's own state. The same bytes are fed to go-term's parser so
	// both emulators see identical streams.
	const normalize = "\x1b[?6l\x1b[r\x1b[?69l"
	query := append([]byte(nil), input...)
	query = append(query, xdQueryCPR()...)
	query = append(query, []byte(normalize)...)
	query = append(query, s.xdQueryChecksum(1, 1, xdRows, xdCols)...)
	for _, rc := range sgrSample {
		query = append(query, xdQuerySGR(rc[0]+1, rc[1]+1, rc[0]+1, rc[1]+1)...)
	}

	g.Mu.Lock()
	p.Feed([]byte(xdRIS))
	p.Feed(input)
	// go-term's own CPR reply is captured through the same code path a
	// client would see, so pending-wrap and origin-mode handling apply.
	var goCPR []byte
	p.SetReplyHandler(func(b []byte) { goCPR = append(goCPR[:0], b...) })
	p.Feed(xdQueryCPR())
	p.Feed([]byte(normalize))
	g.Mu.Unlock()

	out, err := s.send(append([]byte(xdRIS), query...), 2+len(sgrSample), 400, 5000)
	if err != nil {
		return &xdMismatch{kind: "harness", input: xdQuote(input),
			detail: "xterm session error: " + err.Error()}
	}

	// --- cursor ---
	xr, xc, ok := xdParseCPR(out)
	if !ok {
		return &xdMismatch{kind: "harness", input: xdQuote(input),
			detail: "no CPR reply; raw=" + xdQuote(out)}
	}
	gr, gc, ok := xdParseCPR(goCPR)
	if !ok {
		return &xdMismatch{kind: "harness", input: xdQuote(input),
			detail: "no go-term CPR reply; raw=" + xdQuote(goCPR)}
	}
	if xr != gr || xc != gc {
		return &xdMismatch{
			kind:  "cursor",
			input: xdQuote(input),
			detail: fmt.Sprintf("cursor after input: xterm (%d,%d), "+
				"go-term (%d,%d)", xr, xc, gr, gc),
		}
	}

	// --- characters (full screen) ---
	xsum, ok := xdFindChecksum(out, s.pid)
	if !ok {
		return &xdMismatch{kind: "harness", input: xdQuote(input),
			detail: "no checksum reply; raw=" + xdQuote(out)}
	}
	g.Mu.Lock()
	gosum := xdChecksum(g, 1, 1, xdRows, xdCols)
	g.Mu.Unlock()
	if xsum != gosum {
		m := &xdMismatch{
			kind:  "chars",
			input: xdQuote(input),
			detail: fmt.Sprintf("full-screen checksum: xterm %04x, "+
				"go-term %04x", xsum, gosum),
		}
		xdDrillChars(s, g, m)
		return m
	}

	// --- attributes (sampled cells) ---
	// The SGR replies sit in the stream after CPR and the checksum, in
	// sample order; xdCompareSGRSamples walks them. The sample rides on
	// the mismatch so a replay can reproduce it.
	if m := xdCompareSGRSamples(s, g, input, sgrSample, out); m != nil {
		m.sample = sgrSample
		return m
	}
	return nil
}

// xdCompareSGRSamples walks the reply stream for the SGR samples. The
// stream layout is: CPR (CSI..R), checksum (DCS..ST), then one CSI..m per
// sample, in sample order.
func xdCompareSGRSamples(s *xdSession, g *grid, input []byte,
	sgrSample [][2]int, out []byte) *xdMismatch {

	// Advance past the CPR and checksum replies.
	scan := out
	if k := strings.Index(string(scan), "R"); k >= 0 {
		scan = scan[k+1:]
	}
	if k := strings.Index(string(scan), "\x1b\\"); k >= 0 {
		scan = scan[k+1:]
	}
	g.Mu.Lock()
	defer g.Mu.Unlock()
	for _, rc := range sgrSample {
		codes, ok := xdFindSGR(scan)
		if !ok {
			return &xdMismatch{kind: "harness", input: xdQuote(input),
				detail: "missing XTREPORTSGR reply; raw=" + xdQuote(out)}
		}
		// Advance scan past this reply for the next sample.
		if k := strings.Index(string(scan), "m"); k >= 0 {
			scan = scan[k+1:]
		}
		goCodes := xdSGRCodes(g, rc[0], rc[1])
		if xdSGRSet(codes) != xdSGRSet(goCodes) {
			return &xdMismatch{
				kind:  "sgr",
				input: xdQuote(input),
				detail: fmt.Sprintf("cell (row %d, col %d): xterm SGR %s, "+
					"go-term SGR %s", rc[0]+1, rc[1]+1,
					xdSGRSet(codes), xdSGRSet(goCodes)),
			}
		}
	}
	return nil
}

// xdDrillChars narrows a full-screen checksum mismatch to rows and cells,
// filling the mismatch's cell views. A 1x1 DECRQCRA value is that cell's
// xterm-visible character, so the xterm column can be decoded.
func xdDrillChars(s *xdSession, g *grid, m *xdMismatch) {
	// Per-row checksums.
	query := make([]byte, 0, xdRows*24)
	for r := 1; r <= xdRows; r++ {
		query = append(query, s.xdQueryChecksum(r, 1, r, xdCols)...)
	}
	out, err := s.send(query, xdRows, 400, 5000)
	if err != nil {
		m.detail += " [drill rows failed: " + err.Error() + "]"
		return
	}
	badRows := []int{}
	for r := 1; r <= xdRows; r++ {
		if v, ok := xdFindChecksum(out, s.pid-xdRows+r); ok {
			g.Mu.Lock()
			gv := xdChecksum(g, r, 1, r, xdCols)
			g.Mu.Unlock()
			if v != gv {
				badRows = append(badRows, r)
			}
		}
	}
	if len(badRows) == 0 {
		m.detail += " [row drill found no row mismatch — reply timing?]"
		return
	}

	// Per-cell checksums for the first two bad rows.
	var xCells, goCells []string
	for _, r := range badRows[:min(2, len(badRows))] {
		query = query[:0]
		for c := 1; c <= xdCols; c++ {
			query = append(query, s.xdQueryChecksum(r, c, r, c)...)
		}
		out, err := s.send(query, xdCols, 400, 5000)
		if err != nil {
			m.detail += " [drill cells failed: " + err.Error() + "]"
			return
		}
		g.Mu.Lock()
		row := append([]cell(nil), g.row(r-1)...)
		g.Mu.Unlock()
		for c := 1; c <= xdCols; c++ {
			v, ok := xdFindChecksum(out, s.pid-xdCols+c)
			if !ok {
				continue
			}
			gv := int(xdCellChar(g, r-1, c-1))
			if v != gv {
				xCells = append(xCells, fmt.Sprintf(
					"(%d,%d)=%q(U+%04X)", r, c, rune(v), v))
				goCells = append(goCells, fmt.Sprintf(
					"(%d,%d)=%q(U+%04X,w=%d)", r, c, rune(gv), gv,
					row[c-1].Width))
			}
		}
	}
	m.xCells = strings.Join(xCells, " ")
	m.goCells = strings.Join(goCells, " ")
}

// xdQuote renders bytes for a report: printable ASCII stays, everything
// else becomes its escape form.
func xdQuote(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c == 0x1B:
			sb.WriteString("\\e")
		case c == '\r':
			sb.WriteString("\\r")
		case c == '\n':
			sb.WriteString("\\n")
		case c == '\t':
			sb.WriteString("\\t")
		case c < 0x20 || c == 0x7F:
			fmt.Fprintf(&sb, "\\x%02x", c)
		case c < 0x80:
			sb.WriteByte(c)
		default:
			fmt.Fprintf(&sb, "\\x%02x", c)
		}
	}
	return sb.String()
}
