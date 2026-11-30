package workspace

import (
	"testing"

	"github.com/go-gui-org/go-gui/gui"
)

// floatStrips collects floating shapes in the layout tree.
func floatStrips(l *gui.Layout, out *[]*gui.Shape) {
	if s := l.Shape; s != nil && s.Float {
		*out = append(*out, s)
	}
	for i := range l.Children {
		floatStrips(&l.Children[i], out)
	}
}

// stripsOf lays the active tab out in a fixed 800x600 box: the headless
// window reports no size, which would zero every strip length.
func stripsOf(ws *Workspace) []*gui.Shape {
	tab := ws.activeTabPtr()
	layout := gui.GenerateViewLayout(ws.splitView(tab.root, tab, 800, 600), ws.w)
	var out []*gui.Shape
	floatStrips(&layout, &out)
	return out
}

// One float strip per divider, hit-width wide across the divider's length.
func TestDividerStrip_PerDivider(t *testing.T) {
	ws := newLiveWorkspace(t)
	if got := len(stripsOf(ws)); got != 0 {
		t.Fatalf("single pane has %d strips, want 0", got)
	}
	ws.splitPane(false) // vertical divider
	strips := stripsOf(ws)
	if len(strips) != 1 {
		t.Fatalf("got %d strips, want 1", len(strips))
	}
	if s := strips[0]; s.Width != dividerHitPx || s.Height != 600 {
		t.Errorf("vertical strip %vx%v, want width %v and tall", s.Width, s.Height, dividerHitPx)
	}
	ws.splitPane(true) // second divider, horizontal, nested
	if got := len(stripsOf(ws)); got != 2 {
		t.Fatalf("got %d strips, want 2", got)
	}
}

// Dragging moves the ratio by travel/avail and skips no-op moves.
func TestDragDivider(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.splitPane(false)
	node := activeTabOf(t, ws).root
	node.Ratio = 0.5
	if !ws.dragDivider(node, 500, 1000, 100) || node.Ratio < 0.599 || node.Ratio > 0.601 {
		t.Errorf("ratio = %v, want 0.6", node.Ratio)
	}
	if ws.dragDivider(node, 500, 1000, 100) {
		t.Error("same position reported a change")
	}
}

// The press handler takes the lock, consumes, and leaves focus alone.
func TestDividerClick_LeftOnlyKeepsFocus(t *testing.T) {
	ws := newLiveWorkspace(t)
	ws.splitPane(false)
	tab := activeTabOf(t, ws)
	focused := tab.focused
	click := ws.dividerClick(tab.root, true, 500, 1000)
	ctx := func(b gui.MouseButton) (gui.EventCtx, *gui.Event) {
		e := &gui.Event{MouseButton: b}
		return gui.EventCtx{Event: e, Layout: &gui.Layout{Shape: &gui.Shape{}}, Window: ws.w}, e
	}
	c, e := ctx(gui.MouseRight)
	click(c)
	if e.IsHandled {
		t.Error("right press consumed")
	}
	c, e = ctx(gui.MouseLeft)
	click(c)
	if !e.IsHandled {
		t.Error("left press not consumed")
	}
	if tab.focused != focused {
		t.Errorf("focus moved %q -> %q", focused, tab.focused)
	}
}
