package term

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
)

// benchOnDrawStatic paints the same live 60x200 screen every iteration. line
// supplies the text of row i.
func benchOnDrawStatic(b *testing.B, line func(i int) string) {
	b.Helper()
	const rows, cols = 60, 200
	const cellW, cellH = 10, 20
	tm, _ := newDrawTerm(rows, cols, cellW, cellH)
	tm.grid.Mu.Lock()
	tm.grid.CursorVisible = false
	tm.grid.Mu.Unlock()
	lines := make([]string, rows)
	for i := range lines {
		lines[i] = line(i)
	}
	feedDrawBytes(tm, strings.Join(lines, "\r\n"))
	meas := testTextMeasurer{cellW: cellW, cellH: cellH}
	b.ReportAllocs()
	for b.Loop() {
		// Fresh context per frame: DrawContext accumulates calls.
		tm.onDraw(gui.NewDrawContext(cols*cellW, rows*cellH, meas))
	}
}

// BenchmarkOnDrawLTR is the common session: no right-to-left text at all.
func BenchmarkOnDrawLTR(b *testing.B) {
	benchOnDrawStatic(b, func(i int) string {
		return fmt.Sprintf("line %03d \x1b[32mgreen-%03d\x1b[0m \x1b[44mblue-bg-%03d\x1b[0m"+
			" plain words and more plain words tail-%03d", i, i, i, i)
	})
}

// BenchmarkOnDrawRTL is the worst case: every row needs reordering.
func BenchmarkOnDrawRTL(b *testing.B) {
	benchOnDrawStatic(b, func(i int) string {
		return fmt.Sprintf("line %03d שלום עולם (abc) مرحبا tail-%03d", i, i)
	})
}

// BenchmarkParserFeed_PlainLines is plain-text output with line breaks, so it
// covers wrapping, scrolling and overwrite as `cat` of a large file does.
func BenchmarkParserFeed_PlainLines(b *testing.B) {
	g := newGrid(50, 200)
	p := newParser(g)
	// The alt screen keeps scrollback warm-up allocations out of B/op.
	p.Feed([]byte("\x1b[?1049h"))
	input := []byte(strings.Repeat(
		"the quick brown fox jumps over the lazy dog 0123456789 the quick brown fox\r\n", 64))
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	for b.Loop() {
		g.Mu.Lock()
		p.Feed(input)
		g.Mu.Unlock()
	}
}
