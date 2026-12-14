package term

import (
	"os"
	"testing"
)

// BenchmarkTimgReplay feeds a raw byte capture of `timg video.mp4` to a parser. timg
// animates by sending, per frame, a cursor-up over the last frame and a new image:
// with -pk a Kitty a=T,f=100,q=2 PNG whose image id flips between two values, with -ps
// (what timg picks in go-term) a sixel image. The capture is tens of megabytes, so it
// is not checked in: point GOTERM_TIMG_CAPTURE at one to run this.
//
// One way to make a capture: run timg under a pty that reports pixel sizes (timg
// will not animate without them) and copy its output to a file, or run timg in
// falcon with GOTERM_CAPTURE set. Send timg's stderr elsewhere: libsixel prints a few
// lines per frame there, and in a real terminal those lines scroll the video.
func BenchmarkTimgReplay(b *testing.B) {
	path := os.Getenv("GOTERM_TIMG_CAPTURE")
	if path == "" {
		b.Skip("GOTERM_TIMG_CAPTURE not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	dir := b.TempDir()
	var placements int
	for b.Loop() {
		g := newGrid(50, 160)
		g.CellPxW, g.CellPxH = 8, 16
		p := newParser(g)
		p.SetGraphicsDir(dir)
		p.Feed(data)
		placements = len(g.Graphics)
	}
	// The placement count is what tells stacking apart from replacement: one image
	// per Kitty id (two) or one sixel image should be left, not one per frame.
	b.ReportMetric(float64(placements), "placements")
}
