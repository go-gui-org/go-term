package term

import (
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
)

// glideTerm returns a Term (cellH 20) with scrollback and a window that can
// register animations. No animation loop runs: tests call glideTick.
func glideTerm() (*Term, *gui.Window) {
	tm, _ := newMouseTerm(4, 8)
	tm.canvasID = "term-test"
	tm.grid = glideGrid(50)
	return tm, &gui.Window{}
}

func wheel(tm *Term, w *gui.Window, scrollY float32) {
	tm.onMouseScroll(gui.EventCtx{Event: &gui.Event{ScrollY: scrollY}, Window: w})
}

// finishGlide ticks at 16 ms steps until the animation removes itself.
func finishGlide(t *testing.T, tm *Term, w *gui.Window) {
	t.Helper()
	now := tm.glideAt
	for range 1000 {
		if !w.HasAnimation(tm.glideID()) {
			return
		}
		now = now.Add(16 * time.Millisecond)
		tm.glideTick(w, now)
	}
	t.Fatal("glide animation never removed")
}

func viewState(tm *Term) (off int, sub, glide float32) {
	tm.grid.Mu.Lock()
	defer tm.grid.Mu.Unlock()
	return tm.grid.ViewOffset, tm.grid.ViewSubPx, tm.grid.ViewGlidePx
}

func TestSmoothScroll_NotchGlidesThreeRows(t *testing.T) {
	tm, w := glideTerm()
	wheel(tm, w, 3)
	off, sub, _ := viewState(tm)
	if px := float32(off)*20 + sub; px <= 0 || px >= 60 {
		t.Fatalf("first event moved %v px, want part of 60", px)
	}
	if !w.HasAnimation(tm.glideID()) {
		t.Fatal("no animation registered")
	}
	finishGlide(t, tm, w)
	if off, sub, _ := viewState(tm); off != 3 || sub != 0 {
		t.Errorf("landed at offset=%d sub=%v, want 3 rows", off, sub)
	}
}

func TestSmoothScroll_NotchesAddUp(t *testing.T) {
	tm, w := glideTerm()
	wheel(tm, w, 3)
	wheel(tm, w, 3)
	finishGlide(t, tm, w)
	if off, sub, _ := viewState(tm); off != 6 || sub != 0 {
		t.Errorf("two notches: offset=%d sub=%v, want 6 rows", off, sub)
	}
	wheel(tm, w, 3)
	wheel(tm, w, -3)
	finishGlide(t, tm, w)
	if off, sub, _ := viewState(tm); off != 6 || sub != 0 {
		t.Errorf("up then down: offset=%d sub=%v, want 6 rows", off, sub)
	}
}

func TestSmoothScroll_TrackpadCancels(t *testing.T) {
	for name, ev := range map[string]gui.Event{
		"precise": {ScrollY: 0.5, ScrollPrecise: true},
		"touch":   {ScrollY: 0, ScrollPrecise: true},
	} {
		tm, w := glideTerm()
		wheel(tm, w, 3)
		tm.onMouseScroll(gui.EventCtx{Event: &ev, Window: w})
		tm.cancelMomentum()
		if _, _, glide := viewState(tm); glide != 0 {
			t.Errorf("%s left a glide of %v px", name, glide)
		}
		finishGlide(t, tm, w)
	}
}

func TestSmoothScroll_TypingMidGlideStaysLive(t *testing.T) {
	tm, w := glideTerm()
	wheel(tm, w, 3)
	tm.snapToLive()
	finishGlide(t, tm, w)
	if off, sub, _ := viewState(tm); off != 0 || sub != 0 {
		t.Errorf("view moved after typing: offset=%d sub=%v", off, sub)
	}
}

// A glide can pass through the live view with distance left; typing at that
// moment must still cancel it.
func TestSmoothScroll_SnapToLiveClearsGlideOnLiveView(t *testing.T) {
	tm, _ := glideTerm()
	tm.grid.ViewGlidePx = 40
	tm.snapToLive()
	if _, _, glide := viewState(tm); glide != 0 {
		t.Errorf("glide %v survived snapToLive", glide)
	}
}

func TestSmoothScroll_WheelAtLiveDownDoesNothing(t *testing.T) {
	tm, w := glideTerm()
	ver := tm.drawVersion.Load()
	wheel(tm, w, -3)
	if w.HasAnimation(tm.glideID()) || tm.drawVersion.Load() != ver {
		t.Error("wheel down at live started a glide or a redraw")
	}
}

func TestSmoothScroll_ClosedTermStops(t *testing.T) {
	tm, w := glideTerm()
	wheel(tm, w, 3)
	off, sub, _ := viewState(tm)
	tm.closed.Store(true)
	tm.glideTick(w, tm.glideAt.Add(16*time.Millisecond))
	if w.HasAnimation(tm.glideID()) {
		t.Error("animation left on a closed Term")
	}
	if o, s, _ := viewState(tm); o != off || s != sub {
		t.Error("closed Term still scrolled")
	}
}

func TestSmoothScroll_OffLandsInOneEvent(t *testing.T) {
	tm, w := glideTerm()
	tm.cfg.NoSmoothScroll = true
	wheel(tm, w, 3)
	if off, sub, _ := viewState(tm); off != 3 || sub != 0 {
		t.Errorf("offset=%d sub=%v, want 3 rows at once", off, sub)
	}
	if w.HasAnimation(tm.glideID()) {
		t.Error("animation registered with smooth scroll off")
	}
}

func TestSetSmoothScroll_OffMidGlideAppliesRest(t *testing.T) {
	tm, w := glideTerm()
	wheel(tm, w, 3)
	tm.SetSmoothScroll(false)
	if off, sub, glide := viewState(tm); off != 3 || sub != 0 || glide != 0 {
		t.Errorf("offset=%d sub=%v glide=%v", off, sub, glide)
	}
	finishGlide(t, tm, w)
}

// Grabbing the scrollbar takes over the viewport, so a glide in flight must not
// keep moving the thumb away from the pointer.
func TestSmoothScroll_ScrollbarGrabCancels(t *testing.T) {
	tm, w := glideTerm()
	tm.scrollbar.active = true
	tm.scrollbar.hitX0 = 70
	tm.scrollbar.viewH = 80
	wheel(tm, w, 3)
	off, sub, _ := viewState(tm)

	// The bottom of the track is where the thumb is this close to live.
	if !tm.scrollbarClick(&gui.Event{MouseX: 75, MouseY: 79}, w) {
		t.Fatal("scrollbar did not take the press")
	}
	if _, _, glide := viewState(tm); glide != 0 {
		t.Errorf("glide %v survived the grab at offset=%d sub=%v", glide, off, sub)
	}
}

// Travel past either end is discarded when the notch arrives, so the next notch
// the other way moves at once. No tick runs between the notches here.
func TestSmoothScroll_OutwardNotchAtEndIsDiscarded(t *testing.T) {
	for name, c := range map[string]struct {
		start, want int
		out         float32
	}{
		"oldest": {start: 49, out: 3, want: 47},
		"live":   {start: 1, out: -3, want: 3},
	} {
		tm, w := glideTerm()
		tm.grid.ViewOffset = c.start
		wheel(tm, w, c.out)
		wheel(tm, w, c.out)
		wheel(tm, w, -c.out)
		finishGlide(t, tm, w)
		if off, sub, _ := viewState(tm); off != c.want || sub != 0 {
			t.Errorf("%s: offset=%d sub=%v, want %d", name, off, sub, c.want)
		}
	}
}

// The copy bar covers exactly one row, and a sub-row offset would leave a blank
// band under it, so the wheel moves whole rows in copy mode.
func TestSmoothScroll_CopyModeStaysRowAligned(t *testing.T) {
	tm, w := glideTerm()
	tm.copy.active = true
	wheel(tm, w, 3)
	if off, sub, glide := viewState(tm); off != 3 || sub != 0 || glide != 0 {
		t.Errorf("offset=%d sub=%v glide=%v, want 3 rows at once", off, sub, glide)
	}
	if w.HasAnimation(tm.glideID()) {
		t.Error("animation registered in copy mode")
	}
}
