package term

// DEC left/right margins (DECLRMM / DECSLRM, VT420).
//
// grid.Left and grid.Right are always valid and span the full width while the
// mode is off. The rest of the grid reads them directly.

// SetLRMode applies DECSET/DECRST 69. Clearing the mode restores full width,
// also on a main screen parked behind the alt screen.
func (g *grid) SetLRMode(set bool) {
	g.LRMode = set
	if !set {
		g.resetColumnMargins()
		g.mainSaved.left, g.mainSaved.right = 0, g.Cols-1
	}
}

// SetColumnMargins applies DECSLRM (CSI Pl;Pr s). left and right are 0-based
// inclusive. right is clamped to the page. A range narrower than two columns
// is ignored (xterm). A valid range homes the cursor, as DECSTBM does.
func (g *grid) SetColumnMargins(left, right int) {
	left = max(left, 0)
	right = min(right, g.Cols-1)
	if !g.LRMode || left >= right {
		return
	}
	g.Left, g.Right = left, right
	g.markDirty(g.CursorR)
	g.CursorR, g.CursorC = 0, 0
	if g.OriginMode && g.regionValid() {
		g.CursorR, g.CursorC = g.Top, g.Left
	}
	g.markDirty(g.CursorR)
}

// resetColumnMargins restores full width. A wrap parked on an inner margin is
// dropped, because that margin no longer exists.
func (g *grid) resetColumnMargins() {
	if g.CursorC >= g.Cols && g.pendingInset > 0 {
		g.CursorC = g.settledCol()
	}
	g.pendingInset = 0
	g.Left, g.Right = 0, g.Cols-1
}

// partialWidth reports whether the margins exclude any column.
func (g *grid) partialWidth() bool { return g.Left > 0 || g.Right < g.Cols-1 }

// scrollColumns moves the cells between the left and right margins of rows
// [top..bottom] by n rows, up or down, and blanks the rows it exposes. Whole
// rows cannot rotate here, so the cells are copied. Nothing enters scrollback.
// Images that touch the area are removed, because part of one cannot move.
func (g *grid) scrollColumns(top, bottom, n int, down bool) {
	if n <= 0 || top < 0 || bottom >= g.Rows || top > bottom {
		return
	}
	height := bottom - top + 1
	n = min(n, height)
	from, to := g.Left, g.Right+1
	for r := top; r <= bottom; r++ {
		// Only a pair that straddles a margin is split. A pair wholly inside
		// must survive, because other rows copy it.
		row := g.row(r)
		if c := row[from]; c.Width == 0 && c.Ch == 0 {
			g.eraseWideAt(r, from)
			row[from] = blankCell(c.FG, c.BG, c.Attrs)
		}
		if c := row[to-1]; c.Width == 2 {
			g.eraseWideAt(r, to-1)
			row[to-1] = blankCell(c.FG, c.BG, c.Attrs)
		}
		// The text of the row changes in part, so it no longer continues
		// into the next one.
		g.RowWrapped[r] = false
	}
	blankTop := bottom - n + 1
	if down {
		for r := bottom; r >= top+n; r-- {
			copy(g.row(r)[from:to], g.row(r - n)[from:to])
		}
		blankTop = top
	} else {
		for r := top; r <= bottom-n; r++ {
			copy(g.row(r)[from:to], g.row(r + n)[from:to])
		}
	}
	blank := blankCell(g.CurFG, g.CurBG, g.CurAttrs)
	for r := blankTop; r < blankTop+n; r++ {
		row := g.row(r)
		for c := from; c < to; c++ {
			row[c] = blank
		}
	}
	if len(g.Graphics) != 0 {
		g.dropGraphicsInArea(top, bottom, from, to)
	}
	g.dropSelectionInArea(top, bottom, from, to)
	g.markAllDirty()
}
