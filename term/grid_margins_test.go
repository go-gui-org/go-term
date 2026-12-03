package term

import (
	"fmt"
	"strings"
	"testing"
)

// lrmGrid returns a grid with DECLRMM on and the margins set to the 1-based
// columns l..r. The cursor is home, as DECSLRM leaves it.
func lrmGrid(t *testing.T, rows, cols, l, r int) (*grid, *parser) {
	t.Helper()
	g, p := newParserGrid(rows, cols)
	feed(t, g, p, []byte(fmt.Sprintf("\x1b[?69h\x1b[%d;%ds", l, r)))
	return g, p
}

// screenText returns the screen rows joined with "|".
func screenText(g *grid) string {
	rows := make([]string, g.Rows)
	for r := range rows {
		var b strings.Builder
		for _, c := range g.row(r) {
			if c.Width != 0 {
				b.WriteRune(c.Ch)
			}
		}
		rows[r] = b.String()
	}
	return strings.Join(rows, "|")
}

func wantScreen(t *testing.T, g *grid, want ...string) {
	t.Helper()
	if got, w := screenText(g), strings.Join(want, "|"); got != w {
		t.Errorf("screen\n got %q\nwant %q", got, w)
	}
}

func wantCursor(t *testing.T, g *grid, r, c int) {
	t.Helper()
	if g.CursorR != r || g.settledCol() != c {
		t.Errorf("cursor got %d,%d want %d,%d", g.CursorR, g.settledCol(), r, c)
	}
}

// fillRows paints rows of letters without moving through the margins.
func fillRows(g *grid, rows ...string) {
	for r, s := range rows {
		for c, ch := range s {
			g.row(r)[c] = cell{Ch: ch, FG: defaultColor, BG: defaultColor,
				ULColor: defaultColor, Width: 1}
		}
	}
}

func TestLRM_ModeAndDECSLRM(t *testing.T) {
	g, p := newParserGrid(4, 10)
	var reply []byte
	p.onReply = func(b []byte) { reply = append(reply, b...) }

	// Mode off: CSI s stays "save cursor".
	feed(t, g, p, []byte("\x1b[2;3H\x1b[s\x1b[H\x1b[u"))
	wantCursor(t, g, 1, 2)

	feed(t, g, p, []byte("\x1b[?69h\x1b[?69$p"))
	if got := string(reply); got != "\x1b[?69;1$y" {
		t.Errorf("DECRQM reply %q", got)
	}
	feed(t, g, p, []byte("\x1b[3;8s"))
	if g.Left != 2 || g.Right != 7 {
		t.Errorf("margins %d,%d", g.Left, g.Right)
	}
	wantCursor(t, g, 0, 0)
	reply = nil
	feed(t, g, p, []byte("\x1bP$qs\x1b\\"))
	if got := string(reply); !strings.Contains(got, "1$r3;8s") {
		t.Errorf("DECRQSS reply %q", got)
	}
	// Invalid range is ignored.
	feed(t, g, p, []byte("\x1b[8;3s"))
	if g.Left != 2 || g.Right != 7 {
		t.Errorf("invalid DECSLRM changed margins: %d,%d", g.Left, g.Right)
	}
	// No parameters: full width.
	feed(t, g, p, []byte("\x1b[s"))
	if g.Left != 0 || g.Right != 9 {
		t.Errorf("bare DECSLRM: %d,%d", g.Left, g.Right)
	}
}

func TestLRM_ResetsRestoreFullWidth(t *testing.T) {
	for name, seq := range map[string]string{
		"disable": "\x1b[?69l", "DECSTR": "\x1b[!p", "RIS": "\x1bc",
	} {
		g, p := lrmGrid(t, 4, 10, 3, 8)
		feed(t, g, p, []byte(seq))
		if g.Left != 0 || g.Right != 9 || g.LRMode {
			t.Errorf("%s: mode %v margins %d,%d", name, g.LRMode, g.Left, g.Right)
		}
	}
	g, p := lrmGrid(t, 4, 10, 3, 8)
	feed(t, g, p, []byte("\x1b#8"))
	if g.Left != 0 || g.Right != 9 {
		t.Errorf("DECALN: %d,%d", g.Left, g.Right)
	}
	g, _ = lrmGrid(t, 4, 10, 3, 8)
	g.Resize(4, 12)
	if g.Left != 0 || g.Right != 11 {
		t.Errorf("resize: %d,%d", g.Left, g.Right)
	}
}

func TestLRM_AltScreen(t *testing.T) {
	g, p := lrmGrid(t, 4, 10, 3, 8)
	feed(t, g, p, []byte("\x1b[?1049h"))
	if g.Left != 0 || g.Right != 9 {
		t.Errorf("alt: %d,%d", g.Left, g.Right)
	}
	feed(t, g, p, []byte("\x1b[?1049l"))
	if g.Left != 2 || g.Right != 7 {
		t.Errorf("main: %d,%d", g.Left, g.Right)
	}
	// Disabling the mode on the alt screen also releases the parked margins.
	feed(t, g, p, []byte("\x1b[?1049h\x1b[?69l\x1b[?1049l"))
	if g.Left != 0 || g.Right != 9 {
		t.Errorf("after disable in alt: %d,%d", g.Left, g.Right)
	}
}

func TestLRM_Autowrap(t *testing.T) {
	g, p := lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Habc"))
	wantCursor(t, g, 0, 4) // wrap pending on the right margin
	feed(t, g, p, []byte("d"))
	wantScreen(t, g, "  abc   ", "  d     ", "        ")
	wantCursor(t, g, 1, 3)
	if g.RowWrapped[0] {
		t.Error("wrap at an inner margin must not join rows")
	}
	// A cursor right of the margin runs to the page edge, then wraps to Left.
	g, p = lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;7Hxyz"))
	wantScreen(t, g, "      xy", "  z     ", "        ")
}

func TestLRM_PendingWrapOps(t *testing.T) {
	// BS from a pending wrap lands one left of the right margin.
	g, p := lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Habc\b"))
	wantCursor(t, g, 0, 3)
	// EL cancels the wrap and acts on the margin column.
	g, p = lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Habc\x1b[KZ"))
	wantScreen(t, g, "  abZ   ", "        ", "        ")
	// DECSC/DECRC and the alt screen keep the pending column.
	g, p = lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Habc\x1b7\x1b[H\x1b8d"))
	wantScreen(t, g, "  abc   ", "  d     ", "        ")
	g, p = lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Habc\x1b[?47h\x1b[?47ld"))
	wantScreen(t, g, "  abc   ", "  d     ", "        ")
	// Disabling the mode drops an inner pending wrap.
	g, p = lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Habc\x1b[?69lZ"))
	wantScreen(t, g, "  abZ   ", "        ", "        ")
}

func TestLRM_NoAutowrapAndWide(t *testing.T) {
	g, p := lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[?7l\x1b[1;3Habcde"))
	wantScreen(t, g, "  abe   ", "        ", "        ")
	g, p = lrmGrid(t, 3, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[1;3Hab世"))
	wantScreen(t, g, "  ab    ", "  世    ", "        ")
}

func TestLRM_CursorMovement(t *testing.T) {
	g, p := lrmGrid(t, 4, 20, 5, 10)
	step := func(seq string, r, c int) {
		t.Helper()
		feed(t, g, p, []byte(seq))
		wantCursor(t, g, r, c)
	}
	step("\x1b[1;7H\r", 0, 4)         // CR inside: left margin
	step("\x1b[1;15H\r", 0, 4)        // CR right of region: left margin
	step("\x1b[1;3H\r", 0, 0)         // CR left of region: column 0
	step("\x1b[1;7H\x1b[99C", 0, 9)   // CUF stops at right margin
	step("\x1b[1;12H\x1b[99C", 0, 19) // CUF outside runs to the edge
	step("\x1b[1;7H\x1b[99D", 0, 4)   // CUB stops at left margin
	step("\x1b[1;3H\x1b[99D", 0, 0)   // CUB outside runs to column 0
	step("\x1b[1;5H\b", 0, 4)         // BS at left margin stays
	step("\x1b[1;6H\t", 0, 8)         // tab stop inside
	step("\t", 0, 9)                  // next stop is past the margin
	step("\x1b[1;12H\t", 0, 16)       // outside: normal stops
	step("\x1b[1;8H\x1b[E", 1, 4)     // CNL goes to the left margin
	step("\x1b[1;8H\x1bE", 1, 4)      // NEL too
	step("\x1b[2;8H\x1b[3d", 2, 7)    // VPA keeps the column
}

func TestLRM_OriginMode(t *testing.T) {
	g, p := lrmGrid(t, 6, 20, 5, 10)
	var reply []byte
	p.onReply = func(b []byte) { reply = append(reply, b...) }
	feed(t, g, p, []byte("\x1b[2;5r\x1b[?6h"))
	wantCursor(t, g, 1, 4)
	feed(t, g, p, []byte("\x1b[2;3H\x1b[6n\x1b[?6n"))
	wantCursor(t, g, 2, 6)
	if got := string(reply); got != "\x1b[2;3R\x1b[?2;3R" {
		t.Errorf("CPR %q", got)
	}
	feed(t, g, p, []byte("\x1b[99;99H"))
	wantCursor(t, g, 4, 9)
	feed(t, g, p, []byte("\x1b[2G"))
	wantCursor(t, g, 4, 5)
	feed(t, g, p, []byte("\x1b[3d"))
	wantCursor(t, g, 3, 5)
	feed(t, g, p, []byte("\x1b[Z"))
	wantCursor(t, g, 3, 4)
}

var lrmRows = []string{"abcdef", "ghijkl", "mnopqr", "stuvwx"}

func TestLRM_Scroll(t *testing.T) {
	for name, tc := range map[string]struct {
		seq  string
		want []string
	}{
		"SU": {"\x1b[S", []string{"ahijef", "gnopkl", "mtuvqr", "s   wx"}},
		"SD": {"\x1b[T", []string{"a   ef", "gbcdkl", "mhijqr", "snopwx"}},
		"LF": {"\x1b[4;2H\n", []string{"ahijef", "gnopkl", "mtuvqr", "s   wx"}},
		"RI": {"\x1b[1;2H\x1bM", []string{"a   ef", "gbcdkl", "mhijqr", "snopwx"}},
		"IL": {"\x1b[2;2H\x1b[L", []string{"abcdef", "g   kl", "mhijqr", "snopwx"}},
		"DL": {"\x1b[2;2H\x1b[M", []string{"abcdef", "gnopkl", "mtuvqr", "s   wx"}},
		// Outside the left/right margins these do nothing.
		"LF out": {"\x1b[4;6H\n", lrmRows},
		"RI out": {"\x1b[1;1H\x1bM", lrmRows},
		"IL out": {"\x1b[2;6H\x1b[L", lrmRows},
		"DL out": {"\x1b[2;1H\x1b[M", lrmRows},
		"ICH":    {"\x1b[1;2H\x1b[@", []string{"a bcef", "ghijkl", "mnopqr", "stuvwx"}},
		"DCH":    {"\x1b[1;2H\x1b[P", []string{"acd ef", "ghijkl", "mnopqr", "stuvwx"}},
		"DCH all": {"\x1b[1;2H\x1b[99P",
			[]string{"a   ef", "ghijkl", "mnopqr", "stuvwx"}},
		"ICH out": {"\x1b[1;6H\x1b[@", lrmRows},
		"DCH out": {"\x1b[1;1H\x1b[P", lrmRows},
		"IRM":     {"\x1b[1;2H\x1b[4hZ", []string{"aZbcef", "ghijkl", "mnopqr", "stuvwx"}},
	} {
		t.Run(name, func(t *testing.T) {
			g, p := lrmGrid(t, 4, 6, 2, 4)
			g.ScrollbackCap = 10
			fillRows(g, lrmRows...)
			feed(t, g, p, []byte(tc.seq))
			wantScreen(t, g, tc.want...)
			if n := g.Scrollback.Len(); n != 0 {
				t.Errorf("partial-width scroll fed scrollback: %d rows", n)
			}
		})
	}
}

// Wide pairs that straddle a margin lose both halves; pairs next to it stay.
func TestLRM_ScrollSplitsWidePairs(t *testing.T) {
	g, p := newParserGrid(2, 8)
	feed(t, g, p, []byte("世bc界fg\r\nABCDEFGH\x1b[?69h\x1b[2;4s\x1b[S"))
	wantScreen(t, g, " BCD界fg", "A   EFGH")
	g, p = newParserGrid(1, 8)
	feed(t, g, p, []byte("abc世fgh\x1b[?69h\x1b[1;4s\x1b[1;1H\x1b[P"))
	wantScreen(t, g, "bc   fgh")
}

func TestLRM_ScrollDropsOverlappingImages(t *testing.T) {
	g, p := lrmGrid(t, 4, 10, 1, 4)
	g.Graphics = []graphic{
		{Src: "in", OriginR: 1, OriginC: 3, Rows: 1, Cols: 2},
		{Src: "kitty", OriginR: 2, OriginC: 0, Rows: 1, Cols: 1, kgp: true},
		{Src: "out", OriginR: 1, OriginC: 5, Rows: 1, Cols: 2},
	}
	feed(t, g, p, []byte("\x1b[S"))
	if len(g.Graphics) != 1 || g.Graphics[0].Src != "out" || g.Graphics[0].OriginR != 1 {
		t.Errorf("graphics %+v", g.Graphics)
	}
}

func TestLRM_RectOpsUseHorizontalOrigin(t *testing.T) {
	g, p := lrmGrid(t, 2, 8, 3, 5)
	feed(t, g, p, []byte("\x1b[?6h\x1b[88;1;2;1;99$x"))
	wantScreen(t, g, "   XX   ", "        ")
	feed(t, g, p, []byte("\x1b[1;2;1;3;1;2;1;1$v"))
	wantScreen(t, g, "   XX   ", "  XX    ")
	// Without origin mode the margins do not limit rectangles.
	feed(t, g, p, []byte("\x1b[?6l\x1b[89;1;1;1;99$x"))
	wantScreen(t, g, "YYYYYYYY", "  XX    ")
}

func TestLRM_ScrollNoAlloc(t *testing.T) {
	g, _ := lrmGrid(t, 24, 80, 10, 70)
	if n := testing.AllocsPerRun(100, func() {
		g.ScrollUp(1)
		g.ScrollDown(1)
	}); n != 0 {
		t.Errorf("partial-width scroll allocates: %v", n)
	}
}
