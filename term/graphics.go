package term

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"io"
	"math"
	mathbits "math/bits"
	"os"
	"path/filepath"
	"sync"
)

// graphic is a decoded image (e.g. Sixel) anchored at a content-row
// origin. The origin row is in *content* coordinates (same space as
// Marks and selection: 0..Scrollback.Len()-1 indexes scrollback,
// rows above that index the live grid). Origin is adjusted by the
// same scroll-eviction / shift logic as Marks so the image follows
// its surrounding text through history.
//
// Cells covered by the image are blanked at AddGraphic time so the
// text passes don't overstrike the image; the rendering pass paints
// the image on top of background fill.
type graphic struct {
	Src string // file path passed to dc.Image (PNG on disk)
	// ID is the Kitty Graphics Protocol image id this placement came from,
	// 0 for Sixel / iTerm2 images and for KGP transmissions that carried no
	// i= key. It exists so a later `a=d,d=i` delete can find the placements
	// belonging to one image.
	ID uint32
	// kgp marks a Kitty Graphics Protocol placement. KGP images are a layer
	// of their own: they survive text drawn over their cells and go away only
	// on an explicit delete (a=d). Sixel and iTerm2 images have no delete
	// sequence at all, so for those the client painting over the cells is the
	// only removal signal there is — see grid.occludeGraphics.
	kgp      bool
	OriginR  int // content-row index
	OriginC  int // column at origin row
	Cols     int // width in cells (covered rectangle)
	Rows     int // height in cells
	WidthPx  int
	HeightPx int
}

const (
	// Hard caps on a single decoded Sixel frame. The widest in-the-wild
	// Sixel images are screenshots ≈1920×1080, so 4k×4k is plenty and
	// caps a single decode at ~64 MB of intermediate NRGBA buffer.
	maxSixelWidth  = 4096
	maxSixelHeight = 4096
	// sixelColorRegisters is the number of color registers decodeSixel offers,
	// fixed by its `pal [256]color.NRGBA`. Reported by XTSMGRAPHICS (Pi=1) so
	// img2sixel quantizes to a palette this decoder can actually hold — change
	// the array and this constant together.
	sixelColorRegisters = 256
	// Cap on Graphics retained by a grid. Oldest are evicted first.
	maxGraphics = 256

	// occludeBoundUnknown is grid.occludeMaxR's "recompute me" value: high
	// enough that the bound check always falls through to a full scan, which
	// then replaces it with the exact maximum.
	occludeBoundUnknown = math.MaxInt
)

// sixelDefaultPalette is the VT340 16-entry palette used when a Sixel
// stream selects a color register without defining it. Indices 16..255
// fall back to a grayscale ramp so reads are deterministic.
var sixelDefaultPalette = [16]color.NRGBA{
	{0x00, 0x00, 0x00, 0xFF}, // 0  Black
	{0x33, 0x33, 0xCC, 0xFF}, // 1  Blue
	{0xCC, 0x24, 0x24, 0xFF}, // 2  Red
	{0x33, 0xCC, 0x33, 0xFF}, // 3  Green
	{0xCC, 0x33, 0xCC, 0xFF}, // 4  Magenta
	{0x33, 0xCC, 0xCC, 0xFF}, // 5  Cyan
	{0xCC, 0xCC, 0x24, 0xFF}, // 6  Yellow
	{0x80, 0x80, 0x80, 0xFF}, // 7  Gray-50
	{0x44, 0x44, 0x44, 0xFF}, // 8  Gray-25
	{0x57, 0x57, 0x99, 0xFF}, // 9  Light blue
	{0x99, 0x57, 0x57, 0xFF}, // 10 Light red
	{0x57, 0x99, 0x57, 0xFF}, // 11 Light green
	{0x99, 0x57, 0x99, 0xFF}, // 12 Light magenta
	{0x57, 0x99, 0x99, 0xFF}, // 13 Light cyan
	{0x99, 0x99, 0x57, 0xFF}, // 14 Light yellow
	{0xCC, 0xCC, 0xCC, 0xFF}, // 15 Gray-75
}

// decodeImageBytes decodes a raw image (PNG, JPEG, GIF, or any format
// registered via blank import) into an NRGBA. Returns nil on failure.
func decodeImageBytes(data []byte) *image.NRGBA {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil
	}
	if cfg.Width > maxSixelWidth || cfg.Height > maxSixelHeight {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || img == nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() > maxSixelWidth || b.Dy() > maxSixelHeight {
		return nil
	}
	if nrgba, ok := img.(*image.NRGBA); ok {
		return nrgba
	}
	out := image.NewNRGBA(b)
	draw.Draw(out, b, img, image.Point{}, draw.Src)
	return out
}

// decodeSixel parses a Sixel DCS body (the bytes after the introducer's
// terminating 'q', i.e. the raster-attribute prefix + color definitions
// + sixel data). Returns the decoded image cropped to its actual extent.
// Returns nil for empty / oversized / unparseable input — the parser
// drops the graphic silently in that case.
func decodeSixel(data []byte) *image.NRGBA {
	return decodeSixelInto(data, nil)
}

// decodeSixelInto is decodeSixel that may build the image in scratch, a pixel buffer
// from an earlier decode, when the image fits in it. The returned image may then
// share scratch's memory, so the caller must be done with any image that used scratch
// before.
//
// The raster attributes ("Pan;Pad;Ph;Pv), when they give a size, set the first
// allocation. Without them the image starts at 64x64 and doubles as pixels arrive,
// which for a 966x768 video frame meant five allocations and four copies, about 9 MB
// per frame.
func decodeSixelInto(data, scratch []byte) *image.NRGBA {
	var pal [256]color.NRGBA
	copy(pal[:], sixelDefaultPalette[:])
	for i := 16; i < 256; i++ {
		v := uint8(((i - 16) * 0xFF) / (256 - 16))
		pal[i] = color.NRGBA{v, v, v, 0xFF}
	}

	var (
		cur       uint8
		col       int
		band      int // 6-row band index; band 0 covers pixels y=0..5
		repeat    int // pending run-length (1 when not active)
		repActive bool
		width     int
		height    int
		img       *image.NRGBA
		// rasterW/H are Ph/Pv from the raster attributes, 0 when not given or
		// past the caps. They only size the first allocation.
		rasterW, rasterH int
	)

	// grow reallocates img so x,y are addressable. Returns false on cap.
	grow := func(x, y int) bool {
		if x < 0 || y < 0 || x >= maxSixelWidth || y >= maxSixelHeight {
			return false
		}
		if img == nil {
			w, h := 64, 64
			if rasterW > 0 && rasterH > 0 {
				// Declared size, already checked against the caps.
				w, h = rasterW, rasterH
			}
			for w <= x {
				w *= 2
			}
			for h <= y {
				h *= 2
			}
			w, h = min(w, maxSixelWidth), min(h, maxSixelHeight)
			img = newNRGBAIn(scratch, w, h)
			return true
		}
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		nw, nh := w, h
		for nw <= x {
			nw *= 2
		}
		for nh <= y {
			nh *= 2
		}
		if nw == w && nh == h {
			return true
		}
		if nw > maxSixelWidth {
			nw = maxSixelWidth
		}
		if nh > maxSixelHeight {
			nh = maxSixelHeight
		}
		ni := image.NewNRGBA(image.Rect(0, 0, nw, nh))
		for y2 := range h {
			copy(ni.Pix[y2*ni.Stride:y2*ni.Stride+w*4],
				img.Pix[y2*img.Stride:y2*img.Stride+w*4])
		}
		img = ni
		return true
	}

	setPx := func(x, y int, c color.NRGBA) {
		if !grow(x, y) {
			return
		}
		off := y*img.Stride + x*4
		img.Pix[off+0] = c.R
		img.Pix[off+1] = c.G
		img.Pix[off+2] = c.B
		img.Pix[off+3] = c.A
		if x+1 > width {
			width = x + 1
		}
		if y+1 > height {
			height = y + 1
		}
	}

	writeSixel := func(s byte, count int) {
		if s < 0x3F || s > 0x7E || count <= 0 {
			return
		}
		bits := s - 0x3F // 6-bit vertical pixel mask, LSB = topmost
		baseY := band * 6
		c := pal[cur]
		xEnd := min(col+count, maxSixelWidth) // one past the last column written
		// Lowest row of the run: bit 5 set is baseY+5, only bit 0 is baseY. Only
		// read when bits != 0.
		lastY := baseY + 7 - mathbits.LeadingZeros8(bits)
		if bits == 0 || col >= xEnd {
			// '?' sets no pixel; it only moves the column.
			col += count
			return
		}
		if lastY >= maxSixelHeight || !grow(xEnd-1, lastY) {
			// Part of the run is past the height cap: the per-pixel path skips
			// exactly the pixels past it.
			for x := col; x < xEnd; x++ {
				for j := range 6 {
					if bits&(1<<j) != 0 {
						setPx(x, baseY+j, c)
					}
				}
			}
			col += count
			return
		}
		// Fast path: the whole run fits, so grow once and write each set row of
		// the run directly. A libsixel frame paints each band once per color, so
		// this loop runs for nearly every pixel of a video frame; the per-pixel
		// grow check was most of the decode time.
		px := [4]byte{c.R, c.G, c.B, c.A}
		for j := range 6 {
			if bits&(1<<j) == 0 {
				continue
			}
			off := (baseY+j)*img.Stride + col*4
			row := img.Pix[off : off+(xEnd-col)*4]
			for k := 0; k < len(row); k += 4 {
				copy(row[k:k+4], px[:])
			}
		}
		width = max(width, xEnd)
		height = max(height, lastY+1)
		col += count
	}

	i := 0
	n := len(data)
	for i < n {
		c := data[i]
		switch {
		case c == '"':
			// Raster attributes: "Pan;Pad;Ph;Pv. Only Ph/Pv are used, and
			// only to size the first allocation (see grow); the image still
			// ends where the last pixel was written.
			i++
			var attrs [4]int
			k := 0
			for i < n && (isDigit(data[i]) || data[i] == ';') {
				if data[i] == ';' {
					k++
					i++
					continue
				}
				v, ni := readInt(data, i)
				if k < len(attrs) {
					attrs[k] = v
				}
				i = ni
			}
			if img == nil && attrs[2] > 0 && attrs[3] > 0 &&
				attrs[2] <= maxSixelWidth && attrs[3] <= maxSixelHeight {
				rasterW, rasterH = attrs[2], attrs[3]
			}
		case c == '#':
			i++
			reg, ni := readInt(data, i)
			i = ni
			if i < n && data[i] == ';' {
				i++
				pu, ni := readInt(data, i)
				i = ni
				if i < n && data[i] == ';' {
					i++
				}
				px, ni := readInt(data, i)
				i = ni
				if i < n && data[i] == ';' {
					i++
				}
				py, ni := readInt(data, i)
				i = ni
				if i < n && data[i] == ';' {
					i++
				}
				pz, ni := readInt(data, i)
				i = ni
				if reg >= 0 && reg < 256 {
					switch pu {
					case 2:
						pal[reg] = color.NRGBA{
							uint8(clamp100(px) * 0xFF / 100),
							uint8(clamp100(py) * 0xFF / 100),
							uint8(clamp100(pz) * 0xFF / 100),
							0xFF,
						}
					default: // 1 = HLS (or unspecified — treat as HLS)
						pal[reg] = hlsToRGB(px, py, pz)
					}
					// Per DEC: a color-definition also selects the
					// register as current, so subsequent sixel data
					// without a separate "# Pc" still uses it.
					cur = uint8(reg)
				}
			} else if reg >= 0 && reg < 256 {
				cur = uint8(reg)
			}
		case c == '!':
			i++
			n1, ni := readInt(data, i)
			i = ni
			if n1 < 1 {
				n1 = 1
			}
			repeat = n1
			repActive = true
		case c == '$':
			col = 0
			i++
		case c == '-':
			col = 0
			band++
			i++
		case c >= 0x3F && c <= 0x7E:
			cnt := 1
			if repActive {
				cnt = repeat
				repActive = false
			}
			writeSixel(c, cnt)
			i++
		default:
			// Whitespace and unknown bytes: drop.
			i++
		}
	}
	if img == nil || width == 0 || height == 0 {
		return nil
	}
	return img.SubImage(image.Rect(0, 0, width, height)).(*image.NRGBA)
}

// newNRGBAIn returns a cleared w x h image whose pixels use scratch when it is large
// enough, else a new image. Cleared matters: a pixel no sixel writes stays
// transparent.
func newNRGBAIn(scratch []byte, w, h int) *image.NRGBA {
	n := w * h * 4
	if cap(scratch) < n {
		return image.NewNRGBA(image.Rect(0, 0, w, h))
	}
	pix := scratch[:n]
	clear(pix)
	return &image.NRGBA{Pix: pix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
}

// readInt scans an unsigned decimal at data[i:]. Returns the value and
// the index of the first non-digit byte. Returns -1 when no digits
// are present (so callers can distinguish "empty param" from "0").
func readInt(data []byte, i int) (int, int) {
	const cap = 1 << 20
	n := 0
	seen := false
	for i < len(data) && isDigit(data[i]) {
		n = min(n*10+int(data[i]-'0'), cap)
		i++
		seen = true
	}
	if !seen {
		return -1, i
	}
	return n, i
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func clamp100(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// hlsToRGB converts DEC HLS (H 0..360, L 0..100, S 0..100) to NRGBA.
// DEC's hue origin is +120° relative to modern HSL — H=0 is blue, not
// red. We rotate before the standard conversion.
func hlsToRGB(h, l, s int) color.NRGBA {
	H := math.Mod(float64(h)+240, 360)
	if H < 0 {
		H += 360
	}
	L := float64(clamp100(l)) / 100.0
	S := float64(clamp100(s)) / 100.0
	C := (1 - math.Abs(2*L-1)) * S
	X := C * (1 - math.Abs(math.Mod(H/60.0, 2)-1))
	m := L - C/2
	var r, g, b float64
	switch {
	case H < 60:
		r, g, b = C, X, 0
	case H < 120:
		r, g, b = X, C, 0
	case H < 180:
		r, g, b = 0, C, X
	case H < 240:
		r, g, b = 0, X, C
	case H < 300:
		r, g, b = X, 0, C
	default:
		r, g, b = C, 0, X
	}
	return color.NRGBA{
		uint8(math.Round((r + m) * 0xFF)),
		uint8(math.Round((g + m) * 0xFF)),
		uint8(math.Round((b + m) * 0xFF)),
		0xFF,
	}
}

// encodePNGFile writes a PNG-encoded copy of img into dir (defaulting
// to os.TempDir() when empty) and returns the absolute file path. The
// filename is the SHA-1 of the encoded bytes so repeated decodes of
// the same Sixel stream dedupe to one file on disk. The desktop GPU
// backends (metal/gl/sdl2) load images via filesystem path; data:
// URLs aren't decoded by those backends, so the on-disk hop is
// required. Returns "" on encode/write failure.
func encodePNGFile(img *image.NRGBA, dir string) string {
	if img == nil || img.Bounds().Empty() {
		return ""
	}
	st := pngScratchPool.Get().(*pngScratch)
	defer pngScratchPool.Put(st)
	if err := st.encode(img); err != nil {
		return ""
	}
	return writeContentFile(dir, func(w io.Writer) error {
		_, err := w.Write(st.out.Bytes())
		return err
	})
}

// pngScratch is the reusable state of encodePNGFile's PNG writer: the deflate state,
// the compressed pixel stream, and the finished file.
//
// The writer is not image/png's. That encoder picks a filter for each row by trying
// all five, and that search was most of the cost of a sixel video frame: a 966x768
// frame took 7.9 ms at BestSpeed. These files are a hand-off to the renderer in this
// process, read back once, so this writer uses filter None and BestSpeed deflate:
// 1.8 ms for the same frame, and the file is about the same size (82 KB against 79 KB)
// for terminal graphics, which are mostly flat color. The pools reuse every buffer,
// so a stream of images allocates none of them again.
type pngScratch struct {
	zw   *zlib.Writer
	idat bytes.Buffer // the zlib stream: one IDAT chunk's data
	out  bytes.Buffer // the whole PNG file
	row  []byte       // one filter-type byte, then one row of pixels
}

var pngScratchPool = sync.Pool{New: func() any { return new(pngScratch) }}

// maxPNGScratchBytes is the largest buffer a pooled pngScratch keeps. A larger image
// still encodes, but its buffers are not kept, so one huge image does not pin its
// memory in the pool.
const maxPNGScratchBytes = 16 << 20

// encode writes img to st.out as an 8-bit RGBA PNG.
func (st *pngScratch) encode(img *image.NRGBA) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if st.out.Cap() > maxPNGScratchBytes {
		st.out = bytes.Buffer{}
	}
	if st.idat.Cap() > maxPNGScratchBytes {
		st.idat = bytes.Buffer{}
	}
	st.idat.Reset()
	if st.zw == nil {
		zw, err := zlib.NewWriterLevel(&st.idat, zlib.BestSpeed)
		if err != nil {
			return err
		}
		st.zw = zw
	} else {
		st.zw.Reset(&st.idat)
	}
	// Each row is a filter-type byte (0, None) and the row's pixels, sent to the
	// deflate stream in one Write. The row is copied so the two parts go together.
	n := 1 + w*4
	if cap(st.row) < n {
		st.row = make([]byte, n)
	}
	row := st.row[:n]
	row[0] = 0
	for y := range h {
		off := img.PixOffset(b.Min.X, b.Min.Y+y)
		copy(row[1:], img.Pix[off:off+w*4])
		if _, err := st.zw.Write(row); err != nil {
			return err
		}
	}
	if err := st.zw.Close(); err != nil {
		return err
	}
	if cap(st.row) > maxPNGScratchBytes {
		st.row = nil
	}

	st.out.Reset()
	st.out.WriteString("\x89PNG\r\n\x1a\n")
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(h))
	ihdr[8] = 8  // bit depth
	ihdr[9] = 6  // color type: RGBA (straight alpha, as NRGBA)
	ihdr[10] = 0 // compression: deflate
	ihdr[11] = 0 // filter method: adaptive (each row names its own filter)
	ihdr[12] = 0 // no interlace
	writePNGChunk(&st.out, "IHDR", ihdr[:])
	writePNGChunk(&st.out, "IDAT", st.idat.Bytes())
	writePNGChunk(&st.out, "IEND", nil)
	return nil
}

// writePNGChunk appends one PNG chunk: length, type, data, and the CRC-32 of type and
// data.
func writePNGChunk(out *bytes.Buffer, typ string, data []byte) {
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(data)))
	copy(hdr[4:8], typ)
	out.Write(hdr[:])
	out.Write(data)
	crc := crc32.Update(crc32.ChecksumIEEE(hdr[4:8]), crc32.IEEETable, data)
	var tail [4]byte
	binary.BigEndian.PutUint32(tail[:], crc)
	out.Write(tail[:])
}

// writePNGBytesFile is encodePNGFile for a PNG the client already encoded: raw is
// written as it is, under the same content-hash name. The caller checks the header
// (decodeImageBytes, or image.DecodeConfig at the least); this function does not
// look at the bytes. Returns "" on write failure.
func writePNGBytesFile(raw []byte, dir string) string {
	if len(raw) == 0 {
		return ""
	}
	return writeContentFile(dir, func(w io.Writer) error {
		_, err := w.Write(raw)
		return err
	})
}

// writeContentFile is the shared half of encodePNGFile and writePNGBytesFile. It
// creates a temp file in dir (os.TempDir() when empty), lets write fill it, and
// renames it to "term-sixel-<sha1>.png", so equal content dedupes to one file.
// Returns the final path, or "" on failure.
//
// The hash is computed via io.MultiWriter during the write pass so no
// second open/read round-trip is needed. Previously the function
// re-opened the temp file to hash it; on Open failure it returned the
// unregistered temp path, leaking the file permanently.
func writeContentFile(dir string, write func(io.Writer) error) string {
	if dir == "" {
		dir = os.TempDir()
	}
	tmp, err := os.CreateTemp(dir, "term-sixel-*.png")
	if err != nil {
		return ""
	}
	tmpPath := tmp.Name()
	h := sha1.New()
	if err := write(io.MultiWriter(tmp, h)); err != nil {
		// Best-effort close; the write already failed, nothing to report.
		_ = tmp.Close()
		// Best-effort removal of the unusable temp file.
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := tmp.Close(); err != nil {
		// Best-effort removal; the file may hold a truncated PNG.
		_ = os.Remove(tmpPath)
		return ""
	}
	hash := hex.EncodeToString(h.Sum(nil))
	finalPath := filepath.Join(dir, "term-sixel-"+hash+".png")
	if finalPath == tmpPath {
		return tmpPath
	}
	if _, err := os.Stat(finalPath); err == nil {
		// Best-effort removal; the content-addressed file already exists.
		_ = os.Remove(tmpPath)
		return finalPath
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return tmpPath
	}
	return finalPath
}
