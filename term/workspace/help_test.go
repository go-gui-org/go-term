package workspace

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-gui-org/go-term/term"
)

// mkSection builds a section with n synthetic rows whose labels are unique
// across sections, so round-trip checks can detect a dropped or duplicated row.
func mkSection(title string, n int) helpSection {
	rows := make([]term.ShortcutInfo, n)
	for i := range rows {
		rows[i] = term.ShortcutInfo{Label: title + "-" + strconv.Itoa(i), Keys: "K" + strconv.Itoa(i)}
	}
	return helpSection{title: title, rows: rows}
}

// collect flattens a packed layout back to its row labels in visual order
// (column by column, top to bottom).
func collect(packed [][]helpSection) []string {
	var out []string
	for _, col := range packed {
		for _, s := range col {
			for _, r := range s.rows {
				out = append(out, r.Label)
			}
		}
	}
	return out
}

// Every row must survive packing at any column count — losing a shortcut from
// the cheatsheet is the one failure mode a user would never notice as a bug,
// only as a missing feature.
func TestPackSectionsPreservesAllRows(t *testing.T) {
	secs := []helpSection{mkSection("Workspace", 19), mkSection("Terminal", 18)}
	var want []string
	for _, s := range secs {
		for _, r := range s.rows {
			want = append(want, r.Label)
		}
	}

	for cols := 1; cols <= helpMaxCols; cols++ {
		got := collect(packSections(secs, cols))
		if len(got) != len(want) {
			t.Fatalf("cols=%d: got %d rows, want %d", cols, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("cols=%d: row %d = %q, want %q", cols, i, got[i], want[i])
			}
		}
	}
}

// packSections must always return exactly cols columns so the view builder can
// size the panel from the count it asked for.
func TestPackSectionsColumnCount(t *testing.T) {
	secs := []helpSection{mkSection("A", 3), mkSection("B", 2)}
	for cols := 1; cols <= helpMaxCols; cols++ {
		if got := len(packSections(secs, cols)); got != cols {
			t.Errorf("cols=%d: got %d columns", cols, got)
		}
	}
	// Degenerate input must not panic or return zero columns.
	if got := len(packSections(nil, 0)); got != 1 {
		t.Errorf("packSections(nil, 0): got %d columns, want 1", got)
	}
}

// The common case: two near-equal sections at two columns should land one per
// column, with neither split across the boundary.
func TestPackSectionsTwoEqualSectionsDoNotSplit(t *testing.T) {
	secs := []helpSection{mkSection("Workspace", 19), mkSection("Terminal", 18)}
	packed := packSections(secs, 2)
	for i, col := range packed {
		if len(col) != 1 {
			t.Fatalf("column %d holds %d sections, want 1", i, len(col))
		}
	}
	if packed[0][0].title != "Workspace" || packed[1][0].title != "Terminal" {
		t.Fatalf("wrong section order: %q, %q", packed[0][0].title, packed[1][0].title)
	}
	if n := len(packed[0][0].rows); n != 19 {
		t.Errorf("Workspace column holds %d rows, want 19", n)
	}
	if n := len(packed[1][0].rows); n != 18 {
		t.Errorf("Terminal column holds %d rows, want 18", n)
	}
}

// A section is never split, even when it is far taller than the rest: a
// repeated title over a continuation read as two sections.
func TestPackSectionsNeverSplits(t *testing.T) {
	secs := []helpSection{mkSection("Solo", 40), mkSection("Small", 3)}
	packed := packSections(secs, 2)
	seen := map[string]int{}
	for _, col := range packed {
		for _, s := range col {
			seen[s.title]++
			if want := map[string]int{"Solo": 40, "Small": 3}[s.title]; len(s.rows) != want {
				t.Errorf("%s has %d rows, want %d", s.title, len(s.rows), want)
			}
		}
	}
	if seen["Solo"] != 1 || seen["Small"] != 1 {
		t.Errorf("a section appears more than once: %v", seen)
	}
}

// Many sections: the split point minimizes the tallest column, and order holds.
func TestPackSectionsBalancesWholeSections(t *testing.T) {
	// Units 21, 7, 6, 5, 4, 8 = 51. Best contiguous split is 21+7 | 6+5+4+8
	// (28 | 23, tallest 28); 21 | rest would be 21 | 30.
	secs := []helpSection{
		mkSection("A", 20), mkSection("B", 6), mkSection("C", 5),
		mkSection("D", 4), mkSection("E", 3), mkSection("F", 7),
	}
	packed := packSections(secs, 2)
	tallest := 0
	var order []string
	for _, col := range packed {
		h := 0
		for _, s := range col {
			h += sectionUnits(s)
			order = append(order, s.title)
		}
		tallest = max(tallest, h)
	}
	if tallest != 28 {
		t.Errorf("tallest column %d units, want 28", tallest)
	}
	if got := strings.Join(order, ""); got != "ABCDEF" {
		t.Errorf("section order %q, want ABCDEF", got)
	}
}

func TestHelpColumns(t *testing.T) {
	secs := []helpSection{mkSection("Workspace", 19), mkSection("Terminal", 18)}
	const rowH = 14 // ≈ (SizeTextTiny+1) * helpLineFactor at default theme sizes

	tests := []struct {
		name     string
		ww, wh   int
		wantCols int
	}{
		// Two columns is the default even when one column would fit the height.
		{"tall display", 1440, 900, 2},
		// falcon's default window: 600px tall leaves a ~510px budget, so the
		// list widens to two columns rather than overflowing.
		{"default window", 900, 600, 2},
		// Too narrow for a second 330px column: stay at one and let the
		// page body scroll the overflow.
		{"narrow", 600, 700, 1},
		// Short and wide: takes the second column and scrolls what still
		// overflows — there is no third column.
		{"short and wide", 1800, 360, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cols, _ := helpColumns(secs, tc.ww, tc.wh, rowH)
			if cols != tc.wantCols {
				t.Errorf("got %d columns, want %d", cols, tc.wantCols)
			}
			// A single column may exceed the width budget on a very narrow
			// window — there is no narrower option — but two never may.
			if cols > 1 && helpPanelWidth(cols) > float32(tc.ww)-2*browserPad {
				t.Errorf("panel width %.0f exceeds budget for ww=%d",
					helpPanelWidth(cols), tc.ww)
			}
			if cols < 1 || cols > helpMaxCols {
				t.Errorf("column count %d out of range", cols)
			}
		})
	}
}

// helpColumns must report the height of the layout it chose, since the caller
// uses it to decide whether to enable the scroll fallback.
// An empty section list shouldn't panic and must still satisfy the column-count
// contract so the view builder never receives zero columns.
func TestPackSectionsEmptySections(t *testing.T) {
	for cols := 0; cols <= helpMaxCols; cols++ {
		got := packSections(nil, cols)
		wantCols := cols
		if cols < 1 {
			wantCols = 1
		}
		if len(got) != wantCols {
			t.Errorf("packSections(nil, %d): got %d columns, want %d", cols, len(got), wantCols)
		}
	}
	got := packSections([]helpSection{}, 3)
	if len(got) != 3 {
		t.Errorf("packSections([], 3): got %d columns, want 3", len(got))
	}
}

func TestHelpColumnsReportsChosenHeight(t *testing.T) {
	secs := []helpSection{mkSection("Workspace", 19), mkSection("Terminal", 18)}
	const rowH = 14
	cols, h := helpColumns(secs, 900, 600, rowH)
	if want := packedHeight(packSections(secs, cols), rowH); h != want {
		t.Errorf("reported height %.1f, want %.1f for %d columns", h, want, cols)
	}
}

// The mouse gestures are hand-listed (no table drives them), so pin the set:
// a removed or renamed gesture must be a deliberate edit that also touches
// docs/config.md, not drift.
func TestHelpMouseRows(t *testing.T) {
	ws := &Workspace{}
	got := map[string]string{}
	for _, r := range ws.helpMouseRows() {
		got[r.Keys] = r.Label
	}
	for _, k := range []string{"Drag", "Double click", "Triple click", "Alt+drag", "Shift+click", "Cmd/Ctrl+click"} {
		if _, ok := got[k]; !ok {
			t.Errorf("mouse rows missing gesture %q", k)
		}
	}
	// Middle click does nothing while the option is off, so it must not show.
	if _, ok := got["Middle click"]; ok {
		t.Error("Middle click listed while middle-click-paste is off")
	}
	ws.cfg.opts.middleClickPaste = true
	found := false
	for _, r := range ws.helpMouseRows() {
		found = found || r.Keys == "Middle click"
	}
	if !found {
		t.Error("Middle click missing while middle-click-paste is on")
	}
}

// Palette-only lists labeled commands with no chord and nothing else.
func TestHelpPaletteOnlyRows(t *testing.T) {
	ws := &Workspace{}
	ws.commands = nil
	if rows := ws.helpPaletteOnlyRows(); len(rows) != 0 {
		t.Fatalf("empty table gave %d rows", len(rows))
	}
}

// tildePath shortens only paths inside home.
func TestTildePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got, want := tildePath(filepath.Join(home, ".config", "go-term", "config")),
		filepath.Join("~", ".config", "go-term", "config"); got != want {
		t.Errorf("inside home: got %q, want %q", got, want)
	}
	if got := tildePath("/etc/go-term/config"); got != "/etc/go-term/config" {
		t.Errorf("outside home changed: %q", got)
	}
}

func TestFmtFontSize(t *testing.T) {
	if got := fmtFontSize(13); got != "13 pt" {
		t.Errorf("got %q", got)
	}
	if got := fmtFontSize(13.5); got != "13.5 pt" {
		t.Errorf("got %q", got)
	}
}

// A workspace with no tabs (last shell exited, page still up) must still
// build the session rows, and must not list a font or PID it cannot read.
func TestHelpSessionRowsNoPane(t *testing.T) {
	ws := &Workspace{}
	labels := map[string]bool{}
	for _, r := range ws.helpSessionRows() {
		labels[r.Label] = true
	}
	for _, want := range []string{"Theme", "Broadcast input", "Config file"} {
		if !labels[want] {
			t.Errorf("missing row %q", want)
		}
	}
	if labels["Font size"] || labels["Shell PID"] {
		t.Error("pane-bound rows shown with no pane")
	}
}

// A section marked opensColumn tops column two, and the rest are shared so the
// columns come out even: every section appears once, none is split.
func TestPackSectionsPinnedOpensSecondColumn(t *testing.T) {
	term := mkSection("Terminal", 22)
	term.opensColumn = true
	secs := []helpSection{
		mkSection("Workspace", 20), term, mkSection("Mouse", 6),
		mkSection("Lists", 5), mkSection("Palette", 8), mkSection("Session", 6),
	}
	packed := packSections(secs, 2)
	if len(packed) != 2 || len(packed[1]) == 0 || packed[1][0].title != "Terminal" {
		t.Fatalf("Terminal does not open column two: %+v", packed)
	}
	if len(packed[0]) == 0 || packed[0][0].title != "Workspace" {
		t.Fatalf("Workspace does not open column one")
	}
	seen := map[string]int{}
	var h [2]int
	for ci, col := range packed {
		for _, s := range col {
			seen[s.title]++
			h[ci] += sectionUnits(s)
		}
	}
	for _, s := range secs {
		if seen[s.title] != 1 {
			t.Errorf("%s appears %d times", s.title, seen[s.title])
		}
	}
	// Units total 21+23+7+6+9+7 = 73; the best split is 36/37 or 37/36.
	if d := h[0] - h[1]; d < -1 || d > 1 {
		t.Errorf("columns uneven: %d vs %d", h[0], h[1])
	}
}

// One column keeps plain order; the pin only matters when there are two.
func TestPackSectionsPinnedIgnoredAtOneColumn(t *testing.T) {
	b := mkSection("B", 2)
	b.opensColumn = true
	packed := packSections([]helpSection{mkSection("A", 2), b, mkSection("C", 2)}, 1)
	if len(packed) != 1 || len(packed[0]) != 3 || packed[0][1].title != "B" {
		t.Errorf("one-column order changed: %+v", packed)
	}
}
