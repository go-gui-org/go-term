package term

import (
	"math"
	"testing"
)

// glideGrid returns a grid with n rows of scrollback to glide through.
func glideGrid(n int) *grid {
	g := newGrid(4, 8)
	g.ScrollbackCap = 1000
	g.Scrollback.SetGeom(1000, 8)
	row := make([]cell, 8)
	for i := range row {
		row[i] = defaultCell()
	}
	for range n {
		g.Scrollback.Push(row, false)
	}
	return g
}

// runGlide steps until the glide ends and returns the number of steps.
func runGlide(t *testing.T, g *grid, dt, cellH float32) int {
	t.Helper()
	for i := 1; i <= 10000; i++ {
		if !g.stepGlide(dt, cellH) {
			return i
		}
	}
	t.Fatalf("glide never ended, %v px left", g.ViewGlidePx)
	return 0
}

// viewPx is the scroll position in pixels back from the live bottom.
func viewPx(g *grid, cellH float32) float64 {
	return float64(g.ViewOffset)*float64(cellH) + float64(g.ViewSubPx)
}

func TestGlide_TravelsExactRows(t *testing.T) {
	for _, cellH := range []float32{20, 17.3, 15.6666, 0.1 * 191} {
		g := glideGrid(50)
		g.ViewGlidePx = 3 * cellH
		if !g.stepGlide(0.016, cellH) {
			t.Fatalf("cellH %v: one step finished the whole notch", cellH)
		}
		if px := viewPx(g, cellH); px <= 0 || px >= float64(3*cellH) {
			t.Fatalf("cellH %v: first step moved %v px", cellH, px)
		}
		runGlide(t, g, 0.016, cellH)
		if g.ViewOffset != 3 || g.ViewSubPx != 0 {
			t.Errorf("cellH %v: offset=%d sub=%v, want exactly 3 rows",
				cellH, g.ViewOffset, g.ViewSubPx)
		}
		// And back again must land exactly on the live view.
		g.ViewGlidePx = -3 * cellH
		runGlide(t, g, 0.016, cellH)
		if !g.viewLive() {
			t.Errorf("cellH %v: not live: offset=%d sub=%v",
				cellH, g.ViewOffset, g.ViewSubPx)
		}
	}
}

// The curve depends on time, not on the tick rate.
func TestGlide_SameCurveAtAnyRate(t *testing.T) {
	rates := []struct {
		dt    float32
		steps int
	}{{0.004, 16}, {0.008, 8}, {0.016, 4}}
	got := make([]float64, 0, len(rates))
	for _, c := range rates {
		g := glideGrid(50)
		g.ViewGlidePx = 60
		for range c.steps {
			g.stepGlide(c.dt, 20)
		}
		got = append(got, viewPx(g, 20))
	}
	for _, v := range got[1:] {
		if math.Abs(v-got[0]) > 0.01 {
			t.Errorf("positions after 64 ms differ: %v", got)
		}
	}
}

func TestGlide_SettlesInTime(t *testing.T) {
	g := glideGrid(50)
	g.ViewGlidePx = 60
	ms := runGlide(t, g, 0.001, 20)
	if ms < 150 || ms > 300 {
		t.Errorf("one notch took %d ms", ms)
	}
}

func TestGlide_LongStallIsCapped(t *testing.T) {
	g := glideGrid(50)
	g.ViewGlidePx = 200
	if !g.stepGlide(10, 20) {
		t.Fatal("a stalled tick must not finish the glide")
	}
}

func TestGlide_BadInput(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, glide := range []float32{nan, inf, -inf} {
		g := glideGrid(10)
		g.ViewGlidePx = glide
		if g.stepGlide(0.016, 20) || g.ViewGlidePx != 0 || !g.viewLive() {
			t.Errorf("glide %v not dropped", glide)
		}
	}
	for _, cellH := range []float32{0, -1, nan, inf} {
		g := glideGrid(10)
		g.ViewGlidePx = 60
		if g.stepGlide(0.016, cellH) || g.ViewGlidePx != 0 {
			t.Errorf("cellH %v not rejected", cellH)
		}
	}
	// A bad dt moves nothing but keeps the glide.
	g := glideGrid(10)
	g.ViewGlidePx = 60
	if !g.stepGlide(nan, 20) || g.ViewGlidePx != 60 || !g.viewLive() {
		t.Errorf("NaN dt: glide=%v offset=%d", g.ViewGlidePx, g.ViewOffset)
	}
}

func TestGlide_StopsAtBothEnds(t *testing.T) {
	g := glideGrid(2)
	g.ViewGlidePx = 600
	runGlide(t, g, 0.016, 20)
	if g.ViewOffset != 2 || g.ViewSubPx != 0 || g.ViewGlidePx != 0 {
		t.Errorf("top: offset=%d sub=%v glide=%v",
			g.ViewOffset, g.ViewSubPx, g.ViewGlidePx)
	}
	// Pushing further out ends at once.
	g.ViewGlidePx = 60
	if g.stepGlide(0.016, 20) || g.ViewGlidePx != 0 {
		t.Error("outward glide at the oldest row must be dropped")
	}
	g.ViewGlidePx = -600
	runGlide(t, g, 0.016, 20)
	if !g.viewLive() || g.ViewGlidePx != 0 {
		t.Errorf("bottom: offset=%d sub=%v", g.ViewOffset, g.ViewSubPx)
	}
	g.ViewGlidePx = -60
	if g.stepGlide(0.016, 20) || g.ViewGlidePx != 0 {
		t.Error("outward glide at live must be dropped")
	}
}

// Output that arrives mid-glide moves ViewOffset (the scrollback pin); the
// distance still to travel is unaffected.
func TestGlide_OutputMidGlideKeepsDistance(t *testing.T) {
	g := glideGrid(50)
	g.ViewGlidePx = 60
	g.stepGlide(0.016, 20)
	left := g.ViewGlidePx
	before := viewPx(g, 20)
	for range 5 {
		g.scrollUpRegion(1)
	}
	if g.ViewGlidePx != left {
		t.Fatalf("output changed the glide: %v -> %v", left, g.ViewGlidePx)
	}
	runGlide(t, g, 0.016, 20)
	want := before + 5*20 + float64(left)
	if got := viewPx(g, 20); math.Abs(got-want) > 0.01 {
		t.Errorf("position %v px, want %v", got, want)
	}
}

func TestGlide_AbsoluteMovesCancel(t *testing.T) {
	moves := map[string]func(g *grid){
		"ScrollView":        func(g *grid) { g.ScrollView(1) },
		"scrollTopTo":       func(g *grid) { g.scrollTopTo(3) },
		"ResetView":         func(g *grid) { g.ResetView() },
		"ScrollViewTop":     func(g *grid) { g.ScrollViewTop() },
		"SetViewFractional": func(g *grid) { g.SetViewFractional(1.5, 20) },
		"Resize":            func(g *grid) { g.Resize(5, 9) },
		"EnterAlt":          func(g *grid) { g.EnterAlt() },
	}
	for name, move := range moves {
		g := glideGrid(10)
		g.ViewGlidePx = 60
		move(g)
		if g.ViewGlidePx != 0 {
			t.Errorf("%s left a glide of %v px", name, g.ViewGlidePx)
		}
	}
}
