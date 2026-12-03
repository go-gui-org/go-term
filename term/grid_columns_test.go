package term

import "testing"

// wantPairs fails on a wide head without a continuation, or the reverse. screenText
// skips continuations, so it cannot see a broken pair.
func wantPairs(t *testing.T, g *grid) {
	t.Helper()
	for r := range g.Rows {
		row := g.row(r)
		for c := range row {
			head := c > 0 && row[c-1].Width == 2
			cont := row[c].Width == 0 && row[c].Ch == 0
			if head != cont {
				t.Errorf("broken wide pair at %d,%d: %+v", r, c, row)
				return
			}
		}
		if row[len(row)-1].Width == 2 {
			t.Errorf("wide head in last column of row %d", r)
		}
	}
}

func TestDECIC_DECDC(t *testing.T) {
	tests := []struct {
		name, seq string
		want      []string
	}{
		{"insert default", "\x1b[1;3H\x1b['}",
			[]string{"ab cdefg", "AB CDEFG", "01 23456"}},
		{"insert zero is one", "\x1b[1;3H\x1b[0'}",
			[]string{"ab cdefg", "AB CDEFG", "01 23456"}},
		{"delete default", "\x1b[1;3H\x1b['~",
			[]string{"abdefgh ", "ABDEFGH ", "0134567 "}},
		{"insert huge", "\x1b[1;3H\x1b[999999999'}",
			[]string{"ab      ", "AB      ", "01      "}},
		{"delete huge", "\x1b[1;3H\x1b[999999999'~",
			[]string{"ab      ", "AB      ", "01      "}},
		{"insert in region", "\x1b[2;3r\x1b[2;3H\x1b[2'}",
			[]string{"abcdefgh", "AB  CDEF", "01  2345"}},
		{"insert in margins", "\x1b[?69h\x1b[2;6s\x1b[1;3H\x1b[2'}",
			[]string{"ab  cdgh", "AB  CDGH", "01  2367"}},
		{"delete in margins", "\x1b[?69h\x1b[2;6s\x1b[1;3H\x1b[2'~",
			[]string{"abef  gh", "ABEF  GH", "0145  67"}},
		{"above region", "\x1b[2;3r\x1b[1;3H\x1b['}\x1b['~",
			[]string{"abcdefgh", "ABCDEFGH", "01234567"}},
		{"left of margin", "\x1b[?69h\x1b[3;6s\x1b[1;1H\x1b['}\x1b['~",
			[]string{"abcdefgh", "ABCDEFGH", "01234567"}},
		{"right of margin", "\x1b[?69h\x1b[3;6s\x1b[1;8H\x1b['}\x1b['~",
			[]string{"abcdefgh", "ABCDEFGH", "01234567"}},
		{"plain finals ignored", "\x1b[1;3H\x1b[}\x1b[~\x1b[ }\x1b[$~",
			[]string{"abcdefgh", "ABCDEFGH", "01234567"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, p := newParserGrid(3, 8)
			fillRows(g, "abcdefgh", "ABCDEFGH", "01234567")
			feed(t, g, p, []byte(tc.seq))
			wantScreen(t, g, tc.want...)
		})
	}
}

func TestDECIC_DECDC_CursorStaysAndNoScrollback(t *testing.T) {
	g, p := newParserGrid(3, 8)
	feed(t, g, p, []byte("\x1b[2;4H\x1b[2'}"))
	wantCursor(t, g, 1, 3)
	feed(t, g, p, []byte("\x1b[2'~"))
	wantCursor(t, g, 1, 3)
	if n := g.Scrollback.Len(); n != 0 {
		t.Errorf("scrollback %d", n)
	}
	// A pending wrap is cancelled and the op acts on the last column.
	g, p = newParserGrid(1, 4)
	feed(t, g, p, []byte("abcd\x1b['~Z"))
	wantScreen(t, g, "abcZ")
	// A no-op leaves the pending wrap alone.
	g, p = newParserGrid(3, 4)
	feed(t, g, p, []byte("\x1b[2;3r\x1b[1;1Habcd\x1b['}Z"))
	wantScreen(t, g, "abcd", "Z   ", "    ")
}

func TestShiftCells_WidePairs(t *testing.T) {
	tests := []struct {
		name, text, seq, want string
	}{
		{"ICH at head", "a世bc", "\x1b[1;2H\x1b[@", "a 世bc  "},
		{"ICH at continuation", "a世bc", "\x1b[1;3H\x1b[@", "a   bc  "},
		{"ICH pushes pair half out", "abcdef世", "\x1b[1;1H\x1b[@", " abcdef "},
		{"DCH exposes head", "a世bc", "\x1b[1;1H\x1b[P", "世bc    "},
		{"DCH at head", "a世bc", "\x1b[1;2H\x1b[P", "a bc    "},
		{"DCH ends in pair", "a世bc", "\x1b[1;1H\x1b[2P", " bc     "},
		{"DECIC at head", "a世bc", "\x1b[1;2H\x1b['}", "a 世bc  "},
		{"DECDC exposes head", "a世bc", "\x1b[1;1H\x1b['~", "世bc    "},
		{"DECIC across right margin", "abc世fg", "\x1b[?69h\x1b[1;4s\x1b[1;1H\x1b['}",
			" abc fg "},
		{"DECDC across right margin", "abc世fg", "\x1b[?69h\x1b[1;4s\x1b[1;1H\x1b['~",
			"bc   fg "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, p := newParserGrid(1, 8)
			feed(t, g, p, []byte(tc.text+tc.seq))
			wantScreen(t, g, tc.want)
			wantPairs(t, g)
		})
	}
}

func TestDECIC_DropsOverlappingImages(t *testing.T) {
	g, p := newParserGrid(4, 10)
	g.Graphics = []graphic{
		{Src: "in", OriginR: 1, OriginC: 3, Rows: 1, Cols: 2},
		{Src: "left", OriginR: 2, OriginC: 0, Rows: 1, Cols: 2},
	}
	feed(t, g, p, []byte("\x1b[1;4H\x1b['}"))
	if len(g.Graphics) != 1 || g.Graphics[0].Src != "left" {
		t.Errorf("graphics %+v", g.Graphics)
	}
}

func TestDECIC_DECDC_NoAlloc(t *testing.T) {
	g, _ := lrmGrid(t, 24, 80, 10, 70)
	g.CursorC = 20
	if n := testing.AllocsPerRun(100, func() {
		g.InsertColumns(1)
		g.DeleteColumns(1)
	}); n != 0 {
		t.Errorf("column shift allocates: %v", n)
	}
}
