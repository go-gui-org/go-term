package term

import "testing"

// FlushGrapheme commits a lone printable ASCII byte without the segmenter. The result
// must match the segmenter path (drainAksharas) for every such byte, from a plain cursor
// and from a pending wrap.
func TestFlushGrapheme_ASCIIMatchesSegmenter(t *testing.T) {
	t.Parallel()
	for b := rune(0x20); b < 0x7f; b++ {
		for _, prefix := range []string{"", "abcd"} {
			setup := func() *grid {
				g := newGrid(3, 4)
				g.CurFG, g.CurBG = rgbColor(1, 2, 3), rgbColor(4, 5, 6)
				g.CurAttrs = attrBold
				for _, r := range prefix {
					g.Put(r)
				}
				g.PutRune(b)
				return g
			}
			fast, ref := setup(), setup()
			fast.FlushGrapheme()
			ref.drainAksharas(true)
			if fast.CursorR != ref.CursorR || fast.CursorC != ref.CursorC {
				t.Fatalf("%q after %q: cursor (%d,%d), want (%d,%d)", b, prefix,
					fast.CursorR, fast.CursorC, ref.CursorR, ref.CursorC)
			}
			for r := range 3 {
				for c := range 4 {
					if got, want := *fast.At(r, c), *ref.At(r, c); got != want {
						t.Fatalf("%q after %q: cell (%d,%d) = %+v, want %+v",
							b, prefix, r, c, got, want)
					}
				}
			}
			if len(fast.gphBuf) != 0 || fast.lastGraphic != ref.lastGraphic {
				t.Fatalf("%q: pending %q, lastGraphic %q", b, fast.gphBuf,
					fast.lastGraphic)
			}
		}
	}
}

func TestFlushGrapheme_ASCIINoAlloc(t *testing.T) {
	g := newGrid(3, 80)
	g.PutRune('a') // warm the pending buffer
	g.FlushGrapheme()
	if n := testing.AllocsPerRun(100, func() {
		g.PutRune('x')
		g.FlushGrapheme()
	}); n != 0 {
		t.Errorf("allocs = %v, want 0", n)
	}
}

// markAllDirty returns early when every row is already dirty. A resize installs a fresh
// Dirty slice, so it must reset the count or a same-height resize marks nothing.
func TestResize_SameRowsMarksAllDirty(t *testing.T) {
	t.Parallel()
	g := newGrid(4, 10)
	g.markAllDirty()
	g.Resize(4, 12)
	for r, d := range g.Dirty {
		if !d {
			t.Errorf("row %d not dirty after resize", r)
		}
	}
	if g.dirtyCount != len(g.Dirty) {
		t.Errorf("dirtyCount = %d, want %d", g.dirtyCount, len(g.Dirty))
	}
}
