package term

import "math"

// Grid-side graphics buffer management: registering decoded images
// (AddGraphic / AddGraphicKitty), moving and trimming their origins as
// rows scroll, and removing them (occlusion by painted-over cells, KGP
// deletes). Image *decoding* lives in graphics.go; the grid half of the
// virtual (Unicode-placeholder) layer lives in grid_virtual.go.

// mainGraphics returns the main screen's image list and its occlusion bound:
// the live pair when the main screen is active, the stashed pair while the alt
// screen is up. Marks and graphics describe main-screen content, so the reflow
// and scrollback-trim paths address the main list either way.
func (g *grid) mainGraphics() (*[]graphic, *int) {
	if g.AltActive {
		return &g.mainSaved.graphics, &g.mainSaved.occludeMaxR
	}
	return &g.Graphics, &g.occludeMaxR
}

// gfxTrim drops `extra` rows from the front of every origin in list,
// discarding any whose covered range falls entirely above row 0. The
// vacated tail is cleared so dropped placements (and their file paths)
// are not pinned by the backing array.
func gfxTrim(list []graphic, extra int) []graphic {
	if len(list) == 0 {
		return list
	}
	j := 0
	for _, gr := range list {
		gr.OriginR -= extra
		if gr.OriginR+gr.Rows > 0 {
			list[j] = gr
			j++
		}
	}
	clear(list[j:])
	return list[:j]
}

// gfxShift applies a flat delta to every origin in list, dropping any pushed
// outside [0, total). bound is the list's occlusion bound, marked unknown when
// origins moved down (the invariant allows too high, never too low).
func gfxShift(list *[]graphic, bound *int, delta, total int) {
	if len(*list) == 0 {
		return
	}
	j := 0
	for _, gr := range *list {
		gr.OriginR += delta
		if gr.OriginR+gr.Rows > 0 && gr.OriginR < total {
			(*list)[j] = gr
			j++
		}
	}
	clear((*list)[j:])
	*list = (*list)[:j]
	if delta > 0 {
		*bound = occludeBoundUnknown
	}
}

// gfxDropSrc removes every placement in list drawing the file at src,
// reporting how many went. The vacated tail is cleared so the dropped
// file paths are not pinned by the backing array.
func gfxDropSrc(list []graphic, src string) ([]graphic, int) {
	j, removed := 0, 0
	for _, gr := range list {
		if gr.Src == src {
			removed++
			continue
		}
		list[j] = gr
		j++
	}
	clear(list[j:])
	return list[:j], removed
}

// scrollGraphicsRegion moves the active screen's images with a region scroll
// whose rows did *not* go into scrollback — the alt screen (which never pushes)
// and any DECSTBM region on the main screen. Where rows are pushed instead, the
// content-row space absorbs the scroll and origins stay put; here the text
// slides under fixed origins, so an image would drift away from the cells it
// was placed on and the occlusion rectangle would stop describing it.
//
// top/bottom are the inclusive live-screen region rows and n the row count;
// down selects the SD/IL direction. Images that leave the region are dropped,
// matching the text that scrolled out with them. Caller holds Mu.
func (g *grid) scrollGraphicsRegion(top, bottom, n int, down bool) {
	if n <= 0 || len(g.Graphics) == 0 {
		return
	}
	base := g.Scrollback.Len()
	rTop, rBot := base+top, base+bottom // inclusive, content coordinates
	delta := -n
	if down {
		delta = n
	}
	j := 0
	for _, gr := range g.Graphics {
		// Only images overlapping the scrolled region move; one sitting
		// outside it (scrollback, or rows the region excludes) is untouched.
		if gr.OriginR+gr.Rows > rTop && gr.OriginR <= rBot {
			gr.OriginR += delta
			if gr.OriginR+gr.Rows <= rTop || gr.OriginR > rBot {
				continue // scrolled out of the region entirely
			}
		}
		g.Graphics[j] = gr
		j++
	}
	clear(g.Graphics[j:])
	g.Graphics = g.Graphics[:j]
	if down {
		g.occludeMaxR = occludeBoundUnknown // origins moved down
	}
}

// dropGraphicsInArea removes every image that touches live rows [top..bottom]
// and columns [from,to). Unlike occludeGraphics it also removes Kitty
// placements: a scroll limited to some columns cannot move part of an image.
// Caller holds Mu.
func (g *grid) dropGraphicsInArea(top, bottom, from, to int) {
	base := g.Scrollback.Len()
	j := 0
	for _, gr := range g.Graphics {
		if gr.OriginR <= base+bottom && gr.OriginR+gr.Rows > base+top &&
			gr.OriginC < to && gr.OriginC+gr.Cols > from {
			continue
		}
		g.Graphics[j] = gr
		j++
	}
	clear(g.Graphics[j:])
	g.Graphics = g.Graphics[:j]
}

// trimGraphics drops `extra` rows from the front of all graphic origins,
// discarding any whose covered range falls entirely above row 0. Called
// after scrollback is trimmed. Both screens' lists are anchored to the same
// content-row space, so an alt screen's own images move with them. Caller
// holds Mu.
func (g *grid) trimGraphics(extra int) {
	if extra <= 0 {
		return
	}
	g.Graphics = gfxTrim(g.Graphics, extra)
	if g.AltActive {
		g.mainSaved.graphics = gfxTrim(g.mainSaved.graphics, extra)
	}
}

// remapGraphics rewrites main-screen graphic origins from the mapping
// logicalReflow produced: rows[i] is the new content row of the main list's
// entry i, -1 meaning the re-wrap discarded it. Length mismatches are ignored
// defensively — a short slice simply drops the unmapped tail. Caller holds Mu.
func (g *grid) remapGraphics(rows []int) {
	list, bound := g.mainGraphics()
	if len(*list) == 0 {
		return
	}
	j := 0
	for i, gr := range *list {
		if i >= len(rows) || rows[i] < 0 {
			continue
		}
		gr.OriginR = rows[i]
		(*list)[j] = gr
		j++
	}
	clear((*list)[j:])
	*list = (*list)[:j]
	*bound = occludeBoundUnknown // re-wrap moved origins arbitrarily
}

// shiftGraphics applies a flat delta to every main-screen graphic origin. Only
// correct when no re-wrap happened (rows kept their identity); the reflow path
// uses remapGraphics instead. The alt screen's own images are shifted by
// Resize directly, alongside the selection, since they only ever move by the
// flat scrollback delta.
func (g *grid) shiftGraphics(delta, total int) {
	list, bound := g.mainGraphics()
	gfxShift(list, bound, delta, total)
}

// AddGraphic registers a decoded image at the cursor's current content
// position and blanks the cells it covers. cellPxW/cellPxH from the
// most recent measurement determine the cell rectangle; if those are
// zero (no frame drawn yet) a single-cell footprint is used. Caller
// holds Mu.
func (g *grid) AddGraphic(src string, widthPx, heightPx int) (int, int) {
	return g.addGraphicCells(src, widthPx, heightPx, 0, 0)
}

// AddGraphicKitty is AddGraphic for the Kitty Graphics Protocol: the
// placement records the KGP image id so a later delete (`a=d,d=i,i=…`) can
// find it. wantCols/wantRows carry the c=/r= cell footprint the client asked
// for; zero means "derive it from the pixel size". Caller holds Mu.
func (g *grid) AddGraphicKitty(
	src string, widthPx, heightPx, wantCols, wantRows int, id uint32,
) (int, int) {
	cols, rows := g.addGraphicCells(src, widthPx, heightPx, wantCols, wantRows)
	if cols <= 0 || rows <= 0 {
		return 0, 0 // rejected: nothing was appended to tag
	}
	last := &g.Graphics[len(g.Graphics)-1]
	last.ID, last.kgp = id, true
	return cols, rows
}

// dropCoveredKittyPlacements removes every older Kitty placement with the same image
// id and the same rectangle as g.Graphics[newest], which must be the last entry.
//
// A client that animates by sending a=T again at the same place (timg plays a video
// this way, one frame per transmission) would otherwise add one placement per frame.
// Each one stays in the list and is drawn again on every frame, under the newer ones,
// until maxGraphics evicts it: 256 full-size images per frame for a video.
//
// Nothing visible is lost. A re-transmission of an id has already pointed the id's
// placements at the new file (retargetGraphicsSrc), so an older placement with the
// same id and rectangle draws the same pixels in the same place as the new one.
// Placements of another id, or of this id at another rectangle, stay: Kitty keeps
// them, and an image with alpha shows what is under it.
//
// Only kittyDisplay calls it, and only for a=T: kitty makes a new placement for each
// a=p that names no placement id.
//
// Compacts in place, so it does not allocate. Caller holds Mu.
func (g *grid) dropCoveredKittyPlacements(newest int) {
	n := g.Graphics[newest]
	j := 0
	for i, gr := range g.Graphics {
		if i != newest && gr.kgp && gr.ID == n.ID &&
			gr.OriginR == n.OriginR && gr.OriginC == n.OriginC &&
			gr.Cols == n.Cols && gr.Rows == n.Rows {
			continue
		}
		g.Graphics[j] = gr
		j++
	}
	if j != len(g.Graphics) {
		// Zero the tail so the dropped entries' strings can be collected. No repaint
		// is needed: the new placement covers the same cells and addGraphicCells
		// already marked those rows dirty.
		clear(g.Graphics[j:])
		g.Graphics = g.Graphics[:j]
	}
}

// dropImagesUnderOpaque removes every older non-Kitty image (sixel, iTerm2) that lies
// entirely inside the rectangle of g.Graphics[newest], which must be the last entry
// and must be an opaque image. The caller checks the opacity; this function trusts it.
//
// An opaque image hides all of what is under it, so nothing visible is lost. A video
// played as sixel (timg) draws each frame over the last one at the same place; without
// this each frame stays in the list and is drawn again on every frame, under the newer
// ones, until maxGraphics evicts it. An image only partly under the new one stays,
// because the part outside is still visible. Kitty placements are their own layer and
// are not touched.
//
// Compacts in place, so it does not allocate. Caller holds Mu.
func (g *grid) dropImagesUnderOpaque(newest int) {
	n := g.Graphics[newest]
	j := 0
	for i, gr := range g.Graphics {
		if i != newest && !gr.kgp &&
			gr.OriginR >= n.OriginR && gr.OriginR+gr.Rows <= n.OriginR+n.Rows &&
			gr.OriginC >= n.OriginC && gr.OriginC+gr.Cols <= n.OriginC+n.Cols {
			continue
		}
		g.Graphics[j] = gr
		j++
	}
	if j != len(g.Graphics) {
		// Zero the tail so the dropped entries' strings can be collected. No repaint
		// is needed: the new image covers the same cells and addGraphicCells already
		// marked those rows dirty. occludeMaxR may now be too high, which its
		// invariant allows.
		clear(g.Graphics[j:])
		g.Graphics = g.Graphics[:j]
	}
}

// occludeGraphics drops every non-Kitty image whose covered rectangle
// intersects rows [lr, lr+n) of the live screen, columns [from, to).
//
// Sixel and iTerm2 inline images have no delete sequence: an application
// clears one by painting over the cells it occupies, which is exactly what
// yazi does when the preview moves off an image. Without this the picture
// stays on screen for the rest of the session. Kitty placements are exempt —
// KGP is explicit about images being their own layer that text does not
// disturb, so those go away only via a=d (see kittyDeleteID) or an ED 2 / ED 3
// screen clear (see clearKittyGraphics).
//
// Callers guard on len(g.Graphics) != 0 so the common no-image case costs one
// length check on the write path. Caller holds Mu.
func (g *grid) occludeGraphics(lr, n, from, to int) {
	// g.Graphics is the active screen's list — EnterAlt parks the main
	// screen's images out of reach — so a full-screen app painting over its
	// own alt rows can only ever clear images it placed itself.
	base := g.Scrollback.Len()
	// Every occludable image sits entirely in scrollback, so no live-screen
	// write can reach one. Skipping here is what keeps a long previewer
	// session — which parks images in scrollback up to maxGraphics — from
	// paying a full scan on every glyph written afterwards.
	if g.occludeMaxR <= base {
		return
	}
	top, bottom := base+lr, base+lr+n // [top, bottom)
	j, removed, maxR := 0, 0, 0
	for _, gr := range g.Graphics {
		if !gr.kgp && gr.OriginR < bottom && top < gr.OriginR+gr.Rows &&
			gr.OriginC < to && from < gr.OriginC+gr.Cols {
			removed++
			continue
		}
		if !gr.kgp && gr.OriginR+gr.Rows > maxR {
			maxR = gr.OriginR + gr.Rows
		}
		g.Graphics[j] = gr
		j++
	}
	// The loop saw every graphic, so this tightens the bound exactly — the
	// one place it is ever allowed to shrink.
	g.occludeMaxR = maxR
	if removed > 0 {
		clear(g.Graphics[j:])
		g.Graphics = g.Graphics[:j]
		g.markAllDirty()
	}
}

// graphicsUseSrc reports whether any placement draws the file at src. Caller
// holds Mu.
func (g *grid) graphicsUseSrc(src string) bool {
	for _, gr := range g.Graphics {
		if gr.Src == src {
			return true
		}
	}
	// The parked main-screen list counts too: its files must survive the alt
	// screen or the images come back to a dead path on ExitAlt.
	for _, gr := range g.mainSaved.graphics {
		if gr.Src == src {
			return true
		}
	}
	// Virtual placements have no rectangle but do have a file: a placeholder
	// cell on screen draws it, so evicting it out from under them would blank
	// a visible image.
	return g.virtualUseSrc(src)
}

// deleteGraphicsBySrc drops every placement drawing the file at src. Used when
// the backing file is removed, so the renderer never reaches for a dead path.
// Caller holds Mu.
func (g *grid) deleteGraphicsBySrc(src string) {
	var removed int
	g.Graphics, removed = gfxDropSrc(g.Graphics, src)
	if removed > 0 {
		g.markAllDirty()
	}
	// The parked main-screen list is purged too: the file is gone, so a
	// placement restored by ExitAlt would draw a dead path. Nothing on screen
	// changes, so no repaint is needed for that half.
	g.mainSaved.graphics, _ = gfxDropSrc(g.mainSaved.graphics, src)
	g.deleteVirtualBySrc(src)
}

// deleteGraphics removes Kitty placements: every one when all is set (KGP
// `d=a`), otherwise those carrying the given Kitty image id.
//
// Only KGP placements are touched. `a=d` is a Kitty command and Kitty owns
// only its own layer — a sixel or iTerm2 image is removed by painting over it
// (see occludeGraphics), never by a delete sequence, so `d=a` must leave those
// alone even though they share one Graphics list.
//
// Dropping the placement is the visible half of a KGP delete — freeing the
// stored image data alone leaves the picture on screen forever. The cells
// under the image were blanked when it was added and stay blank, but the
// image layer changed, so the screen is marked dirty to force a repaint.
// Caller holds Mu.
func (g *grid) deleteGraphics(id uint32, all bool) {
	if len(g.Graphics) == 0 {
		return
	}
	j := 0
	for _, gr := range g.Graphics {
		if gr.kgp && (all || (id != 0 && gr.ID == id)) {
			continue
		}
		g.Graphics[j] = gr
		j++
	}
	if j != len(g.Graphics) {
		clear(g.Graphics[j:])
		g.Graphics = g.Graphics[:j]
		g.markAllDirty()
	}
}

// areaPx is the whole-pixel size of n cells, as the size reports (CSI 14 t,
// TIOCSWINSZ) give it. The footprint code must use the same arithmetic to
// recognize such a size. The explicit float32 conversion stops the compiler from
// fusing the multiply and add, which can change the result by one pixel.
func areaPx(n int, cell float32) int {
	return int(float32(float32(n)*cell) + 0.5)
}

// cellsForPixels converts a pixel size to the cell footprint that covers it,
// rounding up. Falls back to a single cell when the cell size has not been
// measured yet (no frame drawn). Caller holds Mu.
//
// The real cell size is fractional, but a client only sees whole pixels. An
// image that it sized from a report must not get one row or column more than it
// meant: that extra row holds the client's own text, and a repaint of it removes
// the whole image (see occludeGraphics).
func (g *grid) cellsForPixels(widthPx, heightPx int) (int, int) {
	if g.CellPxW <= 0 || g.CellPxH <= 0 {
		return 1, 1
	}
	return cellSpan(widthPx, g.CellPxW, g.Cols), cellSpan(heightPx, g.CellPxH, g.Rows)
}

// cellsForSixel is cellsForPixels for a sixel image. Sixel has no way to give a
// size in cells, so a client builds the pixel size from the cell size that
// CSI 16 t reports. Other image sizes (a file's natural size) must not get this
// treatment. Caller holds Mu.
func (g *grid) cellsForSixel(widthPx, heightPx int) (int, int) {
	if g.CellPxW <= 0 || g.CellPxH <= 0 {
		return 1, 1
	}
	return sixelSpan(widthPx, g.CellPxW, g.Cols), sixelSpan(heightPx, g.CellPxH, g.Rows)
}

// cellSpan is the number of cells that px pixels cover along one axis. cell is
// the real size of one cell and must be positive. screen is the number of cells
// on that axis.
func cellSpan(px int, cell float32, screen int) int {
	// A size for the full screen keeps every cell.
	if px == areaPx(screen, cell) {
		return max(screen, 1)
	}
	// A whole-area size is rounded, so it is at most 0.5px too large. Whole-number
	// cell sizes give the same result with or without this term.
	return max(int(math.Ceil((float64(px)-0.5)/float64(cell))), 1)
}

// sixelSpan is cellSpan, plus the CSI 16 t case. That report rounds the cell size
// to a whole pixel. A client that multiplies a rounded-up value sends an exact
// multiple of it, which is more pixels than the real cells hold; the multiple
// gives the count it meant. Do not divide every size by the rounded value: the
// error adds up per cell, and a large image would lose rows or columns.
func sixelSpan(px int, cell float32, screen int) int {
	r := int(math.Round(float64(cell)))
	if float32(r) > cell && px%r == 0 && px != areaPx(screen, cell) {
		return max(px/r, 1)
	}
	return cellSpan(px, cell, screen)
}

// addSixel is AddGraphic with the sixel footprint rule (see cellsForSixel).
// Caller holds Mu.
func (g *grid) addSixel(src string, widthPx, heightPx int) (int, int) {
	cols, rows := g.cellsForSixel(widthPx, heightPx)
	return g.addGraphicCells(src, widthPx, heightPx, cols, rows)
}

// addGraphicCells is AddGraphic with an explicit cell footprint. Non-positive
// cols/rows mean "derive from the pixel size", which is what every caller but
// the OSC 1337 width=/height= path wants. The clamps apply either way: an
// explicit size is still capped to MaxGridDim in both axes and truncated at
// the right margin. Caller holds Mu.
func (g *grid) addGraphicCells(src string, widthPx, heightPx, cols, rows int) (int, int) {
	if src == "" || widthPx <= 0 || heightPx <= 0 {
		return 0, 0
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = g.cellsForPixels(widthPx, heightPx)
	}
	if cols > MaxGridDim {
		cols = MaxGridDim
	}
	if rows > MaxGridDim {
		rows = MaxGridDim
	}
	originR := g.Scrollback.Len() + g.CursorR
	originC := g.viewCol()
	if originC+cols > g.Cols {
		cols = g.Cols - originC
		if cols <= 0 {
			return 0, 0
		}
	}
	if len(g.Graphics) >= maxGraphics {
		copy(g.Graphics, g.Graphics[1:])
		g.Graphics = g.Graphics[:maxGraphics-1]
	}
	// Widen the occlusion bound. AddGraphicKitty marks the entry kgp only
	// afterwards, so a KGP placement widens it too — costing at most a scan
	// that finds nothing, never a missed occlusion.
	if end := originR + rows; end > g.occludeMaxR {
		g.occludeMaxR = end
	}
	g.Graphics = append(g.Graphics, graphic{
		Src:      src,
		OriginR:  originR,
		OriginC:  originC,
		Cols:     cols,
		Rows:     rows,
		WidthPx:  widthPx,
		HeightPx: heightPx,
	})
	blank := blankCell(defaultColor, defaultColor, 0)
	for r := range rows {
		lr := g.CursorR + r
		if lr < 0 || lr >= g.Rows {
			continue
		}
		for c := range cols {
			cc := originC + c
			if cc < 0 || cc >= g.Cols {
				continue
			}
			g.row(lr)[cc] = blank
		}
		g.RowWrapped[lr] = false
		g.markDirty(lr)
	}
	return cols, rows
}

// clearKittyGraphics removes Kitty placements on an ED 2 / ED 3 erase. This
// is the one erase Kitty honors for its own layer: kitty's
// screen_erase_in_display calls grman_clear for modes 2 and 3 (and only those
// — ED 0/1, EL and ECH leave placements standing, which is why occludeGraphics
// skips them everywhere else).
//
// all selects ED 3 ("erase saved lines"): every placement goes, including ones
// already scrolled into scrollback. Without it only placements still reaching
// the live screen go — kitty's clear_filter_func, `start_row + rows > 0`, which
// in content-row space is "ends at or below the first live row".
//
// Non-Kitty images are left to occludeGraphics: the flat-fill ED path already
// occludes them, and ED 3's scrollback drop trims the rest. Caller holds Mu.
func (g *grid) clearKittyGraphics(all bool) {
	base := g.Scrollback.Len()
	j := 0
	for _, gr := range g.Graphics {
		if gr.kgp && (all || gr.OriginR+gr.Rows > base) {
			continue
		}
		g.Graphics[j] = gr
		j++
	}
	if j != len(g.Graphics) {
		clear(g.Graphics[j:])
		g.Graphics = g.Graphics[:j]
		g.markAllDirty()
	}
	// ED 3 while the alt screen is up still erases saved lines (the main
	// screen's scrollback). A virtual screen has no history, so a flat
	// screen wipe is correct for ED 2, but for ED 3 every parked main-screen
	// Kitty placement must go too — otherwise ExitAlt restores an image that
	// kitty's grman_clear would have removed.
	if all && g.AltActive && len(g.mainSaved.graphics) != 0 {
		j = 0
		for _, gr := range g.mainSaved.graphics {
			if gr.kgp {
				continue
			}
			g.mainSaved.graphics[j] = gr
			j++
		}
		if j != len(g.mainSaved.graphics) {
			clear(g.mainSaved.graphics[j:])
			g.mainSaved.graphics = g.mainSaved.graphics[:j]
			// No repaint: the alt screen is visible.
		}
	}
}

// retargetGraphicsSrc points every placement drawing oldSrc at newSrc. Used
// when a KGP image id is re-transmitted: the id's picture changed, but its
// placements are the same placements and Kitty's semantics are that they now
// show the new content. Deleting them instead would blank a virtual placement
// permanently, since only a fresh a=p re-creates one.
//
// newW/newH are the new picture's pixel size: the placement's cell footprint
// is the client's (c=/r=) and stays, but the source dimensions describe the
// file and must follow it.
//
// The three lists are the same three deleteGraphicsBySrc walks, so after a
// retarget nothing names oldSrc and removing its file is safe. Caller holds
// Mu.
func (g *grid) retargetGraphicsSrc(oldSrc, newSrc string, newW, newH int) {
	if oldSrc == "" || oldSrc == newSrc {
		return
	}
	var changed bool
	for i := range g.Graphics {
		if g.Graphics[i].Src == oldSrc {
			g.Graphics[i].Src = newSrc
			g.Graphics[i].WidthPx, g.Graphics[i].HeightPx = newW, newH
			changed = true
		}
	}
	// The parked main-screen list is retargeted too, so placements restored
	// by ExitAlt draw the new file rather than a removed one. Nothing on
	// screen changes for that half, so it does not force a repaint.
	for i := range g.mainSaved.graphics {
		if g.mainSaved.graphics[i].Src == oldSrc {
			g.mainSaved.graphics[i].Src = newSrc
			g.mainSaved.graphics[i].WidthPx = newW
			g.mainSaved.graphics[i].HeightPx = newH
		}
	}
	for id, v := range g.virtualImages {
		if v.Src == oldSrc {
			v.Src = newSrc
			v.WidthPx, v.HeightPx = newW, newH
			g.virtualImages[id] = v
			changed = true
		}
	}
	if changed {
		g.markAllDirty()
	}
}
