package term

import "math"

// The selection is stored in content rows (scrollback + live). A content row stays
// on its text only while a scroll pushes rows into a ring that has room. The paths
// below move text under fixed content rows, so they must move the selection too.

// tracksSelection reports whether there is a selection, or a click anchor that a
// drag or Shift+click can extend from. Caller holds Mu.
func (g *grid) tracksSelection() bool { return g.SelActive || g.hasSelAnchor }

// selRows returns the first and last content rows of the selection. A linear
// selection that ends at column 0 holds no cell of its end row, so that row is not
// counted: it must not make a scroll treat the selection as torn apart.
// Caller holds Mu.
func (g *grid) selRows() (first, last int) {
	s, e := g.selOrder()
	if g.SelMode != selBlock && e.Col == 0 && e.Row > s.Row {
		e.Row--
	}
	return s.Row, e.Row
}

// moveSelection shifts both ends of the selection by delta rows. An end that
// leaves content rows [lo..hi] is cut to that edge. A linear selection also moves
// to the column edge there; a block keeps its columns. Caller holds Mu.
func (g *grid) moveSelection(delta, lo, hi int) {
	for _, p := range [...]*contentPos{&g.SelAnchor, &g.SelHead} {
		p.Row += delta
		col := p.Col
		switch {
		case p.Row < lo:
			p.Row, col = lo, 0
		case p.Row > hi:
			p.Row, col = hi, g.Cols
		}
		if g.SelMode != selBlock {
			p.Col = col
		}
	}
}

// trimSelection accounts for n rows dropped from the front of the scrollback, the
// same event trimMarks and trimGraphics handle. Every content row moves up by n.
// selShift records it even with no selection, because the widget holds content
// rows of its own (copy cursor, drag anchors). Caller holds Mu.
func (g *grid) trimSelection(n int) {
	g.selShift -= n
	if !g.tracksSelection() {
		return
	}
	if _, last := g.selRows(); last < n {
		g.ClearSelection() // all of the selected text is gone
		return
	}
	g.moveSelection(-n, 0, math.MaxInt)
}

// scrollSelectionRegion moves the selection with live rows [top..bottom] when they
// scroll by delta (negative = up) without the content-row space absorbing it: the
// alt screen, a scroll region, IL/DL, or no scrollback. It mirrors
// scrollGraphicsRegion.
//
// A selection outside the region does not move. One that is partly outside is
// cleared, because its text is no longer contiguous. One that is inside is cut to
// the rows that survive. Caller holds Mu.
func (g *grid) scrollSelectionRegion(top, bottom, delta int) {
	if delta == 0 || !g.tracksSelection() {
		return
	}
	base := g.Scrollback.Len()
	rTop, rBot := base+top, base+bottom // inclusive, content coordinates
	first, last := g.selRows()
	if last < rTop || first > rBot {
		return
	}
	if first < rTop || last > rBot || last+delta < rTop || first+delta > rBot {
		g.ClearSelection()
		return
	}
	g.moveSelection(delta, rTop, rBot)
	g.selShift += delta
}

// pushSelectionBelow handles a scroll into scrollback above a bottom margin. The
// rows at and after content row margin did not move on screen, so the ring's growth
// by n moved their content rows. A selection across the margin is torn apart and
// is cleared. Caller holds Mu.
func (g *grid) pushSelectionBelow(margin, n int) {
	if !g.tracksSelection() {
		return
	}
	first, last := g.selRows()
	switch {
	case last < margin: // above the margin: the content rows are still right
	case first < margin:
		g.ClearSelection()
	default:
		g.moveSelection(n, 0, math.MaxInt)
		g.selShift += n
	}
}

// dropSelectionInArea clears a selection that holds a cell in live rows
// [top..bottom], columns [from,to). Used by scrolls limited to some columns, which
// cannot move a row-based selection. Caller holds Mu.
func (g *grid) dropSelectionInArea(top, bottom, from, to int) {
	if !g.tracksSelection() {
		return
	}
	base := g.Scrollback.Len()
	first, last := g.selRows()
	s, e := g.selOrder()
	for r := max(first, base+top); r <= min(last, base+bottom); r++ {
		if c0, c1, ok := g.selRowSpan(r, s, e); ok && c0 < to && c1 >= from {
			g.ClearSelection()
			return
		}
	}
}
