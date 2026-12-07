package term

import (
	"testing"

	"github.com/go-gui-org/go-gui/gui"
)

// selScrollGrid returns a 4×6 grid whose rows read "r0".."r3".
func selScrollGrid(scrollback int) *grid {
	g := newGrid(4, 6)
	g.ScrollbackCap = scrollback
	numberRows(g)
	return g
}

// numberRows writes "r0".."r3" into the four screen rows. Two characters, so a
// partial-column selection mistake shows in the text.
func numberRows(g *grid) {
	for r := range 4 {
		g.At(r, 0).Ch = 'r'
		g.At(r, 1).Ch = rune('0' + r)
	}
}

// selectRows selects live rows r0..r1 in full.
func selectRows(g *grid, r0, r1 int) {
	base := g.Scrollback.Len()
	g.SelAnchor = contentPos{Row: base + r0}
	g.SelHead = contentPos{Row: base + r1, Col: g.Cols}
	g.SelActive, g.hasSelAnchor = true, true
}

func scrollLines(g *grid, n int) {
	for range n {
		g.CursorR = g.Bottom
		g.Newline()
	}
}

// The selection must stay on its text for every way a row can move, and must go
// away once that text is gone or torn apart.
func TestGrid_SelectionFollowsScrolledText(t *testing.T) {
	tests := []struct {
		name  string
		sb    int
		r0    int
		r1    int
		op    func(g *grid)
		want  string        // "" = selection cleared
		setup func(g *grid) // runs before the rows are selected
	}{
		{name: "ring with room", sb: 10, r0: 2, r1: 2,
			op: func(g *grid) { scrollLines(g, 2) }, want: "r2"},
		{name: "full ring", sb: 2, r0: 2, r1: 2,
			setup: func(g *grid) { scrollLines(g, 2); numberRows(g) },
			op:    func(g *grid) { scrollLines(g, 2) }, want: "r2"},
		{name: "oldest row evicted, rest kept", sb: 1, r0: 0, r1: 1,
			op: func(g *grid) { scrollLines(g, 2) }, want: "r1"},
		{name: "all rows evicted", sb: 1, r0: 0, r1: 0,
			op: func(g *grid) { scrollLines(g, 2) }},
		{name: "no scrollback", sb: 0, r0: 2, r1: 3,
			op: func(g *grid) { scrollLines(g, 1) }, want: "r2\nr3"},
		{name: "no scrollback, partly gone", sb: 0, r0: 0, r1: 1,
			op: func(g *grid) { scrollLines(g, 1) }, want: "r1"},
		{name: "no scrollback, all gone", sb: 0, r0: 0, r1: 0,
			op: func(g *grid) { scrollLines(g, 1) }},
		{name: "scroll down", sb: 10, r0: 1, r1: 1,
			op: func(g *grid) { g.ScrollDown(2) }, want: "r1"},
		{name: "insert lines", sb: 10, r0: 2, r1: 2,
			op: func(g *grid) { g.CursorR = 1; g.InsertLines(1) }, want: "r2"},
		{name: "delete lines", sb: 10, r0: 2, r1: 2,
			op: func(g *grid) { g.CursorR = 1; g.DeleteLines(1) }, want: "r2"},
		{name: "outside region", sb: 10, r0: 0, r1: 0,
			op: func(g *grid) { g.SetScrollRegion(1, 3); g.ScrollUp(1) }, want: "r0"},
		{name: "straddles region", sb: 10, r0: 0, r1: 2,
			op: func(g *grid) { g.SetScrollRegion(1, 3); g.ScrollUp(1) }},
		{name: "below bottom margin", sb: 10, r0: 3, r1: 3,
			op: func(g *grid) { g.SetScrollRegion(0, 2); g.ScrollUp(1) }, want: "r3"},
		{name: "straddles bottom margin", sb: 10, r0: 2, r1: 3,
			op: func(g *grid) { g.SetScrollRegion(0, 2); g.ScrollUp(1) }},
		{name: "column margins", sb: 10, r0: 2, r1: 2,
			op: func(g *grid) { g.scrollColumns(0, 3, 1, false) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := selScrollGrid(tc.sb)
			if tc.setup != nil {
				tc.setup(g)
			}
			selectRows(g, tc.r0, tc.r1)
			tc.op(g)
			if got := g.SelectedText(); got != tc.want {
				t.Errorf("selected %q, want %q (active=%v)", got, tc.want, g.SelActive)
			}
		})
	}
}

// Copy-mode and drag anchors live in the widget; they must move with eviction too.
func TestTerm_RebaseSelectionAnchorsAfterEviction(t *testing.T) {
	tm, _ := newTestTermCapture()
	g := tm.grid
	g.ScrollbackCap = 2
	scrollLines(g, 2)
	tm.rebaseContentPos()
	tm.copy.active = true
	tm.copy.cursor = contentPos{Row: 4}
	tm.copy.anchor = contentPos{Row: 3}
	tm.mouse.selStartRow = 4
	tm.mouse.selStartAnchor = contentPos{Row: 4}
	tm.mouse.selUnitStart = contentPos{Row: 4}
	tm.mouse.selUnitEnd = contentPos{Row: 4}

	scrollLines(g, 2)
	tm.rebaseContentPos()

	for name, got := range map[string]int{
		"cursor":    tm.copy.cursor.Row,
		"anchor":    tm.copy.anchor.Row + 1,
		"startRow":  tm.mouse.selStartRow,
		"startPos":  tm.mouse.selStartAnchor.Row,
		"unitStart": tm.mouse.selUnitStart.Row,
		"unitEnd":   tm.mouse.selUnitEnd.Row,
	} {
		if got != 2 {
			t.Errorf("%s: row %d, want 2", name, got)
		}
	}
}

// A linear selection that ends at column 0 holds no cell of that row, so that row
// must not count when a scroll decides whether the selection is torn apart.
func TestGrid_SelectionEndAtColumnZero(t *testing.T) {
	tests := []struct {
		name   string
		sb     int
		r0, r1 int // rows 0..r1-1 are selected from r0; the end is (r1, 0)
		op     func(g *grid)
		want   string
	}{
		{name: "ends on row below region", sb: 10, r0: 1, r1: 3,
			op:   func(g *grid) { g.SetScrollRegion(0, 2); g.CursorR = 1; g.DeleteLines(1) },
			want: "r2\n"},
		{name: "ends on first row of region", sb: 10, r0: 0, r1: 1,
			op:   func(g *grid) { g.SetScrollRegion(1, 3); g.ScrollUp(1) },
			want: "r0\n"},
		{name: "ends on row below bottom margin", sb: 10, r0: 1, r1: 3,
			op:   func(g *grid) { g.SetScrollRegion(0, 2); g.ScrollUp(1) },
			want: "r1\nr2\n"},
		{name: "only the end row survives eviction", sb: 1, r0: 0, r1: 1,
			op: func(g *grid) { scrollLines(g, 2) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := selScrollGrid(tc.sb)
			selectRows(g, tc.r0, tc.r1)
			g.SelHead.Col = 0
			tc.op(g)
			if got := g.SelectedText(); got != tc.want {
				t.Errorf("selected %q, want %q", got, tc.want)
			}
			if tc.want == "" && g.SelActive {
				t.Error("empty selection left active")
			}
		})
	}
}

// Output can evict rows between a copy-mode key and the lock that derives the grid
// selection. The selection must still be written in current content rows.
func TestTerm_CopySelectionSyncAfterEviction(t *testing.T) {
	for name, sync := range map[string]func(tm *Term){
		"syncSelection":      (*Term).syncSelection,
		"revealCursorLocked": (*Term).revealCursorLocked,
	} {
		t.Run(name, func(t *testing.T) {
			tm, _ := newTestTermCapture()
			g := tm.grid
			g.ScrollbackCap = 2
			scrollLines(g, 2)
			tm.copy = copyState{
				active: true, sel: copySelChar,
				anchor: contentPos{Row: 3}, cursor: contentPos{Row: 4},
			}
			scrollLines(g, 2) // evicts two rows; nothing has rebased yet
			sync(tm)
			if g.SelAnchor.Row != 1 || g.SelHead.Row != 2 {
				t.Errorf("selection rows %d..%d, want 1..2",
					g.SelAnchor.Row, g.SelHead.Row)
			}
		})
	}
}

// A block keeps its columns when a scroll cuts rows off it. A linear selection
// moves to the edge of the row instead.
func TestGrid_SelectionBlockKeepsColumns(t *testing.T) {
	for name, op := range map[string]func(g *grid){
		"region scroll": func(g *grid) { g.ScrollUp(1) },
		"eviction":      func(g *grid) { g.trimSelection(1) },
	} {
		t.Run(name, func(t *testing.T) {
			g := selScrollGrid(0)
			g.SelMode = selBlock
			g.SelAnchor = contentPos{Row: 0, Col: 1}
			g.SelHead = contentPos{Row: 2, Col: 2}
			g.SelActive = true
			op(g)
			want := contentPos{Row: 0, Col: 1}
			if g.SelAnchor != want || g.SelHead != (contentPos{Row: 1, Col: 2}) {
				t.Errorf("got %v..%v", g.SelAnchor, g.SelHead)
			}
		})
	}
}

// A drag that runs upward has its head before its anchor. Cutting rows off the
// bottom must clamp the right end.
func TestGrid_SelectionReversedCutAtBottom(t *testing.T) {
	g := selScrollGrid(10)
	g.SelAnchor = contentPos{Row: 3, Col: 2}
	g.SelHead = contentPos{Row: 2}
	g.SelActive = true
	g.ScrollDown(1)
	if got := g.SelectedText(); got != "r2" {
		t.Errorf("selected %q, want %q", got, "r2")
	}
}

func TestGrid_SelectionAltScreenScroll(t *testing.T) {
	g := selScrollGrid(10)
	scrollLines(g, 3) // main-screen history above the alt screen
	g.EnterAlt()
	g.At(2, 0).Ch = 'x'
	selectRows(g, 2, 2)
	scrollLines(g, 1)
	if got := g.SelectedText(); got != "x" {
		t.Errorf("selected %q, want %q", got, "x")
	}
}

// A click with no selection yet is the Shift+click anchor; it must move too.
func TestGrid_SelectionClickAnchorFollows(t *testing.T) {
	g := selScrollGrid(0)
	g.SelAnchor = contentPos{Row: 2}
	g.SelHead = g.SelAnchor
	g.hasSelAnchor = true
	scrollLines(g, 1)
	if !g.hasSelAnchor || g.SelAnchor.Row != 1 || g.SelActive {
		t.Errorf("anchor row %d, has=%v active=%v",
			g.SelAnchor.Row, g.hasSelAnchor, g.SelActive)
	}
}

// Full ring and a bottom margin together: rows below the margin stay on screen.
func TestGrid_SelectionBelowMarginFullRing(t *testing.T) {
	g := selScrollGrid(1)
	scrollLines(g, 1)
	g.At(3, 0).Ch = 'z'
	g.SetScrollRegion(0, 2)
	selectRows(g, 3, 3)
	g.ScrollUp(2)
	if got := g.SelectedText(); got != "z" {
		t.Errorf("selected %q, want %q", got, "z")
	}
}

func TestGrid_SelectionColumnScrollKeepsOtherRows(t *testing.T) {
	g := selScrollGrid(10)
	selectRows(g, 3, 3)
	g.scrollColumns(0, 2, 1, false)
	if got := g.SelectedText(); got != "r3" {
		t.Errorf("selected %q, want %q", got, "r3")
	}
}

func TestSetScrollbackRows_ShrinkMovesSelection(t *testing.T) {
	tm, _ := newTestTermCapture()
	g := tm.grid
	g.ScrollbackCap = 4
	scrollLines(g, 4)
	g.At(0, 0).Ch = 'q'
	selectRows(g, 0, 0)
	tm.resizeScrollback(1)
	if got := g.SelectedText(); got != "q" || g.selShift != -3 {
		t.Errorf("selected %q shift %d, want %q shift -3", got, g.selShift, "q")
	}
}

// A drag held while output evicts rows must still extend from the pressed text.
func TestMouseDrag_AnchorFollowsEviction(t *testing.T) {
	tm, _ := newMouseTerm(4, 8) // cells are 10×20
	g := tm.grid
	g.ScrollbackCap = 2
	scrollLines(g, 2)
	for c, ch := range "target" {
		g.At(2, c).Ch = ch
	}
	clickAt(tm, 0, 50, 0) // left edge of screen row 2
	scrollLines(g, 2)     // "target" is now on screen row 0
	tm.onMouseMove(gui.EventCtx{
		Event: &gui.Event{MouseX: 60, MouseY: 10}, Window: &gui.Window{},
	})
	if got := g.SelectedText(); got != "target" {
		t.Errorf("selected %q, want %q", got, "target")
	}
}

// Copy mode's cursor and anchor must stay on their text across an eviction, and a
// motion afterwards must extend from there.
func TestCopyMode_SelectionFollowsEviction(t *testing.T) {
	tm, _ := newTestTermCapture()
	g := tm.grid
	g.ScrollbackCap = 2
	scrollLines(g, 2)
	g.At(2, 0).Ch = 'a'
	g.At(3, 0).Ch = 'b'
	g.CursorR, g.CursorC = 2, 0
	w := &gui.Window{}
	tm.enterCopyMode(w)
	tm.startCopySelection(copySelLine, w)
	g.CursorR = g.Rows - 1
	scrollLines(g, 2)
	tm.runActionDirect(ActionCopyModeDown, w)
	if got := g.SelectedText(); got != "a\nb" {
		t.Errorf("selected %q, want %q", got, "a\nb")
	}
}

// A scroll between column margins leaves text outside those columns where it is, so
// a selection there must stay.
func TestGrid_SelectionOutsideScrolledColumnsKept(t *testing.T) {
	g := selScrollGrid(10)
	selectRows(g, 2, 2)
	g.SelHead.Col = 2 // columns [0,2) of row 2
	g.Left, g.Right = 3, 5
	g.scrollColumns(0, 3, 1, false)
	if got := g.SelectedText(); got != "r2" {
		t.Errorf("selected %q, want %q", got, "r2")
	}
}

// Once all of a copy-mode selection is evicted, the next key must not rebuild it
// over whatever text is now at row 0.
func TestCopyMode_EvictedSelectionStaysDropped(t *testing.T) {
	tm, _ := newTestTermCapture()
	g := tm.grid
	g.ScrollbackCap = 2
	scrollLines(g, 2)
	tm.rebaseContentPos()
	tm.copy = copyState{
		active: true, sel: copySelLine,
		anchor: contentPos{Row: 0}, cursor: contentPos{Row: 1},
	}
	tm.syncSelection()
	scrollLines(g, 2)
	tm.syncSelection()
	if tm.copy.sel != copySelNone || g.SelActive {
		t.Errorf("sel=%v active=%v, want none", tm.copy.sel, g.SelActive)
	}
}

// A content row read under a lock is already current. A shift that was pending
// before the read must not be applied to it a second time.
func TestTerm_FreshPositionsNotShiftedTwice(t *testing.T) {
	for name, read := range map[string]func(tm *Term){
		"contentRows":   func(tm *Term) { tm.contentRows() },
		"markRefRow":    func(tm *Term) { tm.markRefRow() },
		"findMatch":     func(tm *Term) { tm.findMatch(true) },
		"findMatchFrom": func(tm *Term) { tm.findMatchFrom(contentPos{}, true) },
	} {
		t.Run(name, func(t *testing.T) {
			tm, _ := newTestTermCapture()
			tm.search.query = "x"
			g := tm.grid
			g.ScrollbackCap = 2
			scrollLines(g, 4) // two evictions, not yet applied
			read(tm)
			if tm.selShiftSeen != g.selShift {
				t.Errorf("shift seen %d, want %d", tm.selShiftSeen, g.selShift)
			}
		})
	}
}
