package term

import (
	"math"
	"slices"
	"time"

	"github.com/go-gui-org/go-gui/gui"
)

// realNumber reports whether f is non-NaN and non-Inf. Used for inputs
// (mouse coords, scroll deltas) where zero and negative are legal.
//
// Generic over both float widths rather than duplicated per width: the pixel
// metrics are float32 and the contrast ratio is float64 (WCAG luminance math
// works in float64), and one predicate is what keeps the two from drifting.
func realNumber[T ~float32 | ~float64](f T) bool {
	x := float64(f)
	return !math.IsNaN(x) && !math.IsInf(x, 0)
}

// finite reports whether f is a usable, positive cell metric. Rejects
// NaN, Inf, and non-positive values which would otherwise produce
// garbage row/col counts in OnDraw.
func finite(f float32) bool { return realNumber(f) && f > 0 }

// snapPx rounds a logical coordinate to the physical pixel grid.
//
// Cell metrics are fractional (cellW comes from TextWidth("M"), cellH from
// FontHeight), so a cell origin computed as col*cellW lands on a different
// sub-pixel phase in every column, and row*cellH likewise in every row.
// go-glyph rasterizes each glyph into one of four horizontal sub-pixel bins
// and rounds vertically to a whole pixel — but it does that on the *layout*
// origin only, and the widget-supplied x/y is added afterwards
// (draw_atlas.go emitGlyphQuad / the fill path). A fractional x therefore
// puts a 1px stem fully inside one pixel column in some cells and splits it
// across two in others, which is what makes long box-drawing runs look
// banded: bright where the stroke is whole, dim where it is halved.
//
// Snapping the origin here restores go-glyph's own alignment and costs one
// round per emitted run. Advances inside a coalesced run are still
// fractional, but a run is a single layout that go-glyph already snaps.
func (t *Term) snapPx(v float32) float32 {
	s := t.draw.pxScale
	if s <= 0 {
		return v
	}
	// finite() admits an absurdly large cell metric (it only rejects NaN, Inf
	// and non-positive), and v*s can then overflow float32 to Inf. That would
	// be survivable on its own, but spanW/rowH subtract two snapped
	// coordinates, and Inf-Inf is NaN — which reaches dc.FilledRect as a
	// dimension. Fall back to the unsnapped value instead.
	snapped := float32(math.Round(float64(v)*float64(s))) / s
	if !realNumber(snapped) {
		return v
	}
	return snapped
}

// colX returns the pixel-snapped x origin of column c.
func (t *Term) colX(c int) float32 { return t.snapPx(float32(c) * t.cellW) }

// rowY returns the pixel-snapped y origin of viewport row r, including the
// smooth-scroll sub-cell offset. Snapping still leaves smooth scrolling
// smooth — it just quantizes it to whole device pixels, which is the finest
// step the display can show anyway.
func (t *Term) rowY(r int, yOff float32) float32 {
	return t.snapPx(float32(r)*t.cellH + yOff)
}

// spanW returns the snapped width of columns [c0, c1) — the difference of two
// snapped origins, so adjacent spans tile exactly with no seam or overlap.
// Row heights follow the same rule but have no helper: every caller has the
// row's own snapped origin in hand already and subtracts from rowY(r+1).
func (t *Term) spanW(c0, c1 int) float32 { return t.colX(c1) - t.colX(c0) }

// cellBox sets the box fields go-glyph needs to draw one cell's glyph that is
// width columns wide and boxW pixels wide (boxW comes from spanW, so it tiles
// with its neighbours).
//
// EmojiBoxWidth scales a color glyph to fill the box. CellWidth is set only for
// a wide cell: go-glyph then sizes a CJK fallback face so one ideograph is two
// cells wide, instead of matching the primary font's cap height, which leaves
// a gap after every ideograph (#312, go-glyph#207). A narrow cell must not
// carry it: CellWidth also switches on go-glyph's box-drawing snap, which
// rounds the cell to a whole pixel, while the snapped cells here alternate
// (8, 9, 8 px for an 8.4 px cell) and the rounded glyph would leave 1 px gaps
// in lines. Box-drawing glyphs are never wide, so the two never meet.
func (t *Term) cellBox(cs gui.TextStyle, width int, boxW float32) gui.TextStyle {
	cs.EmojiBoxWidth = boxW
	if width >= 2 {
		cs.CellWidth = t.cellW
	}
	return cs
}

// searchOverlap returns the number of grid rows whose text footprint
// overlaps the search bar's pixel region. Row r's text footprint spans
// [r*cellH+renderYOff, (r+1)*cellH+renderYOff). The search bar occupies
// [canvasHeight-cellH, canvasHeight). go-gui renders all Text on top of
// all FilledRects within a single frame, so terminal text in that region
// would paint over the search bar background — we keep it out by
// reserving overlapping rows.
func searchOverlap(cellH, renderYOff, canvasHeight float32, rows int) int {
	searchBarTop := canvasHeight - cellH
	r := rows - 1
	for r >= 0 && float32(r+1)*cellH+renderYOff > searchBarTop {
		r--
	}
	return rows - 1 - r
}

// vMatch records a single search-highlight span within a viewport row.
type vMatch struct{ col, len int }

// rowBounds records the selection column span for one viewport row.
type rowBounds struct {
	c0, c1 int
	active bool
}

// drawState holds per-frame state computed under grid.Mu and threaded
// through the phase methods that replaced the anonymous function in onDraw.
type drawState struct {
	now           time.Time
	dc            *gui.DrawContext
	g             *grid
	slots         [][]cell // grid.slots alias: live row r is slots[rowMap[r]]
	rowMap        []int32
	vMatchesByRow [][]vMatch
	rowSel        []rowBounds
	rowURL        []rowBounds // hover-detected implicit-URL span per viewport row
	bidiVisRows   [][]cell
	bidiV2LRows   [][]int
	partialRow    []cell
	// resolvedRows caches one resolveCell(r, c) per viewport cell for the
	// current frame. Non-nil only when !live: every non-live row is
	// resolved once in prepareResolved and shared by the BiDi scan, the
	// bg pass and the fg pass instead of re-calling ViewCellAt per cell.
	resolvedRows [][]cell
	imeRunes     []rune
	imeWidths    []int
	style        gui.TextStyle
	rows, cols   int
	renderRows   int
	// renderTop is the first viewport row the text passes paint, reserving the
	// rows above it for an overlay bar. Copy mode sets it to 1: its status bar
	// sits at the top, so the row it covers must not be painted under it.
	renderTop  int
	imeCursor  int
	renderYOff float32
	live       bool
	doResize   bool
	// ptyXpx/ptyYpx are the text-area device pixels to publish with
	// doResize (ws_xpixel/ws_ypixel).
	ptyXpx, ptyYpx int
	// blinkOff is true during the hidden half of the SGR 5/6 blink cycle.
	blinkOff bool
	// IME composition state, populated by drawIME and consumed by drawCursor.
	imeComposing bool
	// imeClauseSel is true while the IME has a clause selected for conversion.
	// drawCursor hides the caret then, so it does not cover the clause rule.
	imeClauseSel bool
	// scrollInset is the window-edge gap for the scrollbar thumb, snapshotted
	// from the window before grid.Mu is taken (see onDraw). A window call
	// under the grid lock risks deadlock against the reader goroutine.
	scrollInset float32
	// pendingIME carries the IME candidate-window rect out from under
	// grid.Mu: drawCursor computes it, onDraw reports it after unlocking.
	// t.win is main-thread only and onDraw runs there, so reading it after
	// the unlock is still safe.
	pendingIME bool
	// pendingUnlock asks onDraw to release the gui mouse lock after grid.Mu is
	// unlocked. The stuck-drag checks run under the lock, but MouseUnlock is a
	// go-gui call and must not run while grid.Mu is held.
	pendingUnlock bool
	imeX, imeY    float32
	imeW, imeH    float32
}

// rowV2L returns viewport row vr's visual→logical column map, or nil when
// the row is not reordered or vr is out of range.
func (ds *drawState) rowV2L(vr int) []int {
	if vr < 0 || vr >= len(ds.bidiV2LRows) {
		return nil
	}
	return ds.bidiV2LRows[vr]
}

// resolveCell returns the cell at viewport (r, c), applying the selection
// tint and search-highlight inversion. Uses the fast path (direct live-row
// index) when ds.live; otherwise goes through ViewCellAt.
func (ds *drawState) resolveCell(r, c int) cell {
	if ds.live {
		return ds.slots[ds.rowMap[r]][c]
	}
	cell := ds.g.ViewCellAt(r, c)
	// Search matches invert; selection tints. Search runs first so a cell that
	// is both keeps the inverted match colors, with the selection tint blended
	// on top of them rather than the two effects cancelling out.
	// Matches arrive in viewport order with columns ascending per row (both
	// ViewportMatches and ViewportMatchesRegex scan rows top-down, matches
	// left-to-right), so the scan stops at the first span past the cell.
	if ds.vMatchesByRow != nil {
		for _, m := range ds.vMatchesByRow[r] {
			if m.col > c {
				break
			}
			if c < m.col+m.len {
				cell.Attrs ^= attrInverse
				break
			}
		}
	}
	if ds.rowSel != nil {
		if rb := ds.rowSel[r]; rb.active && c >= rb.c0 && c <= rb.c1 {
			cell = ds.g.highlightSelected(cell)
		}
	}
	return cell
}

// rawCell returns the cell at viewport (r, c) with no visual transforms at
// all — no selection tint, no search inversion, no BiDi reorder. The Kitty
// placeholder decode needs it: the image id lives in the cell's foreground
// color, and highlightSelected rewrites exactly that.
func (ds *drawState) rawCell(r, c int) cell {
	if ds.live {
		return ds.slots[ds.rowMap[r]][c]
	}
	return ds.g.ViewCellAt(r, c)
}

// resolveVisual returns the cell at viewport (r, c), routing through the
// BiDi visual-reorder map when row r contains RTL content. On non-live
// frames prepareResolved has already cached resolveCell for every row, so
// plain rows read the cache instead of re-calling ViewCellAt per cell.
func (ds *drawState) resolveVisual(r, c int) cell {
	if ds.bidiVisRows[r] != nil {
		return ds.bidiVisRows[r][c]
	}
	if ds.resolvedRows != nil {
		return ds.resolvedRows[r][c]
	}
	return ds.resolveCell(r, c)
}

// visualRow returns the cells of viewport row r as they are painted, for passes that
// walk a whole row. It holds what resolveVisual returns for each column, with the choice
// of source made once per row instead of once per cell. prepareResolved fills
// resolvedRows on every non-live frame, so the last case is a live frame, where a cell
// needs no transform.
func (ds *drawState) visualRow(r int) []cell {
	if row := ds.bidiVisRows[r]; row != nil {
		return row
	}
	if ds.resolvedRows != nil {
		return ds.resolvedRows[r]
	}
	return ds.slots[ds.rowMap[r]][:ds.cols]
}

// flushState tracks an in-progress text-run for fg-pass run coalescing.
type flushState struct {
	start int
	cols  int // columns spanned (for underline width)
	key   runKey
	open  bool
}

// onDraw is the DrawCanvas callback. Measures cell size on first call,
// reflows the grid + pty when the canvas size changes, then paints the
// grid as a sequence of background rects + per-cell text + cursor.
func (t *Term) onDraw(dc *gui.DrawContext) {
	// Frame start for the latency instrumentation (zero and unused unless
	// GOTERM_LATENCY is set). The early returns below draw nothing, so they
	// deliberately close no measurement.
	var drawStart time.Time
	if latencyEnabled {
		drawStart = time.Now()
	}
	style := t.style()
	if t.cellW == 0 {
		t.cellW = dc.TextWidth("M", style)
		t.cellH = dc.FontHeight(style)
	}
	if !finite(t.cellW) || !finite(t.cellH) {
		return
	}
	if !finite(dc.Width) || !finite(dc.Height) {
		return
	}
	// Captured before any pass: every cell origin is snapped against it.
	t.draw.pxScale = 1
	if s := dc.Scale; s > 0 && realNumber(s) {
		t.draw.pxScale = s
	}
	cols := clampDim(int(dc.Width / t.cellW))
	rows := clampDim(int(dc.Height / t.cellH))
	// One row of text, worst-case UTF-8; no-op when cap sufficient.
	if cap(t.draw.runBuf) < cols*4 {
		t.draw.runBuf = make([]byte, 0, cols*4)
	}

	now := time.Now()
	// Window-state reads stay outside grid.Mu: scrollbarEdgeInset reaches
	// t.win.WindowSize, and the grid lock must never be held across a
	// go-gui call — the PTY reader goroutine takes the same lock, so a
	// blocking window call here can stall or deadlock it. t.win and
	// t.ime.layoutX are main-thread only and onDraw runs there.
	scrollInset := t.scrollbarEdgeInset(dc.Width)
	ds := drawState{
		dc:          dc,
		style:       style,
		g:           t.grid,
		rows:        rows,
		cols:        cols,
		now:         now,
		blinkOff:    textBlinkOff(now),
		scrollInset: scrollInset,
	}

	// The paint passes below (drawBgPass/drawFgPass/dc.Text and friends)
	// run under grid.Mu deliberately: dc.* are immediate-mode draws that
	// need a consistent grid snapshot, and copying the grid per frame
	// would trade the lock for a far larger allocation. True window-state
	// calls (IMESetRect, WindowSize) stay out — see scrollInset above and
	// the pendingIME flush after the unlock.
	t.grid.Mu.Lock()

	// Output may have moved content rows since the last frame. Catch up before
	// anything below reads the copy-mode or mouse positions.
	t.rebaseContentPos()

	// Cancel selection drag when canvas dimensions change between frames.
	// A window-resize drag started from the border can leak a mouse-down
	// into the terminal (go-gui regression); the native Cocoa resize
	// tracking loop then consumes the mouse-up, so neither the locked
	// onMouseUp nor HandleWindowEvent ever sees the release. Without this,
	// t.mouse.dragging stays true permanently and every subsequent pointer
	// motion spuriously extends the selection.
	if t.mouse.dragging && !t.mouse.dragReport {
		if rows != t.grid.Rows || cols != t.grid.Cols {
			// cancelMomentum inside the helper takes only momentum.mu;
			// no path holds that lock while acquiring grid.Mu, so this
			// nesting cannot deadlock (see momentumLoop). The mouse
			// unlock is a go-gui call, so it waits until after the unlock.
			t.stopSelectDrag()
			ds.pendingUnlock = true
			t.grid.ClearSelection()
		}
	}
	// Same rationale for a scrollbar thumb drag: a resize gesture can steal
	// the mouse-up, leaving dragging stuck true so every later frame keeps
	// repositioning the viewport. Drop the drag when the grid reflows.
	if t.scrollbar.dragging && (rows != t.grid.Rows || cols != t.grid.Cols) {
		t.scrollbar.dragging = false
		ds.pendingUnlock = true
	}

	// Phase order matters: prepareFastPath sets ds.renderRows / ds.live, which
	// all subsequent phases read. prepareBiDi sets ds.bidiVisRows consumed
	// by drawBgPass / drawFgPass / drawCursor, and ds.bidiV2LRows consumed
	// by prepareHoverURL — so BiDi runs before hover. drawIME populates
	// ds.ime* fields consumed by drawCursor.
	t.prepareResize(&ds)
	t.prepareFastPath(&ds)
	t.prepareSearch(&ds)
	t.prepareSelection(&ds)
	t.prepareResolved(&ds)
	t.prepareBiDi(&ds)
	t.prepareIMEShift(&ds)
	t.prepareHoverURL(&ds)
	t.preparePartialRow(&ds)
	t.preparePlaceholders(&ds) // drawBgPass fills around these images
	t.drawBgPass(&ds)
	t.drawFgPass(&ds)
	t.drawGraphics(ds.dc, ds.g, ds.renderTop, ds.renderRows, ds.renderYOff)
	t.drawPlaceholders(&ds)
	t.drawIME(&ds)
	t.drawCursor(&ds)
	t.drawOverlays(&ds)
	t.grid.Mu.Unlock()

	// Deferred mouse unlock from the stuck-drag checks above.
	if ds.pendingUnlock {
		t.unlockMouse(t.win)
	}

	// Deferred IME candidate-window report: computed under the lock by
	// drawCursor, delivered here where no grid lock is held.
	if ds.pendingIME && t.win != nil {
		t.win.IMESetRect(ds.imeX, ds.imeY, ds.imeW, ds.imeH)
	}

	if ds.doResize {
		// Defer pty resize to the resizeLoop goroutine so the
		// TIOCSWINSZ ioctl never runs on the main thread.
		// During live resize on macOS, onDraw is called from
		// within SDL's event watch callback inside Cocoa's
		// modal tracking loop — calling the ioctl inline (or
		// via QueueCommand, which executes in flushCommands
		// during the next FrameFn from the same callback) can
		// deadlock against the SDL event queue when the shell's
		// SIGWINCH response causes readLoop to push a user event.
		// Store the dims before setting pending; resizeLoop reads
		// them only after observing pending via Swap.
		t.ptyResizeRows.Store(int32(ds.rows))
		t.ptyResizeCols.Store(int32(ds.cols))
		t.ptyResizeXpx.Store(int32(ds.ptyXpx))
		t.ptyResizeYpx.Store(int32(ds.ptyYpx))
		t.ptyResizePending.Store(true)
		// Non-blocking: a buffered kick already in flight is enough —
		// resizeLoop re-reads the latch after every wake. Nil channel
		// (bare test Terms) falls through to default.
		select {
		case t.ptyResizeKick <- struct{}{}:
		default:
		}
	}

	// Closes the outstanding keystroke measurement, if its echo has landed.
	// Last in the function so the recorded span covers every draw pass.
	t.lat.sample(drawStart, t.win)
}

// ---------------------------------------------------------------------------
// Phase methods — called sequentially from onDraw under grid.Mu.
// ---------------------------------------------------------------------------

// prepareResize debounces canvas-size changes and applies grid.Resize when
// the target dimensions have been stable for resizeDebounce. Sets ds.doResize
// so the caller can resize the pty outside the lock.
func (t *Term) prepareResize(ds *drawState) {
	// DECCOLM pins the width. Rows still follow the canvas — only the right
	// margin is under the application's control — so a pinned grid narrower
	// than the canvas simply leaves the surplus width unpainted.
	if cm := t.grid.ColumnMode; cm > 0 {
		ds.cols = clampDim(cm)
	}
	if ds.rows != t.grid.Rows || ds.cols != t.grid.Cols {
		now := ds.now
		// Show the size readout for the candidate dims. Driven from here, not
		// from the applied resize below, so the number tracks the pointer
		// through the debounce window instead of lagging it.
		t.showSizeBadge(ds.rows, ds.cols, now)
		if ds.rows != t.resize.pendingRows ||
			ds.cols != t.resize.pendingCols ||
			t.resize.pendingSince.IsZero() {
			t.resize.pendingRows = ds.rows
			t.resize.pendingCols = ds.cols
			t.resize.pendingSince = now
		}
		if elapsed := now.Sub(t.resize.pendingSince); elapsed >= resizeDebounce {
			// Copy mode's cursor and anchor are content rows living in the
			// widget, so they must ride the same reflow re-map the grid
			// applies to its own marks and selection. Without this a resize
			// leaves the selection anchored to whatever text drifted into
			// those row numbers, and Resize's ViewOffset reset drops the
			// frozen viewport at the live bottom, far from the selection.
			var track [2]int
			if t.copy.active {
				track[0] = t.copy.cursor.Row
				track[1] = t.copy.anchor.Row
				t.grid.resizeTrack = track[:]
			}
			t.grid.Resize(ds.rows, ds.cols)
			if t.copy.active {
				t.grid.resizeTrack = nil
				t.applyCopyResize(track[0], track[1])
			}
			t.resize.sized = true
			t.resize.pendingSince = time.Time{}
		} else {
			t.scheduleResizeWake(resizeDebounce - elapsed)
		}
	} else if !t.resize.pendingSince.IsZero() {
		t.resize.pendingSince = time.Time{}
	}
	// Publish cell size in device pixels so image footprint math matches the
	// device-pixel dimensions stored in image files.
	// pxScale is sanitized once, in onDraw, which is this phase's only caller.
	t.grid.CellPxW = t.cellW * t.draw.pxScale
	t.grid.CellPxH = t.cellH * t.draw.pxScale
	// Hint labels address fixed grid positions captured on entry, so any
	// content change — pty output, a scroll, a resize — leaves them pointing at
	// rows that moved. Dropping the mode is the honest response: silently
	// opening whatever slid under the label would be worse than making the user
	// press the chord again. One dirty-row test covers all three causes.
	if t.hints.active && t.grid.HasDirtyRows() {
		t.hints.active = false
		t.hints.targets = t.hints.targets[:0]
		t.hints.typed = ""
	}
	t.grid.ClearDirty()

	// Refresh ds dims after potential Resize.
	ds.rows, ds.cols = t.grid.Rows, t.grid.Cols

	// Publish to the pty whenever the grid's dims differ from what the child
	// was last told, rather than only on the debounced canvas path above.
	// DECCOLM resizes the grid from the parser (reader goroutine) with no
	// canvas change at all, so a check keyed on the canvas would leave the
	// child believing the old width — which is precisely the geometry
	// disagreement DECCOLM exists to prevent.
	//
	// The pixel size rides along. It is the same rounded device-pixel text
	// area CSI 14 t reports, so the two ways a child can ask agree.
	xpx := areaPx(ds.cols, t.grid.CellPxW)
	ypx := areaPx(ds.rows, t.grid.CellPxH)
	if ds.rows != t.resize.ptyLastRows || ds.cols != t.resize.ptyLastCols ||
		xpx != t.resize.ptyLastXpx || ypx != t.resize.ptyLastYpx {
		t.resize.ptyLastRows, t.resize.ptyLastCols = ds.rows, ds.cols
		t.resize.ptyLastXpx, t.resize.ptyLastYpx = xpx, ypx
		ds.ptyXpx, ds.ptyYpx = xpx, ypx
		ds.doResize = true
	}
}

// prepareFastPath computes the fast-path flag, the effective render row count
// (accounting for search-bar overlap), and aliases the grid and its live rows.
func (t *Term) prepareFastPath(ds *drawState) {
	g := ds.g
	ds.renderYOff = g.ViewSubPx
	ds.live = g.viewLive() && !g.SelActive &&
		!t.search.active && !t.copy.active
	ds.slots, ds.rowMap = g.slots, g.rowMap
	ds.renderRows = ds.rows
	// Copy mode's bar occupies the top cellH pixels. Reserving from the *top*
	// (rather than the bottom, as the search bar does) keeps the last row on
	// screen: that is where the shell prompt and the newest output sit, and it
	// is what the user entered copy mode to select. The cost is the oldest
	// visible row, one 'k' away.
	if t.copy.active {
		ds.renderTop = copyBarRows
	}
	if t.search.active {
		ds.renderRows -= searchOverlap(t.cellH, ds.renderYOff, ds.dc.Height, ds.rows)
		if ds.renderRows < 0 {
			ds.renderRows = 0
		}
	}
}

// prepareSearch pre-computes search-match spans per viewport row, reusing the
// cached match list unless the query or draw version has changed.
func (t *Term) prepareSearch(ds *drawState) {
	if !t.search.active || t.search.query == "" {
		return
	}
	g := ds.g
	rows := ds.rows
	if cap(t.draw.vMatchBuf) < rows {
		t.draw.vMatchBuf = make([][]vMatch, rows)
	} else {
		t.draw.vMatchBuf = t.draw.vMatchBuf[:rows]
		for i := range t.draw.vMatchBuf {
			t.draw.vMatchBuf[i] = t.draw.vMatchBuf[i][:0]
		}
	}
	ds.vMatchesByRow = t.draw.vMatchBuf
	curVer := t.drawVersion.Load()
	if curVer != t.search.cacheVer || t.search.query != t.search.cacheQuery || t.search.regex != t.search.cacheRegex {
		var matches []searchMatch
		if t.search.regex && t.search.re != nil {
			matches = g.ViewportMatchesRegex(t.search.re)
		} else if !t.search.regex {
			matches = g.ViewportMatches(t.search.query)
		}
		t.search.matches = matches
		t.search.cacheVer = curVer
		t.search.cacheQuery = t.search.query
		t.search.cacheRegex = t.search.regex
	}
	for _, m := range t.search.matches {
		if vr, ok := g.ContentRowToViewport(m.Row); ok && vr >= ds.renderTop && vr < ds.renderRows {
			ds.vMatchesByRow[vr] = append(ds.vMatchesByRow[vr], vMatch{m.Col, m.Len})
		}
	}
}

// prepareSelection pre-computes the selection column span for each viewport
// row so the per-cell resolveCell path can apply the selection tint without
// re-computing selOrder on every cell.
func (t *Term) prepareSelection(ds *drawState) {
	g := ds.g
	if !g.SelActive {
		return
	}
	rows := ds.rows
	cols := ds.cols
	if cap(t.draw.selBuf) < rows {
		t.draw.selBuf = make([]rowBounds, rows)
	} else {
		t.draw.selBuf = t.draw.selBuf[:rows]
		clear(t.draw.selBuf)
	}
	ds.rowSel = t.draw.selBuf
	s, e := g.selOrder()
	total := g.Scrollback.Len() + g.Rows
	s.Row, s.Col = clamp(s.Row, 0, total-1), clamp(s.Col, 0, g.Cols)
	e.Row, e.Col = clamp(e.Row, 0, total-1), clamp(e.Col, 0, g.Cols)
	for r := range rows {
		cr := g.viewportToContent(r)
		if cr < s.Row || cr > e.Row {
			continue
		}
		// Geometry (linear vs. block band) comes from selRowSpan, shared with
		// SelectedText so the highlight matches what a copy would yield.
		c0, c1, ok := g.selRowSpan(cr, s, e)
		if !ok {
			continue
		}
		// The grid may be wider than the viewport being drawn; clamp so a
		// stale span cannot index past the row buffer.
		if c1 > cols-1 {
			c1 = cols - 1
		}
		if c1 < c0 {
			continue
		}
		ds.rowSel[r] = rowBounds{c0, c1, true}
	}
}

// prepareHoverURL translates the Cmd-hovered implicit-URL span (issue 72),
// stored by updateHover in content coordinates, into a per-viewport-row column
// range consumed by drawFgPass. Runs after prepareBiDi so logical spans can
// be mapped to the visual columns the foreground loop actually iterates.
// No-op unless Cmd is held and a URL is under the pointer, so the render
// path pays nothing in the common case.
func (t *Term) prepareHoverURL(ds *drawState) {
	if !t.mouse.cmdHeld.Load() || len(t.mouse.hoverSpans) == 0 {
		return
	}
	rows := ds.rows
	if cap(t.draw.urlBuf) < rows {
		t.draw.urlBuf = make([]rowBounds, rows)
	} else {
		t.draw.urlBuf = t.draw.urlBuf[:rows]
		clear(t.draw.urlBuf)
	}
	active := false
	for _, sp := range t.mouse.hoverSpans {
		vr, ok := ds.g.ContentRowToViewport(sp.Row)
		if !ok {
			continue
		}
		c0, c1 := sp.C0, sp.C1
		if v2l := ds.rowV2L(vr); v2l != nil {
			// Logical span → covering visual span; same approximation
			// as selection (see logicalSpan): gap glyphs between runs
			// highlight along.
			if v0, v1, ok := visualSpan(v2l, sp.C0, sp.C1); ok {
				c0, c1 = v0, v1
			}
		}
		t.draw.urlBuf[vr] = rowBounds{c0, c1, true}
		active = true
	}
	if active {
		ds.rowURL = t.draw.urlBuf
	}
}

// prepareResolved resolves every viewport row once per non-live frame into
// reusable buffers, so the BiDi scan, the bg pass and the fg pass share one
// resolveCell per cell instead of each re-calling ViewCellAt. Runs after
// prepareSearch/prepareSelection (resolveCell applies their spans) and
// before prepareBiDi (whose scan reads the cache). Live frames keep the
// direct slots indexing and leave the cache nil. resolveCell stays the
// single definition of what a cell resolves to — the cache holds exactly
// what resolveCell(r, c) returns, in the same order. No semantic change.
func (t *Term) prepareResolved(ds *drawState) {
	if ds.live {
		ds.resolvedRows = nil
		return
	}
	rows, cols := ds.renderRows, ds.cols
	if cap(t.draw.resolvedRows) < rows {
		t.draw.resolvedRows = make([][]cell, rows)
	}
	t.draw.resolvedRows = t.draw.resolvedRows[:rows]
	if need := rows * cols; cap(t.draw.resolvedFlat) < need {
		t.draw.resolvedFlat = make([]cell, need)
	} else {
		t.draw.resolvedFlat = t.draw.resolvedFlat[:need]
	}
	for r := 0; r < rows; r++ {
		row := t.draw.resolvedFlat[r*cols : (r+1)*cols : (r+1)*cols]
		for c := range cols {
			row[c] = ds.resolveCell(r, c)
		}
		t.draw.resolvedRows[r] = row
	}
	ds.resolvedRows = t.draw.resolvedRows
}

// prepareBiDi detects viewport rows containing reorder triggers and computes
// their visual-reordered cell slices + visual→logical column maps. For live
// LTR-only terminals rowNeedsBidi returns false immediately — zero allocations.
func (t *Term) prepareBiDi(ds *drawState) {
	renderRows := ds.renderRows
	if renderRows == 0 {
		return
	}
	if cap(t.draw.bidiVisRows) < renderRows {
		t.draw.bidiVisRows = make([][]cell, renderRows)
		t.draw.bidiV2LRows = make([][]int, renderRows)
	}
	t.draw.bidiVisRows = t.draw.bidiVisRows[:renderRows]
	t.draw.bidiV2LRows = t.draw.bidiV2LRows[:renderRows]
	for i := range t.draw.bidiVisRows {
		t.draw.bidiVisRows[i] = nil
		t.draw.bidiV2LRows[i] = nil
	}
	ds.bidiVisRows = t.draw.bidiVisRows
	ds.bidiV2LRows = t.draw.bidiV2LRows
	cols := ds.cols
	for r := ds.renderTop; r < renderRows; r++ {
		// The source row holds exactly what resolveCell returns: live frames
		// index the grid row, other frames read the prepareResolved cache.
		var src []cell
		if ds.live {
			src = ds.slots[ds.rowMap[r]]
		} else {
			src = ds.resolvedRows[r]
		}
		if !rowNeedsBidi(src, cols) {
			continue
		}
		// Sized for the whole viewport on the first RTL row, so a session
		// without RTL text never allocates it.
		if need := renderRows * cols; cap(t.draw.bidiFlat) < need {
			t.draw.bidiFlat = make([]cell, need)
		}
		dst := t.draw.bidiFlat[:renderRows*cols][r*cols : (r+1)*cols : (r+1)*cols]
		if v2l := t.bidi.visualRow(dst, src, cols, renderRows); v2l != nil {
			ds.bidiVisRows[r], ds.bidiV2LRows[r] = dst, v2l
		}
	}
}

// prepareIMEShift makes room for the IME preedit on the cursor row. The preedit
// is text the user is inserting at the cursor, and on commit the shell inserts
// it there and moves the rest of the line right. drawIME paints the strip over
// the cells at the cursor, so without this the text it covers disappears while
// the user composes, which looks like the IME types over it.
//
// The row is rebuilt with the cells from the cursor on moved right by the
// preedit width, and set as the row's visual override, which the bg and fg
// passes read through resolveVisual. The gap under the strip is blank. Cells
// moved past the right edge are dropped, and a wide cell that no longer fits
// whole is dropped too, not drawn cut in half. The grid is not touched: the
// shift is display-only, and the real insert is the child's when it gets the
// committed text.
//
// A BiDi row is shifted in visual order from the cursor's logical column. That
// matches drawIME, which also draws the strip at the logical column.
func (t *Term) prepareIMEShift(ds *drawState) {
	if !t.ime.composing || !ds.g.viewLive() {
		return
	}
	r, c0, cols := ds.g.CursorR, ds.g.viewCol(), ds.cols
	if r < ds.renderTop || r >= ds.renderRows || r >= len(ds.bidiVisRows) || c0 >= cols {
		return
	}
	n := imeStripCols(t.ime.compText)
	if n == 0 {
		return
	}
	if cap(t.draw.imeShiftRow) < cols {
		t.draw.imeShiftRow = make([]cell, cols)
	}
	row := t.draw.imeShiftRow[:cols]
	// Read the source cells before the override is set: resolveVisual must
	// still return the unshifted row here.
	for c := range c0 {
		row[c] = ds.resolveVisual(r, c)
	}
	for c := c0; c < min(c0+n, cols); c++ {
		row[c] = defaultCell()
	}
	// row is a separate buffer, so reading the source left to right is safe.
	for c := c0 + n; c < cols; c++ {
		row[c] = ds.resolveVisual(r, c-n)
	}
	// The cursor can sit on a wide cell's continuation (CUP can put it there).
	// The head then stays left of the strip and the continuation moves right
	// alone. Blank it, or it would leave a column with no glyph.
	if c := c0 + n; c < cols && row[c].Width == 0 && row[c].Ch == 0 {
		row[c] = defaultCell()
	}
	// A wide head in the last column lost its continuation past the edge.
	if last := cols - 1; last >= c0+n && row[last].Width == 2 {
		row[last] = defaultCell()
	}
	ds.bidiVisRows[r] = row
}

// imeStripCols returns how many columns drawIME's preedit strip spans for s,
// using drawIME's own per-rune width and rune cap so the two always agree.
func imeStripCols(s string) int {
	n, runes := 0, 0
	for _, r := range s {
		if runes == imeCompRuneLimit {
			break
		}
		n += max(runeWidth(r), 1)
		runes++
	}
	return n
}

// preparePartialRow resolves the partial top row (visible when sub-pixel
// scrolled) and applies BiDi reordering when needed.
func (t *Term) preparePartialRow(ds *drawState) {
	// The partial row draws above viewport row 0 — exactly where a reserved
	// top bar sits, and text paints over rects, so it would show through.
	if ds.renderYOff <= 0 || ds.renderTop > 0 {
		return
	}
	row := ds.g.partialTopRow()
	if row != nil && rowNeedsBidi(row, ds.cols) {
		t.draw.bidiPartial = slices.Grow(t.draw.bidiPartial[:0], ds.cols)[:ds.cols]
		if t.bidi.visualRow(t.draw.bidiPartial, row, ds.cols, ds.rows) != nil {
			row = t.draw.bidiPartial
		}
	}
	ds.partialRow = row
}
