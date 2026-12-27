package term

// Deterministic differential generator and runner (see
// xtermdiff_harness_test.go for the transport and the readback models).
//
// Every case is a stream of small operations drawn from a seeded
// math/rand source keyed by (seed, case index), so case N is reproducible
// standalone. The op vocabulary follows the plan: cursor movement, erase,
// scroll regions and margins, insert/delete first, with SGR and wide
// characters mixed in afterwards. Anything that makes the terminal emit a
// reply on its own (DA, DSR, DECRQM, XTWINOPS, palette queries) is
// excluded: the harness owns the query traffic, and an uninvited reply
// would poison the reply counting on both sides.
//
// Environment:
//
//	XTERM_DIFF_ADDR   host:port of the ptyd service (unset: skip everything)
//	XTERM_DIFF_N      cases to run (default 10000)
//	XTERM_DIFF_START  first case index (default 0; shards the run)
//	XTERM_DIFF_SEED   generator seed (default 42, fixed)
//	XTERM_DIFF_OUT    report directory (default $TMPDIR/xterm-diff)

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// xdOp is one generator operation: the exact bytes and a short name for
// reports.
type xdOp struct {
	bytes []byte
	desc  string
}

func xdEnvInt(name string, def int) int {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// xdWidePool holds the wide and combining inputs. The multi-rune entries
// exercise grapheme clustering, NFC composition, VS16 and ZWJ, where
// go-term (UAX #29 clusters) and xterm (cells per code point) are known to
// model things differently.
var xdWidePool = []string{
	"世", "好", "テ", "Ａ", "😀", "🎮",
	"👨‍👩‍👧", "❤️", "e\u0301", "q\u0301",
	"é", "한", "♩", "Ω", "\U0001F1FA\U0001F1F8",
}

// xdSGRPool is the SGR vocabulary. xterm #398 lacks 4:x styles, 58 and 53
// (probed); go-term implements them, so cases using them surface as real
// attribute differences — that is the point.
var xdSGRPool = []string{
	"\x1b[0m", "\x1b[1m", "\x1b[2m", "\x1b[3m", "\x1b[4m", "\x1b[4:3m",
	"\x1b[4:2m", "\x1b[5m", "\x1b[7m", "\x1b[8m", "\x1b[9m", "\x1b[21m",
	"\x1b[22m", "\x1b[23m", "\x1b[24m", "\x1b[25m", "\x1b[28m", "\x1b[29m",
	"\x1b[30m", "\x1b[31m", "\x1b[32m", "\x1b[33m", "\x1b[34m", "\x1b[35m",
	"\x1b[36m", "\x1b[37m", "\x1b[39m",
	"\x1b[90m", "\x1b[91m", "\x1b[92m", "\x1b[93m", "\x1b[94m", "\x1b[95m",
	"\x1b[96m", "\x1b[97m",
	"\x1b[40m", "\x1b[41m", "\x1b[42m", "\x1b[43m", "\x1b[44m", "\x1b[45m",
	"\x1b[46m", "\x1b[47m", "\x1b[49m",
	"\x1b[100m", "\x1b[101m", "\x1b[102m", "\x1b[103m", "\x1b[104m",
	"\x1b[105m", "\x1b[106m", "\x1b[107m",
	"\x1b[53m", "\x1b[55m",
	"\x1b[1;31;44m", "\x1b[0;3;91m",
}

// xdGenCase builds case index i under the fixed seed. The op mix is
// weighted so that a screen usually carries content before an
// erase/scroll/margin op acts on it.
func xdGenCase(seed, i int) []xdOp {
	r := rand.New(rand.NewSource(int64(seed)*1000003 + int64(i)))
	ops := make([]xdOp, 0, 10)

	// Filler so later ops have content to act on.
	switch r.Intn(3) {
	case 0:
		ops = append(ops, xdOp{[]byte("\x1b#8"), "DECALN"})
	case 1:
		for k := 0; k < 2+r.Intn(3); k++ {
			ops = append(ops, xdOp{
				[]byte(fmt.Sprintf("\x1b[%d;%dH", 1+r.Intn(xdRows), 1+r.Intn(xdCols))),
				fmt.Sprintf("CUP %d,%d", 1+r.Intn(xdRows), 1+r.Intn(xdCols)),
			})
			ops = append(ops, xdText(r))
		}
	}

	n := 2 + r.Intn(7)
	for k := 0; k < n; k++ {
		roll := r.Intn(100)
		var op xdOp
		switch {
		case roll < 26: // text
			op = xdText(r)
		case roll < 48: // cursor movement
			op = xdCursorOp(r)
		case roll < 60: // erase
			op = xdEraseOp(r)
		case roll < 72: // scroll region + related motion
			op = xdScrollOp(r)
		case roll < 82: // margins and origin/autowrap modes
			op = xdMarginOp(r)
		case roll < 90: // insert/delete
			op = xdInsDelOp(r)
		case roll < 96: // SGR
			op = xdOp{[]byte(xdSGRPool[r.Intn(len(xdSGRPool))]), "SGR"}
			if r.Intn(2) == 0 {
				ops = append(ops, op)
				op = xdText(r)
			}
		default: // wide characters
			op = xdWideOp(r)
		}
		ops = append(ops, op)
	}
	return ops
}

// xdText emits a short printable word.
func xdText(r *rand.Rand) xdOp {
	const chars = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ0123456789 .-_/"
	n := 1 + r.Intn(10)
	var sb strings.Builder
	for k := 0; k < n; k++ {
		sb.WriteByte(chars[r.Intn(len(chars))])
	}
	return xdOp{[]byte(sb.String()), "text"}
}

// xdCursorOp emits a cursor-movement sequence, sometimes with parameters
// outside the screen to exercise clamping.
func xdCursorOp(r *rand.Rand) xdOp {
	big := r.Intn(8) == 0
	n := func(lo, hi int) int {
		if big {
			return lo + r.Intn(hi*2)
		}
		return r.Intn(hi)
	}
	switch r.Intn(13) {
	case 0:
		row, col := 1+r.Intn(xdRows+2), 1+r.Intn(xdCols+6)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%d;%dH", row, col)),
			fmt.Sprintf("CUP %d;%d", row, col)}
	case 1:
		v := n(0, 9)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dA", v)), fmt.Sprintf("CUU %d", v)}
	case 2:
		v := n(0, 9)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dB", v)), fmt.Sprintf("CUD %d", v)}
	case 3:
		v := n(0, 9)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dC", v)), fmt.Sprintf("CUF %d", v)}
	case 4:
		v := n(0, 9)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dD", v)), fmt.Sprintf("CUB %d", v)}
	case 5:
		v := 1 + r.Intn(xdCols+6)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dG", v)), fmt.Sprintf("CHA %d", v)}
	case 6:
		v := 1 + r.Intn(xdRows+2)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dd", v)), fmt.Sprintf("VPA %d", v)}
	case 7:
		v := r.Intn(6)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dE", v)), fmt.Sprintf("CNL %d", v)}
	case 8:
		v := r.Intn(6)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dF", v)), fmt.Sprintf("CPL %d", v)}
	case 9:
		row, col := 1+r.Intn(xdRows), 1+r.Intn(xdCols)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%d;%df", row, col)),
			fmt.Sprintf("HVP %d;%d", row, col)}
	case 10:
		switch r.Intn(4) {
		case 0:
			return xdOp{[]byte("\r"), "CR"}
		case 1:
			return xdOp{[]byte("\b"), "BS"}
		default:
			return xdOp{[]byte("\t"), "TAB"}
		}
	case 11:
		v := r.Intn(4)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dI", v)), fmt.Sprintf("CHT %d", v)}
	default:
		v := r.Intn(4)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dZ", v)), fmt.Sprintf("CBT %d", v)}
	}
}

func xdEraseOp(r *rand.Rand) xdOp {
	switch r.Intn(9) {
	case 0:
		return xdOp{[]byte("\x1b[J"), "ED 0"}
	case 1:
		return xdOp{[]byte("\x1b[1J"), "ED 1"}
	case 2:
		return xdOp{[]byte("\x1b[2J"), "ED 2"}
	case 3:
		return xdOp{[]byte("\x1b[3J"), "ED 3"}
	case 4:
		return xdOp{[]byte("\x1b[K"), "EL 0"}
	case 5:
		return xdOp{[]byte("\x1b[1K"), "EL 1"}
	case 6:
		return xdOp{[]byte("\x1b[2K"), "EL 2"}
	default:
		v := r.Intn(12)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dX", v)), fmt.Sprintf("ECH %d", v)}
	}
}

func xdScrollOp(r *rand.Rand) xdOp {
	switch r.Intn(11) {
	case 0, 1:
		t := r.Intn(xdRows + 2)
		b := r.Intn(xdRows + 2)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%d;%dr", t, b)),
			fmt.Sprintf("DECSTBM %d;%d", t, b)}
	case 2:
		return xdOp{[]byte("\x1bD"), "IND"}
	case 3:
		return xdOp{[]byte("\x1bM"), "RI"}
	case 4:
		return xdOp{[]byte("\x1bE"), "NEL"}
	case 5:
		return xdOp{[]byte("\n"), "LF"}
	case 6:
		return xdOp{[]byte("\x0b"), "VT"}
	case 7:
		return xdOp{[]byte("\x0c"), "FF"}
	case 8:
		v := 1 + r.Intn(5)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dS", v)), fmt.Sprintf("SU %d", v)}
	case 9:
		v := 1 + r.Intn(5)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dT", v)), fmt.Sprintf("SD %d", v)}
	default:
		v := 1 + r.Intn(5)
		if r.Intn(2) == 0 {
			return xdOp{[]byte(fmt.Sprintf("\x1b[%dL", v)), fmt.Sprintf("IL %d", v)}
		}
		return xdOp{[]byte(fmt.Sprintf("\x1b[%dM", v)), fmt.Sprintf("DL %d", v)}
	}
}

func xdMarginOp(r *rand.Rand) xdOp {
	switch r.Intn(10) {
	case 0:
		return xdOp{[]byte("\x1b[?6h"), "DECOM set"}
	case 1:
		return xdOp{[]byte("\x1b[?6l"), "DECOM reset"}
	case 2:
		return xdOp{[]byte("\x1b[?7h"), "DECAWM set"}
	case 3:
		return xdOp{[]byte("\x1b[?7l"), "DECAWM reset"}
	case 4:
		return xdOp{[]byte("\x1b[?69h"), "DECLRMM set"}
	case 5:
		return xdOp{[]byte("\x1b[?69l"), "DECLRMM reset"}
	case 6, 7:
		l := r.Intn(xdCols + 6)
		rr := r.Intn(xdCols + 6)
		return xdOp{[]byte(fmt.Sprintf("\x1b[%d;%ds", l, rr)),
			fmt.Sprintf("DECSLRM %d;%d", l, rr)}
	default:
		v := 1 + r.Intn(4)
		if r.Intn(2) == 0 {
			return xdOp{[]byte(fmt.Sprintf("\x1b[%d'}", v)),
				fmt.Sprintf("DECIC %d", v)}
		}
		return xdOp{[]byte(fmt.Sprintf("\x1b[%d'~", v)),
			fmt.Sprintf("DECDC %d", v)}
	}
}

func xdInsDelOp(r *rand.Rand) xdOp {
	v := r.Intn(10)
	if r.Intn(2) == 0 {
		return xdOp{[]byte(fmt.Sprintf("\x1b[%d@", v)), fmt.Sprintf("ICH %d", v)}
	}
	return xdOp{[]byte(fmt.Sprintf("\x1b[%dP", v)), fmt.Sprintf("DCH %d", v)}
}

func xdWideOp(r *rand.Rand) xdOp {
	s := xdWidePool[r.Intn(len(xdWidePool))]
	n := 1 + r.Intn(3)
	var sb strings.Builder
	for k := 0; k < n; k++ {
		sb.WriteString(s)
	}
	return xdOp{[]byte(sb.String()), "wide text"}
}

// TestXtermDiffDump is an investigation helper: it feeds the bytes in
// XTERM_DIFF_DUMP to the in-process emulator and prints the cursor plus
// every cell that is neither blank nor a DECALN 'E', so a difference's
// true landing spot can be compared with xterm's per-cell checksums.
func TestXtermDiffDump(t *testing.T) {
	dump := os.Getenv("XTERM_DIFF_DUMP")
	if dump == "" {
		t.Skip("XTERM_DIFF_DUMP not set")
	}
	g, p := newParserGrid(xdRows, xdCols)
	g.Mu.Lock()
	p.Feed([]byte(xdRIS))
	p.Feed([]byte(dump))
	g.Mu.Unlock()
	t.Logf("cursor after dump: row %d, col %d (0-based)", g.CursorR, g.CursorC)
	t.Logf("region: top %d bottom %d, origin %v, autowrap pending %v",
		g.Top, g.Bottom, g.OriginMode, g.CursorC == g.Cols)
	for r := 0; r < g.Rows; r++ {
		row := g.row(r)
		for c := 0; c < g.Cols; c++ {
			cell := row[c]
			if cell.Ch == ' ' || cell.Ch == 'E' {
				continue
			}
			text := string(cell.Ch)
			if cell.clusterID != 0 && int(cell.clusterID) < len(g.clusters) {
				text = g.clusters[cell.clusterID]
			}
			t.Logf("cell (%d,%d): U+%04X %q width=%d attrs=%#x fg=%#x bg=%#x",
				r+1, c+1, cell.Ch, text, cell.Width, cell.Attrs, cell.FG,
				cell.BG)
		}
	}
}

// xdSGRSample picks the cells whose attributes are compared for a case:
// fixed probes plus seeded random ones.
func xdSGRSample(seed, i int, r *rand.Rand) [][2]int {
	cells := [][2]int{{0, 0}, {5, 10}, {11, 39}, {23, 79}}
	for k := 0; k < 8; k++ {
		cells = append(cells, [2]int{r.Intn(xdRows), r.Intn(xdCols)})
	}
	return cells
}

// xdConcat joins a case's ops into the input stream.
func xdConcat(ops []xdOp) []byte {
	var out []byte
	for _, op := range ops {
		out = append(out, op.bytes...)
	}
	return out
}

// ---- environment validation -----------------------------------------------

// TestXtermDiffProbe is the go/no-go gate: it proves the readback channels
// work and that the Go-side models (checksum, SGR vocabulary, cursor)
// match what xterm actually reports, using streams whose outcomes are
// known. If this fails, no differential result can be trusted.
func TestXtermDiffProbe(t *testing.T) {
	addr := xdAddr()
	if addr == "" {
		t.Skip("XTERM_DIFF_ADDR not set; differential harness disabled")
	}
	c, err := xdDial(addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	ver, err := c.ping()
	if err != nil {
		t.Fatalf("ping: %v", err)
	}
	t.Logf("ptyd xterm version: %s", ver)

	s, err := c.newSession(xdCols, xdRows, []string{"XTerm*checksumExtension: 23"})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer s.kill()
	g, p := newParserGrid(xdRows, xdCols)

	// Each entry feeds both terminals the same stream and expects the
	// harness to find NO mismatch — the model check — while individual
	// raw readbacks assert the known xterm values. The sample cells make
	// each case also compare cell attributes, so the Go SGR model is
	// validated here, not only in the full differential run.
	type pc struct {
		name   string
		in     string
		sample [][2]int
	}
	sampleAt := func(cells ...[2]int) [][2]int { return cells }
	cases := []pc{
		{"plain A", "\x1b[2J\x1b[H\x1b[0m\x1b[1;1HA", sampleAt([2]int{0, 0})},
		{"text rows", "\x1b[2J\x1b[H\x1b[0mAB\rCD\x1b[3;3HEF",
			sampleAt([2]int{0, 0}, [2]int{2, 2})},
		{"wide lead/cont", "\x1b[2J\x1b[H\x1b[0m\x1b[1;1H世x",
			sampleAt([2]int{0, 0}, [2]int{0, 1})},
		{"combining NFC", "\x1b[2J\x1b[H\x1b[0m\x1b[1;1He\u0301x",
			sampleAt([2]int{0, 0})},
		{"non-composable mark", "\x1b[2J\x1b[H\x1b[0m\x1b[1;1Hq\u0301x",
			sampleAt([2]int{0, 0})},
		{"attrs no checksum effect", "\x1b[2J\x1b[H\x1b[0m\x1b[1;7;31;44mA",
			sampleAt([2]int{0, 0})},
		{"DECALN", "\x1b#8", sampleAt([2]int{0, 0})},
		{"pending wrap", "\x1b[2J\x1b[H\x1b[0m" + strings.Repeat("A", 80),
			sampleAt([2]int{0, 0})},
		{"scroll region", "\x1b[2J\x1b[H\x1b[0m\x1b[2;5r\x1b[3;1H\n\nx",
			sampleAt([2]int{0, 0})},
		{"margins", "\x1b[2J\x1b[H\x1b[0m\x1b[?69h\x1b[11;60s\x1b[1;1Habc",
			sampleAt([2]int{0, 0})},
		{"alt screen RIS exit",
			"\x1b[1;1HM\x1b[?1049h\x1b[1;1HA\x1bc\x1b[?1049l",
			sampleAt([2]int{0, 0})},
		{"insert delete", "\x1b[2J\x1b[H\x1b[0mabcdef\x1b[1;3H\x1b[2@",
			sampleAt([2]int{0, 0}, [2]int{0, 2})},
		// The erase runs under SGR 41, so the erased cell carries bg 41
		// in both terminals (BCE); X itself is written after SGR 0.
		{"SGR erase BCE", "\x1b[2J\x1b[H\x1b[0m\x1b[41m\x1b[2J\x1b[H\x1b[0mX",
			sampleAt([2]int{0, 0}, [2]int{2, 2})},
	}
	for _, cs := range cases {
		if m := xdRunCase(s, g, p, []byte(cs.in), cs.sample); m != nil {
			t.Errorf("%s: unexpected mismatch: %s | %s | xterm cells %s | "+
				"go cells %s", cs.name, m.kind, m.detail, m.xCells, m.goCells)
		}
	}

	// Raw readbacks with known values: model constants that the loop
	// above only exercises indirectly.
	s.xfer2(t, "\x1b[2J\x1b[H")
	if v, ok := s.checksum1(t, 1, 1); !ok || v != 0x20 {
		t.Errorf("erased cell checksum = %#x, want 0x20", v)
	}
	s.xfer2(t, "\x1b[1;1H世")
	if v, ok := s.checksum1(t, 1, 1); !ok || v != 0x4E16 {
		t.Errorf("wide lead checksum = %#x, want 0x4E16", v)
	}
	if v, ok := s.checksum1(t, 1, 2); !ok || v != 0 {
		t.Errorf("wide continuation checksum = %#x, want 0", v)
	}
	// Bold + ANSI color maps to the bright range in xterm's report.
	s.xfer2(t, "\x1b[0m\x1b[H\x1b[1;30mZ")
	out, err := s.send(xdQuerySGR(1, 1, 1, 1), 1, 400, 3000)
	if err != nil {
		t.Fatalf("sgr query: %v", err)
	}
	if codes, ok := xdFindSGR(out); !ok {
		t.Errorf("no SGR reply for bold+30: %q", xdQuote(out))
	} else if xdSGRSet(codes) != "1;90" {
		// The Go model (xdColorCode) maps bold + ANSI 30-37 onto the
		// bright 90-97 range, matching xterm's bold-colors behavior.
		// A different reply means the model no longer matches xterm.
		t.Errorf("bold+30 SGR model mismatch: xterm reports %s, model says "+
			"1;90", xdSGRSet(codes))
	}
	// DECIC/DECDC support probe (informational).
	s.xfer2(t, "\x1b[0m\x1b[2J\x1b[Habc\rdef")
	before, _ := s.checksum1(t, 1, 1)
	s.xfer2(t, "\x1b[1;1H\x1b[2'}")
	after, _ := s.checksum1(t, 1, 1)
	t.Logf("DECIC: checksum before=%#x after=%#x (changed=%v)",
		before, after, before != after)
}

// xfer2 feeds raw bytes with quiet draining (probe helper).
func (s *xdSession) xfer2(t *testing.T, data string) {
	t.Helper()
	if _, err := s.send([]byte(data), 0, 250, 3000); err != nil {
		t.Fatalf("send %q: %v", data, err)
	}
}

// checksum1 reads the checksum of one 1-based cell (probe helper).
func (s *xdSession) checksum1(t *testing.T, row, col int) (int, bool) {
	t.Helper()
	out, err := s.send(s.xdQueryChecksum(row, col, row, col), 1, 400, 3000)
	if err != nil {
		t.Fatalf("checksum query: %v", err)
	}
	return xdFindChecksum(out, s.pid)
}

// ---- the differential run --------------------------------------------------

// xdiffFailure records one failing case before shrinking.
type xdiffFailure struct {
	index int
	ops   []xdOp
	m     *xdMismatch
}

func TestXtermDiffDifferential(t *testing.T) {
	addr := xdAddr()
	if addr == "" {
		t.Skip("XTERM_DIFF_ADDR not set; differential harness disabled")
	}
	n := xdEnvInt("XTERM_DIFF_N", 10000)
	start := xdEnvInt("XTERM_DIFF_START", 0)
	seed := xdEnvInt("XTERM_DIFF_SEED", 42)

	c, err := xdDial(addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	ver, err := c.ping()
	if err != nil {
		t.Fatalf("ping: %v", err)
	}
	t.Logf("xterm: %s; seed %d, cases %d..%d", ver, seed, start, start+n-1)

	s, err := c.newSession(xdCols, xdRows, []string{"XTerm*checksumExtension: 23"})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer func() { s.kill(); _ = c.conn.Close() }()
	g, p := newParserGrid(xdRows, xdCols)

	var failures []xdiffFailure
	for i := start; i < start+n; i++ {
		if (i-start)%500 == 499 {
			// Hygiene respawn: bounds any leak or drift a long-lived
			// xterm might accumulate.
			s.kill()
			s, err = c.newSession(xdCols, xdRows,
				[]string{"XTerm*checksumExtension: 23"})
			if err != nil {
				t.Fatalf("respawn at case %d: %v", i, err)
			}
			g.Mu.Lock()
			p.Feed([]byte(xdRIS))
			g.Mu.Unlock()
		}
		ops := xdGenCase(seed, i)
		input := xdConcat(ops)
		r := rand.New(rand.NewSource(int64(seed)*1000003 + int64(i)))
		sample := xdSGRSample(seed, i, r)

		m := xdRunCase(s, g, p, input, sample)
		if m != nil {
			failures = append(failures, xdiffFailure{index: i, ops: ops, m: m})
			if len(failures) <= 5 || len(failures)%50 == 0 {
				t.Logf("case %d: %s mismatch: %s", i, m.kind, m.detail)
			}
		}
	}
	t.Logf("ran %d cases: %d mismatched (%.2f%%)", n, len(failures),
		100*float64(len(failures))/float64(n))

	families := xdDedupe(t, s, g, p, failures)
	xdWriteReport(t, ver, seed, start, n, len(failures), families, failures)
}

// xdFamily buckets a failure into a semantic difference family from the
// mismatch kind plus what the input contains. Buckets drive dedupe: one
// representative per (kind, family) is shrunk for the canonical minimal
// reproducer and every other failure attributes to its bucket. "other"
// means unexplained by the known families and is shrunk as a candidate
// new family (capped, since pathological inputs must not dominate).
func xdFamily(kind string, input []byte) string {
	s := string(input)
	hasZWJ := strings.Contains(s, "\xe2\x80\x8d")
	hasVS16 := strings.Contains(s, "\xef\xb8\x8f")
	hasRI := strings.Contains(s, "\xf0\x9f\x87")
	has3J := strings.Contains(s, "\x1b[3J")
	hasIL := xdHasCSI(input, 'L')
	hasDL := xdHasCSI(input, 'M')
	stbmBad := false
	for _, m := range stbmParamRe.FindAllStringSubmatch(s, -1) {
		t, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		if t >= b || b > xdRows || t < 1 {
			stbmBad = true
		}
	}
	switch kind {
	case "cursor":
		switch {
		case hasVS16:
			return "vs16-width"
		case hasZWJ:
			return "zwj-cluster"
		case stbmBad:
			return "stbm-invalid"
		case hasIL || hasDL:
			return "ildl-column"
		}
	case "chars":
		switch {
		case has3J:
			return "ed3-screen"
		case hasRI:
			return "ri-cluster"
		case hasVS16:
			return "vs16-width"
		case hasZWJ:
			return "zwj-cluster"
		case stbmBad:
			return "stbm-invalid"
		case hasIL || hasDL:
			return "ildl-column"
		}
	case "sgr":
		// xterm #398 lacks styled underlines (4:x), underline color (58)
		// and overline (53) entirely - inputs using them are their own
		// family, distinct from erased-cell attribute retention.
		if strings.Contains(s, "\x1b[4:") || strings.Contains(s, "\x1b[53") ||
			strings.Contains(s, "\x1b[58") {
			return "sgr-unsupported-in-xterm"
		}
		return "sgr-blank-attrs"
	}
	return "other"
}

// stbmParamRe matches every two-parameter DECSTBM in a case.
var stbmParamRe = regexp.MustCompile(`\x1b\[(\d*);(\d*)r`)

// xdHasCSI reports whether the input contains CSI <digits> <final>.
func xdHasCSI(input []byte, final byte) bool {
	s := string(input)
	i := 0
	for {
		k := strings.Index(s[i:], "\x1b[")
		if k < 0 {
			return false
		}
		i += k + 2
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > i && j < len(s) && s[j] == final {
			return true
		}
		i = j
	}
}

// xdDedupe groups failures into semantic families (xdFamily), shrinks one
// representative per family for the canonical minimal reproducer, and
// attributes every failure to its family. Known families collapse on their
// (kind, family) key. Unexplained failures ("other") each get their own
// entry — distinct unknown defects must not hide behind one bucket — and
// only those are capped, so pathological inputs cannot dominate the run.
func xdDedupe(t *testing.T, s *xdSession, g *grid, p *parser,
	failures []xdiffFailure) []*xdDiffFamily {

	fams := map[string]*xdDiffFamily{}
	var order []*xdDiffFamily
	othersShrunk := 0
	for _, f := range failures {
		fam := xdFamily(f.m.kind, xdConcat(f.ops))
		key := f.m.kind + "|" + fam
		if fam == "other" {
			// Every unexplained failure is its own candidate family.
			key = fmt.Sprintf("%s|other-%d", f.m.kind, othersShrunk+1)
		}
		if d, ok := fams[key]; ok {
			d.seenIn = append(d.seenIn, f.index)
			continue
		}
		if fam == "other" && othersShrunk >= 25 {
			// Known families are never capped; only unexplained ones are.
			continue
		}
		if fam == "other" {
			othersShrunk++
		}
		d := &xdDiffFamily{
			kind:     f.m.kind,
			family:   fam,
			seenIn:   []int{f.index},
			rawInput: f.m.input,
			rep:      f,
		}
		fams[key] = d
		order = append(order, d)
	}
	// Shrink the representative that created each family and re-run the
	// minimal form for its own detail and drill-down views. The failing
	// SGR sample cells ride along, or an attribute-only mismatch could
	// not reproduce during shrinking.
	for _, d := range order {
		pick := d.rep
		minOps := xdShrink(t, s, g, p, pick.ops, pick.m.kind, pick.m.sample)
		d.minOps = minOps
		d.minInput = xdQuote(xdConcat(minOps))
		if m := xdRunCase(s, g, p, xdConcat(minOps), pick.m.sample); m != nil &&
			m.kind == d.kind {
			d.minDetail = m.detail
			d.xCells = m.xCells
			d.goCells = m.goCells
			d.shrunk = true
		} else {
			d.minDetail = pick.m.detail
			d.xCells = pick.m.xCells
			d.goCells = pick.m.goCells
			d.minInput = pick.m.input
			d.minOps = pick.ops
			d.shrunk = false
		}
	}
	return order
}

// xdDiffFamily is one semantic difference family.
type xdDiffFamily struct {
	kind      string
	family    string
	minOps    []xdOp
	minInput  string
	minDetail string
	xCells    string
	goCells   string
	seenIn    []int
	shrunk    bool
	rawInput  string
	// rep is the failure that created the family; the shrinker runs on
	// it, not on any later failure that joined the same bucket.
	rep xdiffFailure
}

// xdShrink greedily removes ops while the same mismatch kind reproduces on
// a reset state, then tries bare (parameter-less) forms of the remaining
// CSI ops. It is a one-pass ddmin: good enough to expose the operative
// sequence, and cheap. sample is the failing case's SGR sample cells; they
// must be compared, or an attribute-only mismatch can never reproduce.
func xdShrink(t *testing.T, s *xdSession, g *grid, p *parser, ops []xdOp,
	kind string, sample [][2]int) []xdOp {

	repro := func(ops []xdOp) bool {
		m := xdRunCase(s, g, p, xdConcat(ops), sample)
		return m != nil && m.kind == kind
	}
	cur := append([]xdOp(nil), ops...)
	changed := true
	for changed {
		changed = false
		for i := 0; i < len(cur); i++ {
			if len(cur) <= 1 {
				break
			}
			cand := append([]xdOp{}, cur[:i]...)
			cand = append(cand, cur[i+1:]...)
			if repro(cand) {
				cur = cand
				changed = true
				break
			}
		}
	}
	// Parameter simplification: strip trailing parameters from CSI ops by
	// re-emitting "\x1b[" + final byte when the op's bytes allow it.
	simplified := append([]xdOp(nil), cur...)
	for i, op := range simplified {
		b := op.bytes
		if len(b) >= 3 && b[0] == 0x1B && b[1] == '[' {
			// Find the final byte: last byte not in 0x30-0x3F range.
			fin := -1
			for k := len(b) - 1; k >= 2; k-- {
				if b[k] < 0x30 || b[k] > 0x3F {
					fin = k
					break
				}
			}
			if fin > 2 {
				bare := append([]byte{0x1B, '['}, b[fin])
				cand := append([]xdOp(nil), simplified...)
				cand[i] = xdOp{bare, op.desc + " (bare)"}
				if repro(cand) {
					simplified = cand
				}
			}
		}
	}
	return simplified
}

// xdWriteReport dumps the run's numbers, every raw failure, and every
// difference family with its canonical minimal reproducer.
func xdWriteReport(t *testing.T, ver string, seed, start, n, rawFails int,
	families []*xdDiffFamily, failures []xdiffFailure) {

	dir := os.Getenv("XTERM_DIFF_OUT")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "xterm-diff")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("report dir: %v", err)
	}
	type famRow struct {
		Kind      string `json:"kind"`
		Family    string `json:"family"`
		Cases     int    `json:"cases"`
		MinInput  string `json:"min_input"`
		Detail    string `json:"detail"`
		XtermView string `json:"xterm_view,omitempty"`
		GoView    string `json:"go_view,omitempty"`
		Shrunk    bool   `json:"shrunk"`
		SeenIn    []int  `json:"seen_in"`
	}
	type failRow struct {
		Index  int    `json:"i"`
		Kind   string `json:"kind"`
		Family string `json:"family"`
		Input  string `json:"input"`
		Detail string `json:"detail"`
	}
	rep := struct {
		Xterm    string    `json:"xterm"`
		Seed     int       `json:"seed"`
		Start    int       `json:"start"`
		Cases    int       `json:"cases"`
		RawFails int       `json:"raw_failures"`
		Families []famRow  `json:"families"`
		Failures []failRow `json:"failures"`
	}{ver, seed, start, n, rawFails, nil, nil}
	for _, d := range families {
		rep.Families = append(rep.Families, famRow{
			Kind: d.kind, Family: d.family, Cases: len(d.seenIn),
			MinInput: d.minInput, Detail: d.minDetail,
			XtermView: d.xCells, GoView: d.goCells, Shrunk: d.shrunk,
			SeenIn: d.seenIn,
		})
	}
	for _, f := range failures {
		rep.Failures = append(rep.Failures, failRow{
			Index: f.index, Kind: f.m.kind,
			Family: xdFamily(f.m.kind, xdConcat(f.ops)),
			Input:  f.m.input, Detail: f.m.detail,
		})
	}
	blob, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := filepath.Join(dir, "report.json")
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("report: %s", path)
	for i, d := range families {
		t.Logf("family %d [%s/%s] %d cases: input=%s | %s",
			i+1, d.kind, d.family, len(d.seenIn), d.minInput, d.minDetail)
		if d.xCells != "" || d.goCells != "" {
			t.Logf("    xterm: %s", d.xCells)
			t.Logf("    go-term: %s", d.goCells)
		}
	}
}
