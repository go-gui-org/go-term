package workspace

import "github.com/go-gui-org/go-gui/gui"

// Mouse drag resize of split dividers.
//
// The divider itself is a 1px container. splitView adds one child to it: a
// transparent floating strip dividerHitPx wide, centered on the divider. A
// float sits on a higher layer than the panes, so go-gui hit-tests it before
// the terminal underneath.

// dividerStrip builds the invisible grab strip for node's divider. vertical
// is true for a left/right split (the divider is a vertical line). cross is
// the divider's length in pixels, firstPx the first child's rendered size
// along the split axis and avail the axis length without the divider.
func (ws *Workspace) dividerStrip(
	node *splitNode, vertical bool, cross, firstPx, avail float32,
) gui.View {
	cfg := tight(gui.FixedFixed)
	cfg.Float = true
	cfg.OnHover = func(ctx gui.EventCtx) {
		if ws.takeoverVisible() {
			return
		}
		setDividerCursor(ctx.Window, vertical)
		ctx.Consume()
	}
	// Swallow plain moves so the pane under the strip sees no ?1003 motion
	// report or link hover for a pointer that is on the divider.
	cfg.OnMouseMove = func(ctx gui.EventCtx) { ctx.Consume() }
	cfg.OnClick = ws.dividerClick(node, vertical, firstPx, avail)
	if vertical {
		cfg.Width, cfg.Height = dividerHitPx, cross
		cfg.FloatAnchor, cfg.FloatTieOff = gui.FloatTopCenter, gui.FloatTopCenter
	} else {
		cfg.Width, cfg.Height = cross, dividerHitPx
		cfg.FloatAnchor, cfg.FloatTieOff = gui.FloatMiddleLeft, gui.FloatMiddleLeft
	}
	return gui.Column(cfg)
}

func setDividerCursor(w *gui.Window, vertical bool) {
	if vertical {
		w.SetMouseCursorEW()
	} else {
		w.SetMouseCursorNS()
	}
}

// dividerPos picks the pointer coordinate along the split axis.
func dividerPos(e *gui.Event, vertical bool) float32 {
	if vertical {
		return e.MouseX
	}
	return e.MouseY
}

// dividerClick returns the press handler. A left press takes the mouse lock;
// each move then sets node.Ratio from the pointer travel. Focus is left
// alone: the focused pane stays focused.
func (ws *Workspace) dividerClick(
	node *splitNode, vertical bool, firstPx, avail float32,
) func(gui.EventCtx) {
	return func(ctx gui.EventCtx) {
		e := ctx.Event
		if e == nil || e.MouseButton != gui.MouseLeft || ws.takeoverVisible() {
			return
		}
		// A press event carries shape-relative coordinates, a locked move
		// carries window-absolute ones. Convert the press so both share a
		// frame.
		start := dividerPos(e, vertical)
		if s := ctx.Layout.Shape; s != nil {
			if vertical {
				start += s.X
			} else {
				start += s.Y
			}
		}
		setDividerCursor(ctx.Window, vertical)
		ctx.Window.MouseLock(gui.MouseLockCfg{
			MouseMove: func(m gui.EventCtx) {
				// Hover is skipped while locked, so keep the cursor here.
				setDividerCursor(m.Window, vertical)
				ws.dragDivider(node, firstPx, avail, dividerPos(m.Event, vertical)-start)
			},
			MouseUp: func(m gui.EventCtx) { m.Window.MouseUnlock() },
			// Nothing to undo: the ratio is applied as the drag goes.
		})
		ctx.Consume()
	}
}

// dragDivider applies a pointer travel of delta pixels, measured from the
// press, to node. It reports whether the ratio changed. Each change reflows
// the panes (SIGWINCH), so a no-op move skips the refresh.
func (ws *Workspace) dragDivider(
	node *splitNode, firstPx, avail, delta float32,
) bool {
	next := dragRatio(node.Ratio, firstPx, avail, delta)
	if next == node.Ratio {
		return false
	}
	node.Ratio = next
	ws.refresh()
	return true
}
