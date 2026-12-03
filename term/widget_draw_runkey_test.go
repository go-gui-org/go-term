package term

import (
	"testing"

	"github.com/go-gui-org/go-glyph"
)

// runKeyMemo reuses the previous cell's runKey. Whatever the previous cell was, the
// result must equal a fresh cellRunKey. Each variant differs from the base in one input,
// so a field missing from the memo's compare fails here.
func TestRunKeyMemo_MatchesCellRunKey(t *testing.T) {
	t.Parallel()
	tm, _ := newDrawTerm(1, 10, 10, 20)
	g := tm.grid
	style := tm.style()
	base := defaultCell()
	base.Ch = 'a'
	bold := base
	bold.Attrs = attrBold
	mod := func(c cell, f func(*cell)) cell { f(&c); return c }
	type in struct {
		c     cell
		hover uint16
		url   bool
	}
	list := []in{
		{c: base},
		{c: bold},
		{c: mod(base, func(c *cell) { c.Ch = 'b' })},
		{c: mod(base, func(c *cell) { c.Ch = '─' })},
		{c: mod(bold, func(c *cell) { c.Ch = '─' })},
		{c: mod(base, func(c *cell) { c.FG = rgbColor(200, 0, 0) })},
		{c: mod(base, func(c *cell) { c.BG = rgbColor(0, 200, 0); c.Attrs = attrInverse })},
		{c: mod(base, func(c *cell) { c.Attrs = attrInverse })},
		{c: mod(base, func(c *cell) { c.ULStyle = ulSingle })},
		{c: mod(base, func(c *cell) { c.ULColor = rgbColor(0, 0, 200) })},
		{c: mod(base, func(c *cell) { c.LinkID = 1 })},
		{c: mod(base, func(c *cell) { c.LinkID = 2 })},
		{c: mod(base, func(c *cell) { c.LinkID = 2 }), hover: 2},
		{c: base, url: true},
	}
	// One spare slot for the contrast variant below.
	variants := append(make([]in, 0, len(list)+1), list...)
	// With the contrast clamp on, BG alone changes the key.
	for _, contrast := range []float64{contrastDisabled, 7} {
		g.MinContrast = contrast
		all := append(variants, in{c: mod(base, func(c *cell) {
			c.BG = rgbColor(220, 220, 220)
		})})
		for _, hover := range []uint16{0, 2} {
			for i, a := range all {
				for j, b := range all {
					var m runKeyMemo
					m.key(a.c, style, g, hover, a.url)
					got := m.key(b.c, style, g, hover, b.url)
					if want := cellRunKey(b.c, style, g, hover, b.url); got != want {
						t.Fatalf("contrast %v hover %d: %d then %d: got %+v, want %+v",
							contrast, hover, i, j, got, want)
					}
				}
			}
		}
	}
}

// A bold box-drawing glyph keeps the regular face. It must not take the bold key of the
// ASCII cells around it, nor give them its own.
func TestDrawFgPass_BoldBoxGlyphBetweenBoldASCII(t *testing.T) {
	t.Parallel()
	tm, dc := newDrawTerm(1, 6, 10, 20)
	feedDrawBytes(tm, "\x1b[1mab─cd")
	tm.onDraw(dc)
	want := map[string]glyph.Typeface{
		"ab": glyph.TypefaceBold, "─": tm.style().Typeface, "cd": glyph.TypefaceBold,
	}
	for _, e := range dc.Texts() {
		if tf, ok := want[e.Text]; ok {
			if e.Style.Typeface != tf {
				t.Errorf("%q typeface = %v, want %v", e.Text, e.Style.Typeface, tf)
			}
			delete(want, e.Text)
		}
	}
	if len(want) != 0 {
		t.Errorf("runs not drawn: %v", want)
	}
}
