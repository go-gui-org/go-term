package term

import (
	"slices"
	"testing"
	"unsafe"

	"github.com/go-gui-org/go-gui/gui"
)

// bidiFrame runs the BiDi pre-pass over the live screen of tm, as onDraw does.
func bidiFrame(tm *Term, rows, cols int) drawState {
	g := tm.grid
	ds := drawState{
		g: g, rows: rows, cols: cols, renderRows: rows,
		live: true, slots: g.slots, rowMap: g.rowMap,
	}
	tm.prepareBiDi(&ds)
	return ds
}

// An RTL row that did not change since the last frame must not rerun the bidi
// algorithm or allocate.
func TestPrepareBiDi_StaticRTLNoAlloc(t *testing.T) {
	const rows, cols = 4, 20
	tm, _ := newDrawTerm(rows, cols, 10, 20)
	feedDrawBytes(tm, "ab (שלום) 世\r\nمرحبا xy\r\nplain")
	bidiFrame(tm, rows, cols)
	if n := testing.AllocsPerRun(100, func() { bidiFrame(tm, rows, cols) }); n != 0 {
		t.Errorf("second frame of static RTL rows: %v allocs, want 0", n)
	}
}

// A cache hit rebuilds the visual row from the current cells. It must match a
// fresh reorder exactly: wide continuations, mirrored brackets, and colors
// that changed while the text stayed the same.
func TestPrepareBiDi_CacheHitMatchesFreshReorder(t *testing.T) {
	const rows, cols = 1, 20
	tm, _ := newDrawTerm(rows, cols, 10, 20)
	check := func(input string) {
		t.Helper()
		feedDrawBytes(tm, input)
		ds := bidiFrame(tm, rows, cols)
		src := make([]cell, cols)
		for c := range cols {
			src[c] = ds.resolveCell(0, c)
		}
		vis, v2l := visualReorder(src, cols)
		if !slices.Equal(ds.bidiVisRows[0], vis) {
			t.Errorf("visual row\n got %v\nwant %v", ds.bidiVisRows[0], vis)
		}
		if !slices.Equal(ds.bidiV2LRows[0], v2l) {
			t.Errorf("v2l\n got %v\nwant %v", ds.bidiV2LRows[0], v2l)
		}
	}
	const text = "\rש(世ל) ab [ום]"
	check(text)                 // miss
	check(text)                 // hit
	check("\x1b[31;44m" + text) // hit with new colors
}

// Text runs share arena chunks, so many flushes cost few allocations, and a
// string handed out earlier never changes.
func TestFlushRun_ArenaAllocs(t *testing.T) {
	tm, dc := newDrawTerm(1, 80, 10, 20)
	const runs = 200
	flush := func(dc *gui.DrawContext, s string) {
		tm.draw.runBuf = append(tm.draw.runBuf[:0], s...)
		fr := flushState{open: true}
		tm.flushRun(dc, 0, gui.TextStyle{}, 0, &fr)
	}
	n := testing.AllocsPerRun(20, func() {
		d := gui.NewDrawContext(800, 20, nil)
		for range runs {
			flush(d, "0123456789")
		}
	})
	// The context and the growth of its text slice cost about 12; the old
	// code added one allocation per run on top.
	if n > 20 {
		t.Errorf("%d flushes: %v allocs, want <= 20", runs, n)
	}

	flush(dc, "first")
	for range 2 * textArenaChunk / 5 {
		flush(dc, "other")
	}
	long := string(make([]byte, textArenaChunk+1))
	flush(dc, long)
	texts := dc.Texts()
	if texts[0].Text != "first" {
		t.Errorf("first run changed to %q", texts[0].Text)
	}
	if got := texts[len(texts)-1].Text; got != long ||
		unsafe.StringData(got) == unsafe.StringData(long) {
		t.Error("oversized run must be an intact private copy")
	}
}
