package workspace

import (
	"testing"

	"github.com/go-gui-org/go-gui/gui"
)

func TestTabDropIndex(t *testing.T) {
	// Equal widths 100: mids 50,150,250.
	eq := []float32{50, 150, 250}
	cases := []struct {
		name        string
		mids        []float32
		from        int
		left, right float32
		want        int
	}{
		{"rest", eq, 0, 0, 100, 0},
		// Right edge just short of the neighbor's midpoint (150): no swap.
		{"right short of mid", eq, 0, 49, 149, 0},
		// Half a neighbor's width of travel is enough.
		{"right past mid", eq, 0, 51, 151, 1},
		{"right passes two", eq, 0, 151, 251, 2},
		{"left short of mid", eq, 2, 151, 251, 2},
		{"left past mid", eq, 2, 149, 249, 1},
		{"clamp right", eq, 0, 9000, 9100, 2},
		{"clamp left", eq, 2, -500, -400, 0},
		// Narrow tab (0..20) onto a wide neighbor (20..220, mid 120): the
		// right edge must reach 120.
		{"unequal no early swap", []float32{10, 120}, 0, 95, 115, 0},
		{"unequal swap", []float32{10, 120}, 0, 101, 121, 1},
		// Post-swap layout: wide 0..200 (mid 100), narrow 200..220. The
		// copy sits just past the swap point; it must not flip back.
		{"unequal no flip back", []float32{100, 210}, 1, 101, 121, 1},
		{"unequal flip back", []float32{100, 210}, 1, 99, 119, 0},
	}
	for _, c := range cases {
		if got := tabDropIndex(c.mids, c.from, c.left, c.right); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func idsOf(ws *Workspace) string {
	s := ""
	for _, t := range ws.tabs {
		s += t.id
	}
	return s
}

// replaceTabs swaps the workspace's shell-backed tabs for bare fixture tabs.
// The shells are closed first: Close only reaches tabs still in ws.tabs, so
// dropping them unclosed would leak a process per test.
func replaceTabs(ws *Workspace, ids ...string) {
	for _, tb := range ws.tabs {
		tb.closeAll()
	}
	ws.tabs = ws.tabs[:0]
	for _, id := range ids {
		ws.tabs = append(ws.tabs, &tab{id: id})
	}
}

func TestMoveTab(t *testing.T) {
	mk := func(active int) *Workspace {
		ws := newLiveWorkspace(t)
		replaceTabs(ws, "a", "b", "c", "d")
		ws.activeTab = active
		return ws
	}
	ws := mk(0)
	if !ws.moveTab(0, 2) || idsOf(ws) != "bcad" {
		t.Errorf("0->2 = %s", idsOf(ws))
	}
	if ws.tabs[ws.activeTab].id != "a" {
		t.Errorf("active followed moved tab: got %s", ws.tabs[ws.activeTab].id)
	}
	ws = mk(3)
	if !ws.moveTab(3, 1) || idsOf(ws) != "adbc" || ws.activeTab != 1 {
		t.Errorf("3->1 = %s active %d", idsOf(ws), ws.activeTab)
	}
	// A different tab is active: it must keep its identity.
	ws = mk(1) // b
	ws.moveTab(0, 3)
	if idsOf(ws) != "bcda" || ws.tabs[ws.activeTab].id != "b" {
		t.Errorf("other active: %s active %d", idsOf(ws), ws.activeTab)
	}
	ws = mk(2) // c
	ws.moveTab(3, 0)
	if idsOf(ws) != "dabc" || ws.tabs[ws.activeTab].id != "c" {
		t.Errorf("other active 2: %s active %d", idsOf(ws), ws.activeTab)
	}
	if ws.moveTab(1, 1) || ws.moveTab(-1, 2) || ws.moveTab(0, 9) {
		t.Error("invalid move reported change")
	}
}

func TestDragTab(t *testing.T) {
	ws := newLiveWorkspace(t)
	replaceTabs(ws, "a", "b", "c")
	ws.activeTab = 0
	a := ws.tabs[0]
	mids := []float32{50, 150, 250}
	ws.tabMids = append([]float32(nil), mids...)
	started := false
	if ws.dragTab(a, 50, 52, &started) || started {
		t.Error("under-threshold travel changed order")
	}
	if !ws.dragTab(a, 50, 160, &started) || idsOf(ws) != "bac" {
		t.Errorf("past threshold: %s", idsOf(ws))
	}
	// Mids are stale after a swap: no action until the next layout.
	if ws.dragTab(a, 50, 260, &started) {
		t.Error("acted on stale mids")
	}
	// Length mismatch also skips.
	ws.tabMids = []float32{1, 2}
	if ws.dragTab(a, 50, 260, &started) {
		t.Error("acted on wrong-length mids")
	}
}

func pressCtx(ws *Workspace, b gui.MouseButton) (gui.EventCtx, *gui.Event) {
	e := &gui.Event{MouseButton: b}
	return gui.EventCtx{Event: e, Layout: &gui.Layout{Shape: &gui.Shape{}}, Window: ws.w}, e
}

func TestTabPress(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.addTab()
	ws.addTab()
	ws.activateTab(0)
	press := ws.tabPress(ws.tabs[1])
	c, e := pressCtx(ws, gui.MouseRight)
	press(c)
	if e.IsHandled || ws.activeTab != 1 {
		t.Errorf("right press: handled=%v active=%d", e.IsHandled, ws.activeTab)
	}
	ws.activateTab(0)
	c, e = pressCtx(ws, gui.MouseLeft)
	press(c)
	if !e.IsHandled || ws.activeTab != 1 {
		t.Errorf("left press: handled=%v active=%d", e.IsHandled, ws.activeTab)
	}
}

func TestTabPress_TakeoverNoop(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.addTab()
	ws.activateTab(0)
	ws.helpVisible = true
	c, e := pressCtx(ws, gui.MouseLeft)
	ws.tabPress(ws.tabs[1])(c)
	if e.IsHandled || ws.activeTab != 0 {
		t.Errorf("takeover: handled=%v active=%d", e.IsHandled, ws.activeTab)
	}
}

// The bar's AmendLayout fills one ascending midpoint per tab.
func TestTabBar_RecordsMids(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.addTab()
	ws.addTab()
	layout := gui.GenerateViewLayout(ws.tabBarView(), ws.w)
	// GenerateViewLayout does not arrange, so give each child a position, then
	// call the hook directly. Rules (odd children) must be skipped.
	for i := range layout.Children {
		layout.Children[i].Shape.X = float32(i * 100)
		layout.Children[i].Shape.Width = 40
	}
	ws.recordTabMids(gui.EventCtx{Layout: &layout, Window: ws.w})
	if len(ws.tabMids) != 3 {
		t.Fatalf("mids = %v, want 3", ws.tabMids)
	}
	for i := 1; i < len(ws.tabMids); i++ {
		if ws.tabMids[i] <= ws.tabMids[i-1] {
			t.Errorf("mids not ascending: %v", ws.tabMids)
		}
	}
}

// While dragging, the dragged tab's slot is an empty gap and a floating copy
// rides last in the bar. The hook must still report one mid per tab, and the
// copy's offset must stay inside the bar.
func TestTabBar_DragGapAndCopy(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.addTab()
	ws.addTab()
	ws.tabBarX, ws.tabBarW = 10, 300
	ws.tabDrag = &tabDragState{t: ws.tabs[1], grab: 20, width: 80, ptr: 5000, started: true}
	if got := ws.dragCopyX(); got != 220 {
		t.Errorf("copy x = %v, want clamp 220", got)
	}
	ws.tabDrag.ptr = -50
	if got := ws.dragCopyX(); got != 0 {
		t.Errorf("copy x = %v, want clamp 0", got)
	}
	layout := gui.GenerateViewLayout(ws.tabBarView(), ws.w)
	floats := 0
	for i := range layout.Children {
		if sh := layout.Children[i].Shape; sh.Float {
			floats++
			// Checked before the loop overwrites widths: the copy must keep
			// the tab's width, not shrink to its text.
			if sh.Width != 80 {
				t.Errorf("copy width = %v, want 80", sh.Width)
			}
		}
		layout.Children[i].Shape.X = float32(i * 100)
		layout.Children[i].Shape.Width = 40
	}
	if floats != 1 {
		t.Fatalf("floating copies = %d, want 1", floats)
	}
	ws.recordTabMids(gui.EventCtx{Layout: &layout, Window: ws.w})
	if len(ws.tabMids) != 3 {
		t.Errorf("mids = %v, want 3 (float skipped)", ws.tabMids)
	}
}

// A takeover that opens mid-drag must stop reordering.
func TestDragTab_TakeoverBlocks(t *testing.T) {
	ws := newLiveWorkspace(t)
	replaceTabs(ws, "a", "b", "c")
	ws.tabMids = []float32{50, 150, 250}
	started := false
	ws.helpVisible = true
	if ws.dragTab(ws.tabs[0], 50, 400, &started) || idsOf(ws) != "abc" {
		t.Errorf("reordered under takeover: %s", idsOf(ws))
	}
}

// Cancel and release share one path; it must clear the drag state.
func TestEndTabDrag_Clears(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.tabDrag = &tabDragState{t: ws.tabs[0], started: true}
	ws.endTabDrag()
	if ws.tabDrag != nil {
		t.Error("drag state survived endTabDrag")
	}
}

// The floating copy shares the gap's shape ID, so it must opt out of the
// layout transition or it slides away from the pointer.
func TestTabDragCopy_SnapsAnim(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.addTab()
	ws.tabDrag = &tabDragState{t: ws.tabs[0], width: 80, started: true}
	layout := gui.GenerateViewLayout(ws.tabDragCopy(gui.CurrentTheme(), 0), ws.w)
	if layout.Shape.AnimSnap != gui.AnimSnapAll {
		t.Errorf("AnimSnap = %v, want AnimSnapAll", layout.Shape.AnimSnap)
	}
}
