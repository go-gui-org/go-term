package term

// rebaseContentPos applies the grid's pending content-row shift to the positions
// the widget holds: copy cursor and anchor, and the mouse gesture anchors. The
// grid moves its own selection on the reader goroutine; these fields belong to the
// main thread, so they catch up here, before they are next used. Main-thread only.
// Caller holds Mu.
func (t *Term) rebaseContentPos() {
	delta := t.grid.selShift - t.selShiftSeen
	if delta == 0 {
		return
	}
	t.selShiftSeen = t.grid.selShift
	// A copy selection with both ends pushed off the top has no text left. Drop
	// it, or the next syncSelection rebuilds it over unrelated rows.
	if t.copy.anchor.Row+delta < 0 && t.copy.cursor.Row+delta < 0 {
		t.copy.sel = copySelNone
	}
	for _, row := range [...]*int{
		&t.copy.cursor.Row, &t.copy.anchor.Row,
		&t.mouse.selStartRow, &t.mouse.selStartAnchor.Row,
		&t.mouse.selUnitStart.Row, &t.mouse.selUnitEnd.Row,
	} {
		*row = max(*row+delta, 0)
	}
}

// syncContentPos is rebaseContentPos for callers that do not hold Mu.
func (t *Term) syncContentPos() {
	t.grid.Mu.Lock()
	defer t.grid.Mu.Unlock()
	t.rebaseContentPos()
}
