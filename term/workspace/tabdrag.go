package workspace

import (
	"time"

	"github.com/go-gui-org/go-gui/gui"
)

// tabDragThreshold is the pointer travel, in logical pixels, before a press on
// a tab becomes a reorder. Below it the press is a plain click.
const tabDragThreshold float32 = 4

// tabSlide is how long neighbors take to slide into the gap.
const tabSlide = 120 * time.Millisecond

// tabDropIndex returns the slot the dragged tab (currently at index from)
// belongs in, given the dragged copy's left and right edges. The LEADING edge
// decides: moving right, a neighbor is passed once the copy's right edge
// crosses that neighbor's midpoint; moving left, once the left edge does. That
// is about half a neighbor's width of travel, as in a browser. (Comparing the
// copy's center instead needs a whole tab width.)
//
// It does not oscillate with unequal widths. After a swap the neighbor sits on
// the other side of the gap, and the opposite edge must cross its new midpoint
// to swap back; the copy is already past it by half the neighbor's width.
func tabDropIndex(mids []float32, from int, left, right float32) int {
	to := from
	for i := from + 1; i < len(mids) && right > mids[i]; i++ {
		to = i
	}
	if to != from {
		return to
	}
	for i := from - 1; i >= 0 && left < mids[i]; i-- {
		to = i
	}
	return to
}

// recordTabMids is the tab bar's AmendLayout hook. It runs after layout, so
// shape X/Width are window-absolute. Tab buttons are the even children; the
// odd ones are the separator rules. The floating drag copy, when present, is
// out of flow and skipped. Also records the bar's own span so the drag copy
// can be clamped inside it.
func (ws *Workspace) recordTabMids(ctx gui.EventCtx) {
	if s := ctx.Layout.Shape; s != nil {
		ws.tabBarX, ws.tabBarW = s.X, s.Width
	}
	ws.tabMids = ws.tabMids[:0]
	for i := 0; i < len(ctx.Layout.Children); i += 2 {
		if s := ctx.Layout.Children[i].Shape; s != nil && !s.Float {
			ws.tabMids = append(ws.tabMids, s.X+s.Width/2)
		}
	}
}

// tabDragState is a reorder in progress. While it is set and started, the
// dragged tab is drawn as a floating copy that follows the pointer, and its
// slot in the bar is an empty gap of the same width. Main thread only.
type tabDragState struct {
	t       *tab
	grab    float32 // pointer X minus the tab's left edge, at press
	width   float32 // the tab's width, so the gap and copy match it
	ptr     float32 // pointer X, window coordinates
	started bool    // false until travel passes tabDragThreshold
}

// dragCopyX returns the left edge, relative to the bar, of the floating copy.
// Clamped so the copy never leaves the bar.
func (ws *Workspace) dragCopyX() float32 {
	d := ws.tabDrag
	x := d.ptr - d.grab - ws.tabBarX
	if hi := ws.tabBarW - d.width; x > hi {
		x = hi
	}
	if x < 0 {
		x = 0
	}
	return x
}

// tabDragCopy returns the floating copy of the dragged tab, or nil.
func (ws *Workspace) tabDragCopy(theme gui.Theme, idx int) gui.View {
	// Fixed width = the tab's width at press. The tab button fills its parent,
	// so a fit-sized wrapper would shrink it to the title text.
	cfg := tight(gui.FixedFit)
	cfg.Width = ws.tabDrag.width
	cfg.Float = true
	// The tab inside carries the same shape ID as the gap, so the layout
	// transition would otherwise slide the copy from the gap's old slot toward
	// the pointer. Snap it: it must track the pointer exactly.
	cfg.AnimSnap = gui.AnimSnapAll
	cfg.FloatAnchor, cfg.FloatTieOff = gui.FloatTopLeft, gui.FloatTopLeft
	cfg.FloatOffsetX = ws.dragCopyX()
	cfg.Content = []gui.View{ws.tabButton(theme, ws.tabDrag.t, true, idx)}
	return gui.Column(cfg)
}

// tabGap is the empty slot left in the bar for the dragged tab. It keeps the
// tab's ID so the layout transition slides the gap as the neighbors move.
func (ws *Workspace) tabGap(t *tab) gui.View {
	cfg := tight(gui.FixedFill)
	cfg.Width = ws.tabDrag.width
	cfg.ID = t.id + "-tab"
	return gui.Column(cfg)
}

// dragging reports whether t is the tab being dragged right now.
func (ws *Workspace) dragging(t *tab) bool {
	return ws.tabDrag != nil && ws.tabDrag.started && ws.tabDrag.t == t
}

// tabPress returns the press handler for tab t. Any button activates the tab.
// A left press also takes the mouse lock so moves can reorder the tab; a
// release unlocks. A plain click never passes the threshold and so reorders
// nothing.
func (ws *Workspace) tabPress(t *tab) func(gui.EventCtx) {
	return func(ctx gui.EventCtx) {
		// Look the index up now: the view that built this closure may be
		// stale after a reorder.
		for i, o := range ws.tabs {
			if o == t {
				ws.activateTab(i)
				break
			}
		}
		e := ctx.Event
		if e == nil || e.MouseButton != gui.MouseLeft || ws.takeoverVisible() {
			return
		}
		// A press carries shape-relative coordinates, a locked move carries
		// window-absolute ones. Convert the press so both share a frame.
		startX := e.MouseX
		d := &tabDragState{t: t}
		if s := ctx.Layout.Shape; s != nil {
			startX += s.X
			d.grab, d.width = startX-s.X, s.Width
		}
		d.ptr = startX
		ws.tabDrag = d
		ctx.Window.MouseLock(gui.MouseLockCfg{
			MouseMove: func(m gui.EventCtx) {
				d.ptr = m.Event.MouseX
				if ws.dragTab(t, startX, d.ptr, &d.started) {
					return // moveTab already refreshed
				}
				if d.started {
					ws.refresh() // the copy follows the pointer
				}
			},
			MouseUp: func(m gui.EventCtx) {
				ws.endTabDrag()
				m.Window.MouseUnlock()
			},
			// Capture revoked with no release (focus loss, system modal):
			// MouseUp never comes, and the gap and copy would stay on screen.
			// The window unlocks itself; only the drag state needs clearing.
			Cancel: func(*gui.Window) { ws.endTabDrag() },
		})
		ctx.Consume()
	}
}

// endTabDrag clears the drag state and rebuilds the bar: the copy goes away
// and the gap fills with the tab.
func (ws *Workspace) endTabDrag() {
	ws.tabDrag = nil
	ws.refresh()
}

// dragTab moves tab t toward pointer position x (window coordinates). startX
// is where the press landed; *started latches once travel passes the
// threshold, so a wobble back to the start does not stop the drag. Reports
// whether the order changed.
func (ws *Workspace) dragTab(t *tab, startX, x float32, started *bool) bool {
	// Help or the theme browser can open mid-drag (Cmd+/ is global). The bar
	// is hidden then, so reordering behind it would surprise.
	if ws.takeoverVisible() {
		return false
	}
	if !*started {
		d := x - startX
		if d < 0 {
			d = -d
		}
		if d < tabDragThreshold {
			return false
		}
		*started = true
	}
	// Mids go stale for one event after a reorder or close, until the next
	// layout refills them. Skip rather than act on wrong geometry.
	if len(ws.tabMids) != len(ws.tabs) {
		return false
	}
	from := -1
	for i, o := range ws.tabs {
		if o == t {
			from = i
			break
		}
	}
	if from < 0 {
		return false
	}
	// Judge by the copy's edges. Without drag state (tests), treat the
	// pointer as a zero-width copy.
	left, right := x, x
	if ws.tabDrag != nil {
		left = ws.tabDrag.ptr - ws.tabDrag.grab
		right = left + ws.tabDrag.width
	}
	to := tabDropIndex(ws.tabMids, from, left, right)
	if to == from {
		return false
	}
	// Capture positions before the reorder so neighbors slide to their new
	// slots instead of jumping. Needs a live window.
	if ws.w != nil {
		ws.w.AnimateLayout(gui.LayoutTransitionCfg{Duration: tabSlide})
	}
	if !ws.moveTab(from, to) {
		return false
	}
	// The slots just changed, so the midpoints describe the old order. Drop
	// them until the next layout refills them.
	ws.tabMids = ws.tabMids[:0]
	return true
}
