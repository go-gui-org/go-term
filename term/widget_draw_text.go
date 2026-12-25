package term

import (
	"time"
	"unicode/utf8"
	"unsafe"

	glyph "github.com/go-gui-org/go-glyph"
	"github.com/go-gui-org/go-gui/gui"
)

// asciiStr caches single-rune strings for runes 0..127 to avoid the
// per-cell allocation that string(rune) incurs in the OnDraw hot path.
var asciiStr = func() [128]string {
	var a [128]string
	for i := range a {
		a[i] = string(rune(i))
	}
	return a
}()

// maxRuneCacheEntries bounds the per-Term non-ASCII string cache. The grid
// is child-driven, so an unbounded map is a memory DoS: a stream of distinct
// runes grows it without limit. At capacity the cache is dropped and rebuilt
// — hot working sets re-cache within a frame, and only pathological streams
// pay repeated conversions.
const maxRuneCacheEntries = 4096

// termRuneStr returns string(r) without allocating for runes already in the
// per-Term cache. Wide-char cells and the cursor call this once per distinct
// rune seen, then reuse the cached string every subsequent frame.
func (t *Term) termRuneStr(r rune) string {
	if uint32(r) < 128 {
		return asciiStr[r]
	}
	if s, ok := t.draw.runeCache[r]; ok {
		return s
	}
	s := string(r)
	if t.draw.runeCache == nil {
		t.draw.runeCache = make(map[rune]string, 64)
	} else if len(t.draw.runeCache) >= maxRuneCacheEntries {
		clear(t.draw.runeCache)
	}
	t.draw.runeCache[r] = s
	return s
}

// cellText returns the text to render for a cell: the interned grapheme
// cluster string for multi-codepoint cells, otherwise the (cached) single
// rune. Caller holds grid.Mu (OnDraw does).
func (t *Term) cellText(c cell) string {
	if c.clusterID != 0 && int(c.clusterID) < len(t.grid.clusters) {
		return t.grid.clusters[c.clusterID]
	}
	return t.termRuneStr(c.Ch)
}

func isGeometryGlyph(r rune) bool {
	switch {
	case r >= 0x2500 && r <= 0x25FF: // Box Drawing, Block Elements, Geometric Shapes
		return true
	case r >= 0x23BA && r <= 0x23BD: // Misc Technical horizontal scan lines (⎺⎻⎼⎽)
		return true
	case r >= 0x2800 && r <= 0x28FF: // Braille Patterns
		return true
	default:
		return false
	}
}

// runKey captures the rendering-relevant properties of a cell for
// run-coalescing in the foreground pass. Two cells with equal runKey
// can be drawn in a single dc.Text call.
//
// Hyperlink ID is deliberately not part of the key: adjacent cells
// belonging to different links but rendered with the same visual style
// (color, underline, typeface) can coalesce into one dc.Text call, and
// thus one go-glyph layout-cache entry. With OSC 8 streams like ls
// --hyperlink, every filename has a unique link ID — keying on it
// fragments runs that visually merge anyway. Hover-induced recolor
// already lives in the color field, so hovered vs non-hovered cells
// break the run correctly. Click hit-testing reads cell.LinkID
// directly via ViewCellAt and is unaffected.
type runKey struct {
	typeface      glyph.Typeface
	color         gui.Color
	ulColor       gui.Color
	ulStyle       uint8 // ulNone..ulDashed; drives underline rendering
	strikethrough bool
	overline      bool // SGR 53; drawn in runKey.color, not ulColor
}

// cellRunKey computes the runKey for cell, applying attribute and
// hyperlink-hover color transforms. Must be called under grid.Mu.
// Link underline is always applied; hover recolor applies when hoverLinkID
// (the LinkID under the pointer, resolved once per frame by the caller)
// matches this cell's LinkID. 0 means no highlight.
// urlHover is true when this cell is inside the Cmd-hovered implicit-URL span
// (issue 72); it gets the same underline + blue recolor as an OSC 8 link.
func cellRunKey(cell cell, base gui.TextStyle, g *grid, hoverLinkID uint16, urlHover bool) runKey {
	rawFG := g.fgOf(cell)
	color := rawFG
	if cell.Attrs&attrDim != 0 {
		color = gui.RGB(rawFG.R/2, rawFG.G/2, rawFG.B/2)
	}
	tf := base.Typeface
	bold, italic := cell.Attrs&attrBold != 0, cell.Attrs&attrItalic != 0
	if isGeometryGlyph(cell.Ch) {
		bold = false
	}
	switch {
	case bold && italic:
		tf = glyph.TypefaceBoldItalic
	case bold:
		tf = glyph.TypefaceBold
	case italic:
		tf = glyph.TypefaceItalic
	}
	ulStyle := cell.ULStyle
	// An explicit SGR 58 color is honored as-is; the default means "follow the
	// text", so it is resolved at the end from the color actually painted —
	// after dim, hover recolor and the contrast clamp — instead of from the raw
	// foreground. Resolving it here would underline dim text at full strength.
	ulFollowsFG := cell.ULColor == defaultColor
	var ulColor gui.Color
	if !ulFollowsFG {
		ulColor = g.resolveColor(cell.ULColor, rawFG)
	}
	if cell.LinkID != 0 {
		if ulStyle == ulNone {
			ulStyle = ulSingle
		}
		if hoverLinkID != 0 && hoverLinkID == cell.LinkID {
			col := color
			color = gui.RGB(col.R/2, col.G/2, 255)
		}
	} else if urlHover {
		// Implicit URL under the Cmd-hovered pointer: reveal it exactly like an
		// OSC 8 link — underline plus the same blue recolor. The span membership
		// is computed by the caller from ds.rowURL, so no per-cell lookup here.
		if ulStyle == ulNone {
			ulStyle = ulSingle
		}
		col := color
		color = gui.RGB(col.R/2, col.G/2, 255)
	}
	// Minimum contrast, last: it must see the color that will actually be
	// painted, after dim and hover recolor, or it would raise a color those
	// then push back below the floor. Gated so a Term with the clamp off pays
	// one float comparison and skips the bgOf resolve entirely.
	//
	// An explicit SGR 58 underline color is deliberately left alone — it
	// decorates text that has already been made legible, and clamping it too
	// would flatten the distinction a colored underline exists to draw. A
	// default underline color instead copies the clamped text color below.
	if g.MinContrast > contrastDisabled {
		color = g.applyMinContrast(color, g.bgOf(cell))
	}
	if ulFollowsFG {
		ulColor = color
	}
	return runKey{
		color:         color,
		ulColor:       ulColor,
		typeface:      tf,
		ulStyle:       ulStyle,
		strikethrough: cell.Attrs&attrStrikethrough != 0,
		overline:      cell.Attrs&attrOverline != 0,
	}
}

// runKeyInputs holds everything cellRunKey reads that can differ between two cells of
// one frame: FG, BG and Attrs (fgOf, bgOf for the contrast clamp, and the style bits),
// ULColor and ULStyle (underline), LinkID (underline and hover recolor) and urlHover.
// base, g and hoverLinkID are fixed for a frame. Ch matters only for a bold geometry
// glyph, which runKeyMemo never caches. Add a field here when cellRunKey reads a new one.
type runKeyInputs struct {
	fg, bg, ulColor uint32
	attrs, linkID   uint16
	ulStyle         uint8
	urlHover        bool
}

// runKeyMemo reuses the last runKey while neighbouring cells carry the same attributes,
// which is the common case in terminal text. The zero value is empty. Use one memo for
// one frame only: it does not compare base, g or hoverLinkID.
type runKeyMemo struct {
	in    runKeyInputs
	k     runKey
	valid bool
}

// key returns cellRunKey(c, base, g, hoverLinkID, urlHover). Caller holds grid.Mu.
func (m *runKeyMemo) key(c cell, base gui.TextStyle, g *grid, hoverLinkID uint16, urlHover bool) runKey {
	// cellRunKey drops bold for a geometry glyph, so such a cell has a key its
	// attributes do not predict. Compute it and leave the memo as it is.
	if c.Attrs&attrBold != 0 && isGeometryGlyph(c.Ch) {
		return cellRunKey(c, base, g, hoverLinkID, urlHover)
	}
	in := runKeyInputs{
		fg: c.FG, bg: c.BG, ulColor: c.ULColor,
		attrs: c.Attrs, linkID: c.LinkID,
		ulStyle: c.ULStyle, urlHover: urlHover,
	}
	if !m.valid || in != m.in {
		m.in, m.k, m.valid = in, cellRunKey(c, base, g, hoverLinkID, urlHover), true
	}
	return m.k
}

// drawBgPass paints background-color runs. One call to fillRun per
// contiguous same-color span. Skips DefaultBG cells (canvas already filled).
func (t *Term) drawBgPass(ds *drawState) {
	dc := ds.dc
	yOff := ds.renderYOff
	cols := ds.cols
	if ds.partialRow != nil {
		t.drawBgPrecomputed(dc, -1, ds.partialRow, yOff, cols, ds.g)
	}
	for r := ds.renderTop; r < ds.renderRows; r++ {
		t.drawBgResolved(dc, r, yOff, ds)
	}
}

// drawBgPrecomputed coalesces background-color runs from a pre-resolved cell
// slice (partial row or BiDi-reordered row).
func (t *Term) drawBgPrecomputed(dc *gui.DrawContext, r int, row []cell, yOff float32, cols int, g *grid) {
	if len(row) == 0 {
		return
	}
	runStart := 0
	runColor := g.bgOf(row[0])
	for c := 1; c < cols; c++ {
		cur := g.bgOf(row[c])
		if cur != runColor {
			t.fillRun(dc, r, runStart, c, runColor, yOff, false)
			runStart = c
			runColor = cur
		}
	}
	// Never the bottom-most row: this path draws the partial row *above* the
	// viewport (r == -1), so it must not bleed downward.
	t.fillRun(dc, r, runStart, cols, runColor, yOff, false)
}

// drawBgResolved coalesces background-color runs for a single row.
// Uses visualRow so BiDi-reordered rows and regular rows share one path.
func (t *Term) drawBgResolved(dc *gui.DrawContext, r int, yOff float32, ds *drawState) {
	g := ds.g
	cols := ds.cols
	// Only the bottom-most drawn row may bleed into the sub-cell remainder
	// below it, and only when that whole row is one color — see bleedToEdge.
	// A row that ends as a single run (runStart still 0 at the final fill) is
	// exactly that uniform case, so the flag costs no extra scan.
	last := r == ds.renderRows-1
	row := ds.visualRow(r)
	runStart := 0
	runColor := g.bgOf(row[0])
	for c := 1; c < cols; c++ {
		cur := g.bgOf(row[c])
		if cur != runColor {
			t.fillRun(dc, r, runStart, c, runColor, yOff, false)
			runStart = c
			runColor = cur
		}
	}
	t.fillRun(dc, r, runStart, cols, runColor, yOff, last && runStart == 0)
}

// textBlinkOff reports whether SGR 5/6 text is in the hidden half of its blink
// cycle. The phase comes from the wall clock rather than a per-Term epoch so
// every pane in a window blinks in step, and so the phase does not restart on
// unrelated events (a keystroke resets the *cursor* epoch, not this one).
func textBlinkOff(now time.Time) bool {
	return (now.UnixNano()/int64(cursorBlinkPeriod))%2 == 1
}

// maskGlyph blanks a cell's glyph when SGR 8 (conceal) is set, when SGR 5/6
// (blink) is set and the cycle is currently in its hidden half, or when the
// cell is a Kitty Unicode placeholder. Background, selection inversion and
// underline decoration are untouched — only the glyph disappears, matching
// xterm.
//
// Conceal must be honored: ncurses maps A_INVIS to SGR 8 and password prompts
// rely on it, so ignoring the attribute would show the typed secret. A
// placeholder is a graphics instruction wearing text's clothes — the cell says
// "show tile (row, col) of image N here" and drawPlaceholders paints it, so
// rendering the character itself would put a private-use tofu box under every
// image. Images are painted under the cell fills, so the background pass leaves
// the image area out and the image draw carries the cell background instead —
// see blitPlaceholderRect.
func maskGlyph(c cell, blinkOff bool) cell {
	if c.Attrs&attrConceal != 0 || (blinkOff && c.Attrs&attrBlink != 0) ||
		c.Ch == kgpPlaceholderRune {
		c.Ch = ' '
		c.clusterID = 0
	}
	return c
}

// drawFgPass paints foreground text, coalescing adjacent cells with identical
// visual style into single dc.Text calls. Wide chars break the run and emit
// individually. Continuation cells are skipped. Plain spaces extend same-style
// runs without starting new ones.
func (t *Term) drawFgPass(ds *drawState) {
	dc := ds.dc
	style := ds.style
	yOff := ds.renderYOff
	cols := ds.cols
	g := ds.g
	hR, hC := int(t.mouse.hoverR.Load()), int(t.mouse.hoverC.Load())
	// Hover coordinates are visual; cellRunKey resolves the hovered cell
	// through ViewCellAt, which addresses the logical grid — map first so
	// the Cmd-hover recolor compares the LinkID actually under the pointer.
	if v2l := ds.rowV2L(hR); v2l != nil && hC >= 0 {
		hC = logicalCell(v2l, hC, cols)
	}
	cmdHeld := t.mouse.cmdHeld.Load()
	// The hovered cell is identical for every cell in the frame, so
	// resolve its LinkID once instead of per painted cell.
	var hoverLinkID uint16
	if cmdHeld && hR >= 0 && hC >= 0 {
		hoverLinkID = g.ViewCellAt(hR, hC).LinkID
	}

	// sawBlink tracks whether any painted cell carries SGR 5/6, so the blink
	// ticker knows whether periodic repaints are needed at all. Recomputed
	// every frame: it clears itself once the blinking text scrolls away.
	sawBlink := false

	// Partial top row: per-cell emit, no run coalescing.
	if ds.partialRow != nil {
		partialY := t.rowY(-1, yOff)
		for c := range cols {
			cell := ds.partialRow[c]
			if cell.Width == 0 && cell.Ch == 0 {
				continue
			}
			sawBlink = sawBlink || cell.Attrs&attrBlink != 0
			cell = maskGlyph(cell, ds.blinkOff)
			if cell.Ch == ' ' && cell.Attrs&attrVisual == 0 && cell.LinkID == 0 {
				continue
			}
			// The partial top row sits above viewport row 0; hover coords never
			// land there (posToCell clamps to 0..Rows-1), so no URL highlight,
			// so hoverLinkID is 0 here.
			k := cellRunKey(cell, style, g, 0, false)
			t.emitCell(dc, t.colX(c), partialY,
				t.spanW(c, c+int(cell.Width)), cell, k, style)
		}
	}

	var fr flushState
	var memo runKeyMemo // spans rows: nothing it compares depends on the row
	for r := ds.renderTop; r < ds.renderRows; r++ {
		fr.open = false
		t.draw.runBuf = t.draw.runBuf[:0]
		fr.cols = 0
		// rowY is constant across the row: hoist it out of the per-cell
		// emit path (each call pays a float64 Round plus a snap).
		rowY := t.rowY(r, yOff)
		row := ds.visualRow(r)
		for c := range cols {
			cell := row[c]
			if cell.Width == 0 && cell.Ch == 0 {
				// Continuation cell of a wide character — the Width==2 branch
				// below already closed the run before emitting the head, so
				// this flush is a no-op there. It matters for a *gap*: a
				// zero-valued cell no wide char owns. Skipping that silently
				// would keep the run open across a column it contributes no
				// glyph to, drawing every glyph after it one column left.
				t.flushRun(dc, r, style, yOff, &fr)
				continue
			}
			sawBlink = sawBlink || cell.Attrs&attrBlink != 0
			cell = maskGlyph(cell, ds.blinkOff)
			urlHover := false
			if ds.rowURL != nil {
				if rb := ds.rowURL[r]; rb.active && c >= rb.c0 && c <= rb.c1 {
					urlHover = true
				}
			}
			k := memo.key(cell, style, g, hoverLinkID, urlHover)
			isPlainSpace := cell.Ch == ' ' && cell.Attrs&attrVisual == 0 && cell.LinkID == 0
			if cell.Width == 2 {
				t.flushRun(dc, r, style, yOff, &fr)
				x := t.colX(c)
				t.emitCell(dc, x, rowY,
					t.colX(c+int(cell.Width))-x, cell, k, style)
				continue
			}
			// Non-ASCII glyphs may trigger font fallback with metrics
			// that differ from the monospace cellW measured via 'M'.
			// Accumulated drift inside a coalesced text run can cause
			// visual overlap with the next run. Emit individually so
			// each glyph stays pinned to its cell origin. Multi-codepoint
			// clusters (clusterID != 0) must also emit individually so the
			// full cluster string is drawn even when the base rune is ASCII.
			if cell.Ch > 0x7F || cell.clusterID != 0 {
				t.flushRun(dc, r, style, yOff, &fr)
				x := t.colX(c)
				t.emitCell(dc, x, rowY,
					t.colX(c+int(cell.Width))-x, cell, k, style)
				continue
			}
			if isPlainSpace {
				if fr.open && k == fr.key {
					t.draw.runBuf = append(t.draw.runBuf, ' ')
					fr.cols++
				} else {
					t.flushRun(dc, r, style, yOff, &fr)
				}
				continue
			}
			if fr.open && k == fr.key {
				t.draw.runBuf = utf8.AppendRune(t.draw.runBuf, cell.Ch)
				fr.cols++
			} else {
				t.flushRun(dc, r, style, yOff, &fr)
				fr.open = true
				fr.start = c
				fr.cols = 1
				fr.key = k
				t.draw.runBuf = utf8.AppendRune(t.draw.runBuf, cell.Ch)
			}
		}
		t.flushRun(dc, r, style, yOff, &fr)
	}
	t.blinkCells.Store(sawBlink)
}

// textArenaChunk is the size of one textArena block. It trades allocations
// against retention: go-glyph's layout cache keeps the string of a cached run,
// and one such string keeps its whole block alive.
const textArenaChunk = 4096

// textArena makes the strings of text runs from shared blocks, one allocation
// per block instead of one per run. It only appends: bytes that back a string
// are never written again, so a string stays valid for as long as anything
// holds it (the DrawContext, the canvas cache, the layout cache). A full block
// is dropped for the garbage collector, never reset.
type textArena struct{ block []byte }

// str returns a string with the content of b.
func (a *textArena) str(b []byte) string {
	if len(b) == 0 || len(b) > textArenaChunk {
		return string(b)
	}
	if len(b) > cap(a.block)-len(a.block) {
		a.block = make([]byte, 0, textArenaChunk)
	}
	off := len(a.block)
	a.block = append(a.block, b...)
	return unsafe.String(&a.block[off], len(b))
}

// flushRun draws the accumulated text run as a single dc.Text call with
// optional underline decoration, then resets the run state. Trailing spaces
// are trimmed by reslicing the byte buffer before the string is
// made: "abc   " and "abc" still share a layout-cache entry, keeping cache hits
// stable as tail padding wobbles frame to frame.
func (t *Term) flushRun(dc *gui.DrawContext, r int, style gui.TextStyle, yOff float32, fr *flushState) {
	buf := t.draw.runBuf
	if !fr.open || len(buf) == 0 {
		fr.open = false
		return
	}
	if fr.key.ulStyle == ulNone && !fr.key.strikethrough && !fr.key.overline {
		for len(buf) > 0 && buf[len(buf)-1] == ' ' {
			buf = buf[:len(buf)-1]
		}
		if len(buf) == 0 {
			fr.open = false
			t.draw.runBuf = t.draw.runBuf[:0]
			fr.cols = 0
			return
		}
	}
	text := t.draw.text.str(buf)
	cs := style
	cs.Color = fr.key.color
	cs.Typeface = fr.key.typeface
	cs.Underline = false
	cs.Strikethrough = fr.key.strikethrough
	rowY := t.rowY(r, yOff)
	runX := t.colX(fr.start)
	dc.Text(runX, rowY, text, cs)
	// Run width is only needed by the decorations, which most runs don't have.
	if fr.key.ulStyle != ulNone || fr.key.overline {
		runW := t.colX(fr.start+fr.cols) - runX
		if fr.key.ulStyle != ulNone {
			t.drawUnderlineDecor(dc, runX, rowY, runW,
				fr.key.ulStyle, fr.key.ulColor)
		}
		if fr.key.overline {
			t.drawOverlineDecor(dc, runX, rowY, runW, fr.key.color)
		}
	}
	fr.open = false
	t.draw.runBuf = t.draw.runBuf[:0]
	fr.cols = 0
}

// emitCell draws one cell's glyph at the pixel-snapped origin (x, y). w is the
// snapped width of the cell box (cell.Width columns), passed in rather than
// recomputed here so it is the difference of two snapped column origins and
// therefore tiles exactly with the neighbouring cells' boxes.
func (t *Term) emitCell(dc *gui.DrawContext, x, y, w float32, cell cell, k runKey, base gui.TextStyle) {
	cs := base
	cs.Color = k.color
	cs.Typeface = k.typeface
	cs.Underline = false
	cs.Strikethrough = k.strikethrough
	// Tell go-glyph the cell box this glyph occupies: a width-2 emoji fills 2
	// cells instead of the font's narrower natural advance, and a CJK
	// ideograph fills 2 cells instead of leaving a gap (see cellBox).
	cs = t.cellBox(cs, int(cell.Width), w)
	dc.Text(x, y, t.cellText(cell), cs)
	if k.ulStyle != ulNone {
		t.drawUnderlineDecor(dc, x, y, w, k.ulStyle, k.ulColor)
	}
	if k.overline {
		t.drawOverlineDecor(dc, x, y, w, k.color)
	}
}

// lastRow says this run covers the whole bottom-most drawn row, the only run
// allowed to bleed downward — see bleedToEdge.
func (t *Term) fillRun(dc *gui.DrawContext, row, c0, c1 int, color gui.Color, yOff float32, lastRow bool) {
	if color == t.grid.defaultBG() {
		return // canvas already painted with default bg.
	}
	// Snapped like the text so a run's edges land on the same pixel columns
	// as the glyphs drawn over it — an unsnapped fill leaves a half-lit seam
	// between adjacent background colors.
	x := t.colX(c0)
	y := t.rowY(row, yOff)
	// Sizes are differences against the origins already computed above, which
	// is both cheaper than spanW/rowH here and the same value.
	// Both axes bleed into the sub-cell remainder — see bleedToEdge. A run
	// whose color *is* the default returned above, so the remainder correctly
	// keeps the canvas fill in the case where the two agree.
	w := bleedSnapped(x, t.colX(c1)-x,
		float32(c0)*t.cellW, float32(c1-c0)*t.cellW, dc.Width, t.cellW)
	h := t.rowY(row+1, yOff) - y
	if lastRow {
		h = bleedSnapped(y, h,
			float32(row)*t.cellH+yOff, t.cellH, dc.Height, t.cellH)
	}
	t.fillAround(dc, x, y, w, h, color, row, t.draw.phRects)
}

// fillAround fills the rectangle (x, y, w, h), except the areas that placeholder
// images cover. Images are the canvas back layer, so a fill over one hides it.
// The first image that overlaps cuts the rectangle into at most four pieces,
// and each piece is tested against the images that follow. It does not allocate.
//
// row is the viewport row of the fill. rects are in ascending sr0 order, so the
// search stops at the first image that starts below that row.
func (t *Term) fillAround(
	dc *gui.DrawContext, x, y, w, h float32, color gui.Color,
	row int, rects []placeholderRect,
) {
	for i := range rects {
		p := &rects[i]
		if p.sr0 > max(row, 0) {
			break
		}
		if p.hx1 <= p.hx0 || p.hy1 <= p.hy0 ||
			p.hx0 >= x+w || p.hx1 <= x || p.hy0 >= y+h || p.hy1 <= y {
			continue
		}
		rest := rects[i+1:]
		// Above and below take the full width; left and right take only the
		// height that the image shares with the fill.
		if p.hy0 > y {
			t.fillAround(dc, x, y, w, p.hy0-y, color, row, rest)
		}
		if p.hy1 < y+h {
			t.fillAround(dc, x, p.hy1, w, y+h-p.hy1, color, row, rest)
		}
		y0 := max(y, p.hy0)
		h0 := min(y+h, p.hy1) - y0
		if p.hx0 > x {
			t.fillAround(dc, x, y0, p.hx0-x, h0, color, row, rest)
		}
		if p.hx1 < x+w {
			t.fillAround(dc, p.hx1, y0, x+w-p.hx1, h0, color, row, rest)
		}
		return
	}
	dc.FilledRect(x, y, w, h, color)
}

// bleedToEdge extends a run that already abuts the canvas edge so it covers
// the sub-cell remainder beyond it, and returns interior runs unchanged.
//
// rows and cols are floor(canvas/cell), so up to one cell short of the right
// edge and one short of the bottom belongs to no cell and keeps whatever the
// canvas was filled with — the theme's background. That is invisible while the
// theme's background is also what the content uses, and obvious the moment it
// isn't: a full-screen app with a dark palette running under a light theme
// gets a bright rim down its right side and along its bottom. Extending the
// run that already abuts the edge is what every other emulator does, and it
// costs nothing — the rect was being drawn anyway.
//
// start/size describe the run along one axis, extent is the canvas size on
// that axis, and cell is the cell size. The test is "does this run reach
// within one cell of the edge"; an interior run that stretched would paint
// over its neighbour.
//
// The vertical bleed carries one further restriction, matching Ghostty's
// window-padding-color=extend: it applies only when the whole last row is a
// single background color. A partial-width colored run — fish's history-search
// highlight sitting on the bottom row, a shell prompt segment — would otherwise
// paint a detached block of color into the strip under the text, which reads as
// a phantom highlight on a line that does not exist. Falling back to the canvas
// fill for a multi-colored last row costs at most a thin default-colored strip
// under a status bar, which is what the other emulators show there anyway.
//
// The abutment test alone identifies the last column, but not the last row: smooth
// scrolling shifts every row down by ViewSubPx (0 ≤ ViewSubPx < cellH), so
// once the offset exceeds the canvas remainder the *second*-to-last row also
// ends within a cell of the bottom while a row still sits below it. fillRun
// therefore gates the vertical call on the row index, and this function only
// decides how far the bleed reaches.
// bleedSnapped applies bleedToEdge to a pixel-snapped run: it decides on the
// *unsnapped* geometry and measures the extension from the snapped origin.
//
// The decision cannot use the snapped edge. Snapping moves it up to half a
// pixel either way, so on a canvas whose remainder is just under one cell —
// roughly one window width in cell-width/0.5, which is common enough to see —
// a snap in the shrinking direction pushes the remainder past a full cell and
// the test stops firing. The result is the unpainted rim bleedToEdge exists to
// prevent. Snapping in the growing direction is harmless by comparison: the
// remainder goes slightly negative, the `rest > size` guard rejects it, and
// the run keeps its own width.
func bleedSnapped(snapStart, snapSize, idealStart, idealSize, extent, cell float32) float32 {
	if bleedToEdge(idealStart, idealSize, extent, cell) == idealSize {
		return snapSize
	}
	// Only reachable with a degenerate (sub-half-pixel) cell metric, where the
	// snapped origin can land past the canvas edge the ideal one sat inside.
	// A negative dimension is worse than no bleed.
	if extent-snapStart < snapSize {
		return snapSize
	}
	return extent - snapStart
}

func bleedToEdge(start, size, extent, cell float32) float32 {
	if rest := extent - start; rest > size && extent-(start+size) < cell {
		return rest
	}
	return size
}
