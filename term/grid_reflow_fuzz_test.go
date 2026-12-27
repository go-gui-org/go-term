package term

// FuzzReflowPreservation: no sequence of resizes may lose or reorder text.
//
// The target drives a main-screen grid with append-only writes — plain text,
// SGR colors and attributes, OSC 8 links, explicit newlines, wide glyphs,
// combining and emoji clusters, tabs, OSC 133 marks and Kitty image
// placements — plus a random series of resizes (including 1-row and
// 1-column targets), with fresh writes between resizes. After every resize
// the logical lines of scrollback plus screen are compared with the text
// before it. A logical line is the wrapped physical rows joined, with
// trailing default blanks trimmed. The cursor must stay on the same
// character, and marks and images must stay on the same text. Cells are
// compared whole (glyph, cluster, colors, attributes, link, underline), the
// LinkID and clusterID a surviving cell carries are also resolved through
// the grid's link and cluster tables so a lost or rewritten entry fails,
// and the raw cursor must stay inside the grid.
//
// Every case where the reflow loses or changes content BY DESIGN, read from
// term/grid_reflow.go. The test allows exactly these cases, each as
// narrowly as possible:
//
//  1. Scrollback cap trim — grid_reflow.go:524-527. Re-wrapped scrollback
//     rows beyond g.ScrollbackCap drop from the front, oldest first, which
//     can cut the oldest logical line mid-line. Allowance: exactly the
//     expected suffix of rows survives; rfExpectAfter computes it, so a
//     drop that is bigger or smaller than the cap forces is a failure.
//  2. maxReflowRows cap — grid_reflow.go:174-178 and :279-287. Above
//     200_000 content rows the oldest rows drop before the reflow runs.
//     Unreachable here: cap (200) plus the live-row bound (40) keeps the
//     total far below the constant, so no allowance is needed.
//  3. Alt screen crop — grid_reflow.go:687-697 through reflowBuffer
//     (:9-35), which keeps only the top-left intersection and clamps the
//     cursor. The fuzz never enters the alt screen, so the case cannot
//     arise.
//  4. Wide glyphs in a 1-column grid — grid_reflow.go:143-150 (with the
//     continuation cells skipped at :135-137). A Width==2 head narrows to
//     Width==1 and no continuation cell is emitted; the glyph and its
//     attributes survive. Allowance: only when newCols == 1, and only the
//     width and continuation change (rfRewrapCells mirrors it).
//  5. Trailing default blanks trimmed — grid_reflow.go:460-463, with the
//     cursor-column preservation at :465-467. Both sides of the comparison
//     trim the same cells, so the case is invisible to the check.
//  6. Wide-guard mid-line blank trim — grid_reflow.go:451-458. A wrapped
//     row whose successor starts with a Width==2 cell loses all its
//     trailing default blanks — written spaces included, which are
//     indistinguishable from padding. The blanks drop mid-line, and every
//     cursor, mark and graphics offset after them — computed in old columns
//     at :384 and :555 without subtracting the trimmed count — lands up to
//     that many cells deeper, clamped to the line's end (:498-506,
//     :555-556). Allowance: rfExpectAfter removes exactly those runs before
//     re-wrapping and uses the code's unadjusted offsets, so any drift is
//     bounded by the trimmed count by construction.
//  7. Rows below the cursor cropped — grid_reflow.go:509-513 together with
//     :515-520 and :570-577, acknowledged at :217-220 ("off the bottom of
//     the live buffer"). liveStart pins the cursor's row as the last live
//     row (or the top of the screen when the cursor sits that high), so
//     content rows strictly below the cursor's row that do not fit the
//     live window drop. Content below the cursor row is reachable here
//     through: never-written blank rows; the cursor line's own continuation
//     after the cursor column (a newline under an active SGR scrolls in
//     attributed blanks while the cursor waits on the fresh row, and a
//     re-wrap can park the cursor mid-line); and the tail an image blanking
//     splits off the cursor's line (addGraphicCells clears RowWrapped on
//     covered rows, grid_graphics.go:529). Allowance: the simulation cuts
//     the retained row range at liveEnd exactly, so the cursor's line may
//     survive as a prefix cut at its row and the lines below it may drop;
//     trailing EMPTY logical lines may drop or appear (:565-568 pre-fills
//     new rows with defaults). Everything else must match cell for cell.
//  8. Pending-wrap cursor anchored to the last glyph — grid_reflow.go:
//     376-385 (effectiveCursorC clamp) and :498-506 (clamp to the
//     re-wrapped line's end). The cursor stays on the same character; the
//     clamps are part of the expected computation, not an extra allowance.
//
//     Known fidelity gap, found by review and reported rather than assumed:
//     the landing formula turns the old cell offset into a grid position by
//     dividing by newCols (grid_reflow.go:498-506), which assumes every
//     re-wrapped row holds newCols content cells. A row that rewrapLine
//     padded (grid_reflow.go:152-158) breaks that correspondence, and the
//     cursor can land on different text. Minimal case: a 4-column grid,
//     write "a界b" (pending wrap, anchor 'b'), resize to 2 columns — the
//     line re-wraps to [a,blank] / [界,cont] / [b,blank] and the cursor
//     lands on row 1, column 1: the continuation half of 界, not 'b' at
//     row 2, column 0. The check below verifies the designed landing
//     position exactly, so it accepts this divergence; anything the
//     formula does not produce still fails.
//  9. Tracked rows dropped with their content — grid_reflow.go:540-561,
//     applied by remapMarks (grid_mark.go:138-153) and remapGraphics
//     (grid_graphics.go:159-176). Marks and images on rows the cap dropped
//     (case 1) disappear. Allowance: the expected survivor set and rows are
//     exact; a mark or image on a surviving row must keep its text.
// 10. mark.Col is not remapped — grid_mark.go:17-27. Deliberate: after a
//     resize the column may point at the wrong place ("a cosmetically
//     wrong notification body, never a wrong span"). Mark columns are not
//     compared.
//
// Scrollback disabled (ScrollbackCap == 0) is also designed loss — every
// scrolled row drops, scrollback.go:106-115 and :134-137 — but this fuzz
// runs with a positive cap. The incremental trim at grid_reflow.go:487-493
// is subsumed by the final cap trim for every positive cap: both keep the
// same suffix of rows anchored at the cursor's row (the incremental trim
// only ever removes oldest rows, and the final retention window reaches
// back no further than max(newRows+cap, 2*newRows) rows before the cursor
// line), so the simulation models only the final trim.
//
// Anything else — a lost or reordered cell, a mid-line change outside the
// wide-guard trim, a cursor or mark that lands on different text — fails
// the test, and the fuzzer minimizes the input to a small reproducer.

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

const (
	// reflowFuzzCap is the scrollback cap the fuzz grid runs with. Small
	// enough that cap eviction is exercised on 1-column re-wraps, far above
	// anything case 2 (maxReflowRows) could reach.
	reflowFuzzCap = 200
	// reflowFuzzMaxInput caps the decoded program so one fuzz iteration
	// stays bounded in feed and comparison cost.
	reflowFuzzMaxInput = 8192
	// Bounds for resize targets. rows >= 1 and cols >= 1 keep 1-row and
	// 1-column grids in reach; both stay far under MaxGridDim.
	reflowFuzzMaxRows = 40
	reflowFuzzMaxCols = 100
)

// Op encoding. Bytes >= 0x20 are literal text fed verbatim; bytes < 0x20
// are ops, each consuming the operand bytes shown. Truncated operands end
// the program.
const (
	rfOpResize    = 0x00 // 2 operands: rows-1, cols-1 (mod the bounds)
	rfOpSGR       = 0x01 // 1 operand: SGR snippet selector
	rfOpLinkOpen  = 0x02 // 1 operand: URL selector
	rfOpLinkClose = 0x03 // 0 operands
	rfOpNewline   = 0x04 // 1 operand: count-1 of "\r\n" pairs (1..8)
	rfOpMark      = 0x05 // 1 operand: OSC 133 selector
	rfOpImage     = 0x06 // 1 operand: Kitty placement selector
	rfOpCluster   = 0x07 // 1 operand: cluster snippet selector
	rfOpSpaces    = 0x08 // 1 operand: count-1 spaces (1..64)
	rfOpTab       = 0x09 // 1 operand: count-1 tabs (1..4)
	rfOpWide      = 0x0A // 1 operand: count-1 of U+754C (1..16)
	// 0x0B..0x1F are reserved and skipped.
)

var reflowFuzzSGR = []string{
	"\x1b[0m",
	"\x1b[1m",
	"\x1b[31m",
	"\x1b[42m",
	"\x1b[38;5;123m",
	"\x1b[48;2;10;20;30m",
	"\x1b[3;4:3;58;2;9;9;9m",
	"\x1b[7m",
	"\x1b[9;5m",
	"\x1b[38;2;255;0;255;48;5;17m",
	"\x1b[8m", // conceal: rendering-only, the text must survive reflow
	"\x1b[1;2;3;4;7;9m",
	"\x1b[39;49m",
}

var reflowFuzzURLs = []string{
	"https://go-gui.org/",
	"https://example.com/a",
	"file:///tmp/reflow-fuzz",
}

var reflowFuzzCluster = []string{
	"世界語你好", // CJK wide glyphs
	"\U0001F468\u200D\U0001F469\u200D\U0001F467", // ZWJ family cluster
	"\U0001F1FA\U0001F1F8",                       // regional-indicator flag
	"e\u0301\u0327x",                             // combining marks
	"\u0930\u094D\u092F\u093E",                   // Brahmic conjunct
	"\u2695\uFE0F!",                              // variation selector 16
	"\U0001F44D\U0001F3FD",                       // emoji plus skin tone
	"äöüß",                                       // two-byte UTF-8
	"\U0001F600\U0001F601\U0001F602",             // emoji run
	"a\u0300b\u0301c\u0302",                      // combining marks over text
}

var reflowFuzzMarkOSC = []string{
	"\x1b]133;A\x07",
	"\x1b]133;B\x07",
	"\x1b]133;C\x07",
	"\x1b]133;D;0\x07",
}

var reflowFuzzImages = []string{
	"\x1b_Ga=T,f=100,i=1,q=2,c=3,r=2;" + png1x1Base64 + "\x1b\\",
	"\x1b_Ga=T,f=100,i=2,q=2,c=1,r=1;" + png1x1Base64 + "\x1b\\",
	"\x1b_Ga=T,f=100,i=3,q=2,C=1,c=2,r=2;" + png1x1Base64 + "\x1b\\",
	"\x1b_Ga=T,f=100,i=1,q=2;" + png1x1Base64 + "\x1b\\",
}

// ---------------------------------------------------------------------------
// State capture
// ---------------------------------------------------------------------------

// rfRowSnap is one physical content row: a scrollback row or a live row.
type rfRowSnap struct {
	cells   []cell
	wrapped bool
}

// rfLineSnap is one logical line in both shapes the property needs.
type rfLineSnap struct {
	// content is the objective's logical line: the wrapped rows joined,
	// trailing default blanks trimmed.
	content []cell
	// lineCells is the reflow pipeline's join (grid_reflow.go:447-470):
	// content minus the wide-guard blank runs (case 6), plus the blanks
	// kept for a cursor on the line's last row (case 5's :465-467). This
	// is what rewrapLine re-wraps, so the expectation is computed from it.
	lineCells []cell
	// e2 counts the wide-guard trims that built lineCells (for reports).
	e2 int
	// raw is the rows joined verbatim (for reports).
	raw []cell
}

// rfSnap is a full snapshot of everything the property covers.
type rfSnap struct {
	rows      []rfRowSnap
	lines     []rfLineSnap
	lineStart []int // first content row of each line
	lineRowsN []int // physical row count of each line
	rowLine   []int // line index of each content row
	cursorRow int   // content row of the cursor
	cursorCol int   // raw CursorC; == cols encodes a pending wrap
	// cursorRawR/C are the unclamped cursor values. rfCompare fails when
	// they sit outside the grid, so an out-of-range cursor cannot hide
	// behind the clamp the line math applies.
	cursorRawR int
	cursorRawC int
	marks      []mark
	graphics   []graphic
	cols       int
	liveRows   int
	sbLen      int
	// linkText/clusterText resolve every LinkID/clusterID the snapshot's
	// cells reference through the grid's tables. Comparing them catches
	// losing or rewriting the entry behind an unchanged ID, which the
	// cell-value comparison alone cannot see.
	linkText    map[uint16]string
	clusterText map[uint16]string
}

// rfCapture snapshots a grid. Caller holds g.Mu.
func rfCapture(g *grid) rfSnap {
	s := rfSnap{cols: g.Cols, liveRows: g.Rows, sbLen: g.Scrollback.Len()}
	s.rows = make([]rfRowSnap, 0, s.sbLen+g.Rows)
	for i := 0; i < s.sbLen; i++ {
		s.rows = append(s.rows, rfRowSnap{
			cells:   append([]cell(nil), g.Scrollback.Row(i)...),
			wrapped: g.Scrollback.Wrapped(i),
		})
	}
	for r := 0; r < g.Rows; r++ {
		w := r < len(g.RowWrapped) && g.RowWrapped[r]
		s.rows = append(s.rows, rfRowSnap{
			cells:   append([]cell(nil), g.row(r)...),
			wrapped: w,
		})
	}
	cursorPhys := s.sbLen + clamp(g.CursorR, 0, g.Rows-1)

	s.rowLine = make([]int, len(s.rows))
	for i := 0; i < len(s.rows); {
		j := i
		for j < len(s.rows)-1 && s.rows[j].wrapped {
			j++
		}
		var ln rfLineSnap
		for k := i; k <= j; k++ {
			row := s.rows[k].cells
			trimTo := len(row)
			if k < j {
				next := s.rows[k+1].cells
				if len(next) > 0 && next[0].Width == 2 {
					// Wide-guard trim, grid_reflow.go:451-458.
					cut := trimTo
					for cut > 0 && isDefaultBlank(row[cut-1]) {
						cut--
					}
					if cut < trimTo {
						ln.e2++
					}
					trimTo = cut
				}
			} else {
				for trimTo > 0 && isDefaultBlank(row[trimTo-1]) {
					trimTo--
				}
				// Cursor blank preservation, grid_reflow.go:465-467.
				if k == cursorPhys && g.CursorC < len(row) &&
					g.CursorC+1 > trimTo {
					trimTo = g.CursorC + 1
				}
			}
			ln.raw = append(ln.raw, row...)
			ln.lineCells = append(ln.lineCells, row[:trimTo]...)
		}
		// The objective's logical line: raw join, trailing default blanks
		// trimmed (equivalent to the last row's own trailing trim because
		// every earlier row is full width).
		ln.content = append([]cell(nil), ln.raw...)
		for len(ln.content) > 0 && isDefaultBlank(ln.content[len(ln.content)-1]) {
			ln.content = ln.content[:len(ln.content)-1]
		}
		s.lines = append(s.lines, ln)
		s.lineStart = append(s.lineStart, i)
		s.lineRowsN = append(s.lineRowsN, j-i+1)
		for k := i; k <= j; k++ {
			s.rowLine[k] = len(s.lines) - 1
		}
		i = j + 1
	}
	s.cursorRow = cursorPhys
	s.cursorCol = g.CursorC
	s.cursorRawR, s.cursorRawC = g.CursorR, g.CursorC
	s.marks = append([]mark(nil), g.Marks...)
	s.graphics = append([]graphic(nil), g.Graphics...)
	s.linkText = make(map[uint16]string)
	s.clusterText = make(map[uint16]string)
	for _, row := range s.rows {
		for _, c := range row.cells {
			if c.LinkID != 0 {
				if _, ok := s.linkText[c.LinkID]; !ok {
					s.linkText[c.LinkID] = g.links[c.LinkID]
				}
			}
			if c.clusterID != 0 {
				if _, ok := s.clusterText[c.clusterID]; !ok {
					s.clusterText[c.clusterID] = g.clusters[c.clusterID]
				}
			}
		}
	}
	return s
}

// ---------------------------------------------------------------------------
// Expectation: a cell-level mirror of the designed reflow behavior
// ---------------------------------------------------------------------------

// rfRewrapCells mirrors rewrapLine (grid_reflow.go:119-172) cell for cell,
// including the padding of wrapped rows and the 1-column narrowing of case
// 4. The returned rows are exactly the rows logicalReflow appends to allNew
// for one logical line.
func rfRewrapCells(content []cell, newCols int) [][]cell {
	if len(content) == 0 {
		return [][]cell{rfBlankRow(newCols)}
	}
	var rows [][]cell
	var cur []cell
	for i := range content {
		c := content[i]
		if c.Width == 0 && c.Ch == 0 {
			continue // grid_reflow.go:135-137: continuation cells
		}
		w := 1
		if c.Width == 2 {
			w = 2
		}
		if w > newCols { // grid_reflow.go:143-150: case 4
			w = 1
			c.Width = 1
		}
		if len(cur)+w > newCols {
			for len(cur) < newCols {
				cur = append(cur, defaultCell())
			}
			rows = append(rows, cur)
			cur = nil
		}
		cur = append(cur, c)
		if w == 2 {
			cur = append(cur, c.continuation())
		}
	}
	for len(cur) < newCols {
		cur = append(cur, defaultCell())
	}
	rows = append(rows, cur)
	return rows
}

func rfBlankRow(n int) []cell {
	row := make([]cell, n)
	for i := range row {
		row[i] = defaultCell()
	}
	return row
}

// rfJoinTrim joins physical rows into a logical line the way the comparison
// reads it back: wrapped rows joined, trailing default blanks trimmed.
func rfJoinTrim(rows [][]cell) []cell {
	var out []cell
	for _, r := range rows {
		out = append(out, r...)
	}
	for len(out) > 0 && isDefaultBlank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	return out
}

// rfExpect is the expected post-resize state under the designed losses.
type rfExpect struct {
	lines    [][]cell // expected logical lines, in order
	cursorR  int      // expected live cursor row
	cursorC  int      // expected live cursor column
	markRows []int    // per before-mark: new content row, or -1 (dropped)
	gfxRows  []int    // per before-graphic: new OriginR, or -1 (dropped)

	// Diagnostics for failure reports.
	total         int
	liveStart     int
	liveEnd       int
	sbTrim        int
	newCursorPhys int
}

// rfExpectAfter mirrors logicalReflow's content path on a snapshot: every
// line is re-wrapped at newCols, the rows are laid out in one stream, the
// scrollback cap cuts the front, the live window keeps the cursor's row as
// its last row, and marks and graphics ride the same row mapping
// (grid_reflow.go:375-592). Only the final cap trim is modeled — the block
// comment above explains why the incremental trim at :487-493 is subsumed.
func rfExpectAfter(b rfSnap, newRows, newCols, cap int) rfExpect {
	var e rfExpect
	simRows := make([][][]cell, len(b.lines))
	start := make([]int, len(b.lines)+1)
	for li, ln := range b.lines {
		simRows[li] = rfRewrapCells(ln.lineCells, newCols)
		start[li+1] = start[li] + len(simRows[li])
	}
	total := start[len(b.lines)]

	// Cursor math, grid_reflow.go:375-385 and :496-507.
	cl := b.rowLine[b.cursorRow]
	effC := clamp(b.cursorCol, 0, b.cols-1)
	cursorLogCol := (b.cursorRow-b.lineStart[cl])*b.cols + effC
	clRows := len(simRows[cl])
	maxLogCol := max(clRows*newCols-1, 0)
	effective := min(cursorLogCol, maxLogCol)
	rowOffset := effective / newCols
	colOffset := effective % newCols
	if rowOffset >= clRows {
		rowOffset = clRows - 1
	}
	newCursorPhys := start[cl] + rowOffset

	// Live window and cap trim, grid_reflow.go:509-527.
	maxStart := max(total-newRows, 0)
	liveStart := min(newCursorPhys-(newRows-1), maxStart)
	if liveStart < 0 {
		liveStart = 0
	}
	liveEnd := liveStart + newRows
	sbTrim := 0
	if cap > 0 && liveStart > cap {
		sbTrim = liveStart - cap
	}
	e.total, e.liveStart, e.liveEnd, e.sbTrim, e.newCursorPhys =
		total, liveStart, liveEnd, sbTrim, newCursorPhys

	// Expected logical lines: the surviving suffix of each line's re-wrapped
	// rows (case 1 can cut the first surviving line mid-line), plus the
	// empty rows a taller grid adds (case 7).
	for li := range b.lines {
		lo := max(start[li], sbTrim)
		hi := min(start[li+1], min(liveEnd, total))
		if lo >= hi {
			continue
		}
		// Rows [lo, hi) survive: the cap can cut the line's front, the
		// live window its back (the cursor line's continuation below the
		// cursor row, case 7).
		e.lines = append(e.lines,
			rfJoinTrim(simRows[li][lo-start[li]:hi-start[li]]))
	}
	if fill := newRows - min(newRows, max(total-liveStart, 0)); fill > 0 {
		for ; fill > 0; fill-- {
			e.lines = append(e.lines, nil)
		}
	}

	// Cursor landing, grid_reflow.go:579-592.
	e.cursorR = clamp(newCursorPhys-liveStart, 0, newRows-1)
	e.cursorC = clamp(colOffset, 0, newCols-1)

	// Tracked rows, grid_reflow.go:536-562. Offsets are the code's
	// unadjusted old-column values, so case 6's drift is included.
	track := func(row int) int {
		if row < 0 || row >= len(b.rows) || len(b.lines) == 0 {
			return -1
		}
		li := b.rowLine[row]
		off := (row - b.lineStart[li]) * b.cols
		if lc := len(b.lines[li].lineCells); off > lc {
			off = lc
		}
		rowInLine := off / newCols
		if rowInLine > len(simRows[li])-1 {
			rowInLine = len(simRows[li]) - 1
		}
		idx := start[li] + rowInLine
		if idx < sbTrim || idx >= liveEnd {
			return -1
		}
		return idx - sbTrim
	}
	for _, m := range b.marks {
		e.markRows = append(e.markRows, track(m.Row))
	}
	for _, gr := range b.graphics {
		e.gfxRows = append(e.gfxRows, track(gr.OriginR))
	}
	return e
}

// ---------------------------------------------------------------------------
// Comparison and reporting
// ---------------------------------------------------------------------------

func rfCellsEq(a, b []cell) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func rfCellAt(cells []cell, i int) cell {
	if i < len(cells) {
		return cells[i]
	}
	return cell{}
}

// rfCompare asserts the reflow property for one resize. before and after
// bracket a single g.Resize call; step indexes the resize op in trace.
func rfCompare(t *testing.T, trace []string, step int, before, after rfSnap, newRows, newCols int) {
	exp := rfExpectAfter(before, newRows, newCols, reflowFuzzCap)
	fatal := func(format string, args ...any) {
		rfFatal(t, trace, step, before, after, exp, newRows, newCols, format, args...)
	}

	// Content below the cursor's row is legal and reachable: never-written
	// blank rows, the cursor line's own continuation (a newline under an
	// active SGR scrolls in attributed blanks; a re-wrap can park the
	// cursor mid-line), and the tail an image blanking splits off the
	// cursor's line (addGraphicCells clears RowWrapped on covered rows,
	// grid_graphics.go:529). Case 7's liveEnd cut models all of it
	// exactly, so no harness premise is asserted here — any deviation
	// between the grid and the expectation is a failure.

	// The raw cursor must sit inside the grid — a pending wrap is the one
	// legal past-the-edge column (CursorC == cols). The snapshots keep the
	// unclamped values, so an out-of-range cursor fails here instead of
	// being silently clamped away by the line math.
	for _, snap := range []rfSnap{before, after} {
		if snap.cursorRawR < 0 || snap.cursorRawR >= snap.liveRows ||
			snap.cursorRawC < 0 || snap.cursorRawC > snap.cols {
			fatal("cursor out of range: row=%d col=%d for a %dx%d grid",
				snap.cursorRawR, snap.cursorRawC, snap.liveRows, snap.cols)
		}
	}

	// Logical lines, in order, cell for cell.
	if len(after.lines) != len(exp.lines) {
		fatal("logical line count %d, want %d", len(after.lines), len(exp.lines))
	}
	for i := range exp.lines {
		got, want := after.lines[i].content, exp.lines[i]
		if rfCellsEq(got, want) {
			continue
		}
		j := 0
		for j < len(got) && j < len(want) && got[j] == want[j] {
			j++
		}
		fatal("logical line %d differs at cell %d: got %s, want %s (got %d cells, want %d)",
			i, j, rfRenderCell(rfCellAt(got, j)), rfRenderCell(rfCellAt(want, j)),
			len(got), len(want))
	}

	// Cursor on the same character: the designed landing is exact.
	if cr, cc := after.cursorRow-after.sbLen, after.cursorCol; cr != exp.cursorR || cc != exp.cursorC {
		fatal("cursor at (%d,%d), want (%d,%d)", cr, cc, exp.cursorR, exp.cursorC)
	}

	// Marks: survivors in order with remapped rows; case 10 excludes Col.
	var expMarks []mark
	for i, r := range exp.markRows {
		if r < 0 {
			continue
		}
		m := before.marks[i]
		m.Row = r
		expMarks = append(expMarks, m)
	}
	if len(after.marks) != len(expMarks) {
		fatal("%d marks survived, want %d (dropped-by-design: %d)",
			len(after.marks), len(expMarks), len(before.marks)-len(expMarks))
	}
	for i := range expMarks {
		if after.marks[i] != expMarks[i] {
			fatal("mark %d: got row=%d kind=%d exit=%d, want row=%d kind=%d exit=%d",
				i, after.marks[i].Row, after.marks[i].Kind, after.marks[i].Exit,
				expMarks[i].Row, expMarks[i].Kind, expMarks[i].Exit)
		}
	}

	// Graphics: survivors in order with remapped origins, all other fields
	// unchanged.
	var expGfx []graphic
	for i, r := range exp.gfxRows {
		if r < 0 {
			continue
		}
		gr := before.graphics[i]
		gr.OriginR = r
		expGfx = append(expGfx, gr)
	}
	if len(after.graphics) != len(expGfx) {
		fatal("%d graphics survived, want %d (dropped-by-design: %d)",
			len(after.graphics), len(expGfx), len(before.graphics)-len(expGfx))
	}
	for i := range expGfx {
		if after.graphics[i] != expGfx[i] {
			fatal("graphic %d: got %+v, want %+v", i, after.graphics[i], expGfx[i])
		}
	}

	// The text behind the IDs must survive too: the cell comparison pins
	// LinkID and clusterID by value, and here every ID the after-state
	// references must still resolve to the same URL / cluster string. A
	// re-wrapped cell keeps its ID, so a missing or rewritten entry is
	// text loss, not a designed trim.
	for id, url := range after.linkText {
		want, ok := before.linkText[id]
		if !ok {
			fatal("link id %d absent before the resize, resolves to %q after", id, url)
		}
		if want != url {
			fatal("link id %d resolves to %q after the resize, want %q", id, url, want)
		}
	}
	for id, text := range after.clusterText {
		want, ok := before.clusterText[id]
		if !ok {
			fatal("cluster id %d absent before the resize, resolves to %q after", id, text)
		}
		if want != text {
			fatal("cluster id %d resolves to %q after the resize, want %q", id, text, want)
		}
	}
}

// rfFatal renders the full failure report: the program up to the failing
// resize, both snapshots, the expectation and the difference.
func rfFatal(t *testing.T, trace []string, step int, before, after rfSnap, exp rfExpect, newRows, newCols int, format string, args ...any) {
	var b strings.Builder
	fmt.Fprintf(&b, "resize reflow property violated: "+format+"\n", args...)
	fmt.Fprintf(&b, "resize: %s (%dx%d -> %dx%d)\n", trace[step],
		before.liveRows, before.cols, newRows, newCols)
	b.WriteString("program (last 60 ops):\n")
	lo := max(0, step-59)
	for i := lo; i <= step && i < len(trace); i++ {
		fmt.Fprintf(&b, "  %3d %s\n", i, trace[i])
	}
	fmt.Fprintf(&b, "before: %d rows (%d sb + %d live), %d lines, %d marks, %d graphics, cursor (%d,%d)\n",
		len(before.rows), before.sbLen, before.liveRows, len(before.lines),
		len(before.marks), len(before.graphics), before.cursorRow, before.cursorCol)
	fmt.Fprintf(&b, "after:  %d rows (%d sb + %d live), %d lines, %d marks, %d graphics, cursor (%d,%d)\n",
		len(after.rows), after.sbLen, after.liveRows, len(after.lines),
		len(after.marks), len(after.graphics),
		after.cursorRow-after.sbLen, after.cursorCol)
	fmt.Fprintf(&b, "want:   %d lines, cursor (%d,%d)\n", len(exp.lines), exp.cursorR, exp.cursorC)
	fmt.Fprintf(&b, "sim:    total=%d liveStart=%d liveEnd=%d sbTrim=%d newCursorPhys=%d cursorRow=%d cursorCol=%d\n",
		exp.total, exp.liveStart, exp.liveEnd, exp.sbTrim, exp.newCursorPhys,
		before.cursorRow, before.cursorCol)
	b.WriteString(rfDumpSnap("before", before))
	b.WriteString(rfDumpSnap("after ", after))
	b.WriteString(rfDumpExpected(exp))
	t.Fatal(b.String())
}

func rfDumpSnap(name string, s rfSnap) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s lines (%d):\n", name, len(s.lines))
	for i, ln := range s.lines {
		if i >= 80 {
			fmt.Fprintf(&b, "  ... %d more lines\n", len(s.lines)-i)
			break
		}
		extra := ""
		if ln.e2 > 0 {
			extra = fmt.Sprintf("  [wide-guard trims: %d]", ln.e2)
		}
		fmt.Fprintf(&b, "  %3d| %s%s\n", i, rfRenderCells(ln.content), extra)
	}
	return b.String()
}

func rfDumpExpected(exp rfExpect) string {
	var b strings.Builder
	fmt.Fprintf(&b, "expect lines (%d):\n", len(exp.lines))
	for i, ln := range exp.lines {
		if i >= 80 {
			fmt.Fprintf(&b, "  ... %d more lines\n", len(exp.lines)-i)
			break
		}
		fmt.Fprintf(&b, "  %3d| %s\n", i, rfRenderCells(ln))
	}
	return b.String()
}

func rfRenderCells(cells []cell) string {
	var b strings.Builder
	n := min(len(cells), 120)
	for i := 0; i < n; i++ {
		b.WriteString(rfRenderCell(cells[i]))
	}
	if len(cells) > 120 {
		b.WriteString(" ...")
	}
	return b.String()
}

func rfRenderCell(c cell) string {
	if c.Width == 0 && c.Ch == 0 {
		return "<cont>"
	}
	s := string(c.Ch)
	if c.Ch == ' ' {
		s = "_"
	}
	var tags []string
	if c.Width == 2 {
		tags = append(tags, "W")
	}
	if c.FG != defaultColor {
		tags = append(tags, fmt.Sprintf("fg=%x", c.FG))
	}
	if c.BG != defaultColor {
		tags = append(tags, fmt.Sprintf("bg=%x", c.BG))
	}
	if c.Attrs != 0 {
		tags = append(tags, fmt.Sprintf("attr=%x", c.Attrs))
	}
	if c.LinkID != 0 {
		tags = append(tags, fmt.Sprintf("link=%d", c.LinkID))
	}
	if c.ULStyle != 0 || c.ULColor != defaultColor {
		tags = append(tags, fmt.Sprintf("ul=%d/%x", c.ULStyle, c.ULColor))
	}
	if c.clusterID != 0 {
		tags = append(tags, fmt.Sprintf("cl=%d", c.clusterID))
	}
	if len(tags) > 0 {
		s += "<" + strings.Join(tags, ",") + ">"
	}
	return s
}

// ---------------------------------------------------------------------------
// Program decoding and the fuzz target
// ---------------------------------------------------------------------------

// reflowFuzzRun decodes data as a program of write and resize ops and
// checks the property at every resize.
func reflowFuzzRun(t *testing.T, data []byte) {
	if len(data) > reflowFuzzMaxInput {
		data = data[:reflowFuzzMaxInput]
	}
	g := newGrid(24, 80)
	g.CellPxW, g.CellPxH = 8, 16
	g.ScrollbackCap = reflowFuzzCap
	p := newParser(g)

	trace := make([]string, 0, 64)
	step := -1
	feed := func(s string) {
		if s == "" {
			return
		}
		g.Mu.Lock()
		p.Feed([]byte(s))
		g.Mu.Unlock()
	}
	doResize := func(rows, cols int) {
		if rows == g.Rows && cols == g.Cols {
			return // Resize is a no-op at unchanged dims
		}
		g.Mu.Lock()
		before := rfCapture(g)
		g.Resize(rows, cols)
		after := rfCapture(g)
		g.Mu.Unlock()
		rfCompare(t, trace, step, before, after, rows, cols)
	}

	i, lit := 0, 0
	flush := func() {
		if i > lit {
			shown := string(data[lit:i])
			if len(shown) > 40 {
				shown = shown[:40] + "..."
			}
			trace = append(trace, "text "+strconv.QuoteToGraphic(shown))
			feed(string(data[lit:i]))
		}
		lit = i
	}

loop:
	for i < len(data) {
		c := data[i]
		if c >= 0x20 {
			i++
			continue
		}
		flush()
		oneArg := func() (int, bool) {
			if i+1 >= len(data) {
				return 0, false
			}
			return int(data[i+1]), true
		}
		switch c {
		case rfOpResize:
			if i+2 >= len(data) {
				break loop
			}
			rows := 1 + int(data[i+1])%reflowFuzzMaxRows
			cols := 1 + int(data[i+2])%reflowFuzzMaxCols
			i += 3
			trace = append(trace, fmt.Sprintf("resize(%d,%d)", rows, cols))
			step = len(trace) - 1
			doResize(rows, cols)
		case rfOpSGR:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			sel := a % len(reflowFuzzSGR)
			trace = append(trace, fmt.Sprintf("sgr[%d]", sel))
			feed(reflowFuzzSGR[sel])
			i += 2
		case rfOpLinkOpen:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			sel := a % len(reflowFuzzURLs)
			trace = append(trace, fmt.Sprintf("link[%d]", sel))
			feed("\x1b]8;;" + reflowFuzzURLs[sel] + "\x07")
			i += 2
		case rfOpLinkClose:
			trace = append(trace, "linkClose")
			feed("\x1b]8;;\x07")
			i++
		case rfOpNewline:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			n := 1 + a%8
			trace = append(trace, fmt.Sprintf("newline x%d", n))
			feed(strings.Repeat("\r\n", n))
			i += 2
		case rfOpMark:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			sel := a % len(reflowFuzzMarkOSC)
			trace = append(trace, fmt.Sprintf("mark[%d]", sel))
			feed(reflowFuzzMarkOSC[sel])
			i += 2
		case rfOpImage:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			sel := a % len(reflowFuzzImages)
			trace = append(trace, fmt.Sprintf("image[%d]", sel))
			feed(reflowFuzzImages[sel])
			i += 2
		case rfOpCluster:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			sel := a % len(reflowFuzzCluster)
			trace = append(trace, fmt.Sprintf("cluster[%d]", sel))
			feed(reflowFuzzCluster[sel])
			i += 2
		case rfOpSpaces:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			n := 1 + a%64
			trace = append(trace, fmt.Sprintf("spaces x%d", n))
			feed(strings.Repeat(" ", n))
			i += 2
		case rfOpTab:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			n := 1 + a%4
			trace = append(trace, fmt.Sprintf("tab x%d", n))
			feed(strings.Repeat("\t", n))
			i += 2
		case rfOpWide:
			a, ok := oneArg()
			if !ok {
				break loop
			}
			n := 1 + a%16
			trace = append(trace, fmt.Sprintf("wide x%d", n))
			feed(strings.Repeat("界", n))
			i += 2
		default:
			i++ // reserved op: skip
		}
		// The op bytes are never literal text: move the literal start
		// past them so the next flush feeds only real text.
		lit = i
	}
	flush()
}

// ---------------------------------------------------------------------------
// Seeds
// ---------------------------------------------------------------------------

// rfProg builds encoded programs for the seed corpus.
type rfProg struct{ b []byte }

func (q *rfProg) text(s string) *rfProg {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 {
			panic("reflow fuzz seed text contains a control byte: " + s)
		}
	}
	q.b = append(q.b, s...)
	return q
}

func (q *rfProg) op(c byte, args ...byte) *rfProg {
	q.b = append(q.b, c)
	q.b = append(q.b, args...)
	return q
}

func (q *rfProg) resize(r, c int) *rfProg {
	return q.op(rfOpResize, byte(r-1), byte(c-1))
}

func reflowFuzzSeeds() [][]byte {
	seeds := make([][]byte, 0, 7)

	// 1. Plain text with explicit newlines fills the grid and scrollback;
	//    then small, 1-row, 1-column and larger resizes with writes
	//    between them.
	q := &rfProg{}
	for i := 0; i < 45; i++ {
		q.text(fmt.Sprintf("line %03d the quick brown fox jumps over the lazy dog %03d", i, i))
		q.op(rfOpNewline, 0)
	}
	q.resize(10, 40)
	q.text("written between resizes; more text to wrap around")
	q.op(rfOpNewline, 1)
	q.resize(24, 80)
	q.resize(1, 80)
	q.resize(5, 1)
	q.resize(24, 80)
	q.text(strings.Repeat("tail text after tiny widths ", 8))
	q.op(rfOpNewline, 0)
	q.resize(40, 100)
	q.resize(3, 3)
	q.resize(24, 80)
	seeds = append(seeds, q.b)

	// 2. Wide glyphs with runs of default blanks: rows that end in blanks
	//    ahead of rows that start with a wide head, which is exactly the
	//    wide-guard trim (case 6). Also rows filled to exactly the width.
	q = &rfProg{}
	for i := 0; i < 10; i++ {
		q.text("xy")
		for j := 0; j < 5; j++ {
			q.op(rfOpSpaces, 61) // 62 blanks per op
		}
		q.op(rfOpWide, 2) // 3 wide glyphs start a row
		q.text("tail")
		q.op(rfOpNewline, 0)
	}
	for i := 0; i < 3; i++ {
		q.text("ab")
		q.op(rfOpSpaces, 37) // 38 + 40 = 78 blanks: an exactly full row
		q.op(rfOpSpaces, 39)
		q.op(rfOpNewline, 0)
	}
	q.resize(24, 40)
	q.resize(24, 80)
	q.resize(2, 6)
	q.resize(24, 80)
	q.text("more writes ")
	q.op(rfOpWide, 1)
	q.op(rfOpNewline, 0)
	q.resize(1, 1)
	q.resize(24, 80)
	seeds = append(seeds, q.b)

	// 3. Combining and emoji clusters, including a cluster straddling a
	//    wrap boundary.
	q = &rfProg{}
	for i := 0; i < 10; i++ {
		for c := range reflowFuzzCluster {
			q.op(rfOpCluster, byte(c))
			q.text(" ")
		}
		q.op(rfOpNewline, 0)
	}
	q.resize(12, 30)
	q.resize(24, 80)
	q.op(rfOpCluster, 3)
	q.op(rfOpCluster, 4)
	q.text("combining across a wrap boundary ")
	q.op(rfOpNewline, 0)
	q.resize(4, 9)
	q.resize(24, 80)
	q.resize(1, 2)
	q.resize(24, 80)
	seeds = append(seeds, q.b)

	// 4. Colors, attributes and links, including trailing blanks under a
	//    non-default SGR (which must NOT be trimmed) and concealed text.
	q = &rfProg{}
	for i := range reflowFuzzSGR {
		q.op(rfOpSGR, byte(i))
		q.text("styled sample words here ")
		q.op(rfOpLinkOpen, byte(i%len(reflowFuzzURLs)))
		q.text("linked ")
		q.op(rfOpLinkClose)
		q.text("tail ")
		q.op(rfOpNewline, 0)
	}
	q.op(rfOpSGR, 5)
	q.text(strings.Repeat("colored trailing blanks ", 6))
	q.op(rfOpNewline, 0)
	q.op(rfOpSGR, 0)
	q.resize(6, 27)
	q.resize(24, 80)
	q.resize(24, 13)
	q.resize(24, 80)
	q.op(rfOpSGR, 4)
	q.op(rfOpLinkOpen, 1)
	q.text("after resize ")
	q.op(rfOpNewline, 0)
	q.resize(2, 5)
	q.resize(24, 80)
	seeds = append(seeds, q.b)

	// 5. Marks and Kitty images through OSC 133 and the APC path.
	q = &rfProg{}
	for i := 0; i < 8; i++ {
		q.op(rfOpMark, byte(i%4))
		q.text(fmt.Sprintf("prompt %d$ command ", i))
		q.op(rfOpMark, byte((i+1)%4))
		q.text("output text ")
		q.op(rfOpImage, byte(i%4))
		q.text("after-image ")
		q.op(rfOpNewline, 0)
	}
	q.resize(10, 33)
	q.resize(24, 80)
	q.resize(24, 40)
	q.text("more text after images ")
	q.op(rfOpMark, 0)
	q.op(rfOpNewline, 0)
	q.resize(3, 9)
	q.resize(24, 80)
	q.resize(1, 1)
	q.resize(24, 80)
	seeds = append(seeds, q.b)

	// 6. Everything mixed, with a long series of resizes including 1x1 and
	//    growth past the previous content.
	q = &rfProg{}
	for i := 0; i < 20; i++ {
		q.op(rfOpSGR, byte(i%len(reflowFuzzSGR)))
		q.text(fmt.Sprintf("mixed %02d ", i))
		q.op(rfOpCluster, byte(i%len(reflowFuzzCluster)))
		q.op(rfOpSpaces, byte(i%50))
		q.op(rfOpWide, byte(i%7))
		q.op(rfOpLinkOpen, byte(i%3))
		q.text("linked ")
		q.op(rfOpLinkClose)
		q.op(rfOpTab, 0)
		q.text("after tab ")
		if i%3 == 0 {
			q.op(rfOpMark, byte(i%4))
			q.op(rfOpImage, byte(i%4))
		}
		q.op(rfOpNewline, byte(i%3))
	}
	for _, r := range [][2]int{
		{10, 40}, {24, 80}, {1, 100}, {40, 2}, {24, 80},
		{5, 5}, {24, 80}, {1, 1}, {24, 80}, {12, 97}, {24, 80},
	} {
		q.resize(r[0], r[1])
		q.text("interlude text between resizes ")
		q.op(rfOpNewline, 0)
	}
	seeds = append(seeds, q.b)

	// 7. One long wrapped line of plain ASCII (no newlines): the whole
	//    screen is a single logical line that must re-wrap losslessly.
	q = &rfProg{}
	q.text(strings.Repeat("plain ascii text with spaces and words ", 30))
	q.resize(8, 60)
	q.text(strings.Repeat("more plain text ", 20))
	q.resize(24, 80)
	q.resize(24, 7)
	q.resize(24, 80)
	seeds = append(seeds, q.b)

	return seeds
}

func FuzzReflowPreservation(f *testing.F) {
	for _, seed := range reflowFuzzSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		reflowFuzzRun(t, data)
	})
}
