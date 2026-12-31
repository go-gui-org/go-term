package term

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

// apcHelper wraps a fresh parser+grid for APC/KGP tests.
type apcHelper struct {
	g       *grid
	p       *parser
	replies [][]byte
	dir     string
}

func newAPCHelper(t *testing.T) *apcHelper {
	t.Helper()
	g := newGrid(24, 80)
	g.CellPxW, g.CellPxH = 8, 16
	p := newParser(g)
	p.SetGraphicsDir(t.TempDir())
	h := &apcHelper{g: g, p: p, dir: p.graphicsDir}
	p.SetReplyHandler(func(b []byte) {
		cp := make([]byte, len(b))
		copy(cp, b)
		h.replies = append(h.replies, cp)
	})
	return h
}

func (h *apcHelper) feed(s string) {
	h.p.Feed([]byte(s))
}

// feedAPC wraps payload in ESC _ G … ESC \.
func (h *apcHelper) feedAPC(payload string) {
	h.feed("\x1b_G" + payload + "\x1b\\")
}

// makePNG creates a minimal valid 1×1 PNG and returns its bytes + base64.
func makePNG(t *testing.T) ([]byte, string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 0xFF, G: 0, B: 0, A: 0xFF})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	raw := buf.Bytes()
	return raw, base64.StdEncoding.EncodeToString(raw)
}

// makeSquarePNGBase64 encodes an n x n PNG and returns its base64 text.
func makeSquarePNGBase64(t *testing.T, n int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// --- State machine tests ---

func TestParser_APC_StateTransition(t *testing.T) {
	h := newAPCHelper(t)
	// ESC _ must enter stAPC; ESC \ must trigger dispatch and return to stGround.
	// Non-G payload is dropped silently (no reply, no graphics).
	h.feedAPC("a=q,q=2;")
	// q=2 suppresses reply — just verify no panic and state is clean.
	if h.p.state != stGround {
		t.Fatalf("state = %d; want stGround after ESC \\", h.p.state)
	}
}

func TestParser_APC_BareESCAborts(t *testing.T) {
	h := newAPCHelper(t)
	// ESC _ G ... ESC [something other than \] → abort APC, restart as ESC.
	// The 'P' after the bare ESC starts a DCS; the whole sequence should not crash.
	h.feed("\x1b_Gfoo\x1bP\x1b\\")
	if h.p.state != stGround {
		t.Fatalf("state = %d after abort; want stGround", h.p.state)
	}
}

func TestParser_APC_NonKittyIgnored(t *testing.T) {
	h := newAPCHelper(t)
	// APC payload not starting with 'G' must be silently dropped.
	// feedAPC adds 'G', so use raw feed here to send a non-G APC.
	h.feed("\x1b_Xfoo=bar;\x1b\\")
	if len(h.replies) != 0 {
		t.Fatalf("got %d replies; want 0 for non-G APC", len(h.replies))
	}
	if len(h.g.Graphics) != 0 {
		t.Fatalf("got %d graphics; want 0", len(h.g.Graphics))
	}
}

// --- Query ---

func TestParser_APC_KittyQuery(t *testing.T) {
	h := newAPCHelper(t)
	h.feedAPC("a=q,i=42;")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1", len(h.replies))
	}
	got := string(h.replies[0])
	if !strings.Contains(got, "i=42") {
		t.Errorf("reply %q missing i=42", got)
	}
	if !strings.Contains(got, "OK") {
		t.Errorf("reply %q missing OK", got)
	}
}

func TestParser_APC_KittyQuietMode(t *testing.T) {
	h := newAPCHelper(t)
	// q=2 suppresses all replies.
	h.feedAPC("a=q,i=1,q=2;")
	if len(h.replies) != 0 {
		t.Fatalf("got %d replies with q=2; want 0", len(h.replies))
	}
	// q=1 suppresses OK but not errors.
	h.feedAPC("a=q,i=2,q=1;")
	if len(h.replies) != 0 {
		// query action always succeeds → OK → suppressed by q=1
		t.Fatalf("got %d replies with q=1 for OK; want 0", len(h.replies))
	}
}

// A query with e=T asks which keys are supported. The reply repeats e=T and the
// supported keys. diurnal picks the Kitty protocol only for exactly this answer.
func TestParser_APC_KittyFeatureQuery(t *testing.T) {
	cases := []struct{ name, query, want string }{
		{
			"diurnal",
			"a=q,i=31,e=T,U=1", // diurnal sends exactly this
			"i=31,e=T,U=1;OK",
		},
		{
			"all supported keys",
			"a=q,e=T,i=7,f=100,o=z,s=2,v=3,c=4,r=5,C=1,U=1;",
			"i=7,e=T,f=100,o=z,s=2,v=3,c=4,r=5,C=1,U=1;OK",
		},
		{"unsupported medium", "a=q,e=T,i=8,t=s;", "i=8,e=T;OK"},
		{"unsupported values", "a=q,e=T,i=9,f=16,o=x;", "i=9,e=T;OK"},
		{"size past the grid limit", "a=q,e=T,i=11,c=1025,r=1025;", "i=11,e=T;OK"},
		{"raw size past the decode limit", "a=q,e=T,i=12,s=4097,v=4097;", "i=12,e=T;OK"},
		{"raw size at the decode limit", "a=q,e=T,i=13,s=4096,v=4096;", "i=13,e=T,s=4096,v=4096;OK"},
		{"other query type", "a=q,e=Z,i=10,U=1;", "i=10;OK"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newAPCHelper(t)
			h.feedAPC(tc.query)
			if len(h.replies) != 1 {
				t.Fatalf("got %d replies; want 1", len(h.replies))
			}
			want := "\x1b_G" + tc.want + "\x1b\\"
			if got := string(h.replies[0]); got != want {
				t.Errorf("reply = %q; want %q", got, want)
			}
		})
	}
}

// --- Transmit + display (a=T) ---

func TestParser_APC_KittyTransmitAndDisplay(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1", len(h.g.Graphics))
	}
}

// --- Transmit only (a=t) → stored in kittyStore, not displayed ---

func TestParser_APC_KittyTransmitPNG_Store(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=7,q=1;" + b64)
	if len(h.g.Graphics) != 0 {
		t.Fatalf("action=t should not display; got %d graphics", len(h.g.Graphics))
	}
	if h.p.kittyStore == nil || h.p.kittyStore[7].path == "" {
		t.Fatal("image not stored in kittyStore[7]")
	}
}

// --- Place (a=p) ---

func TestParser_APC_KittyPlace(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	// Transmit with id=3.
	h.feedAPC("a=t,f=100,i=3,q=1;" + b64)
	if h.p.kittyStore == nil || h.p.kittyStore[3].path == "" {
		t.Fatal("transmit failed; kittyStore[3] empty")
	}
	// Place: should add a graphic.
	h.feedAPC("a=p,i=3,q=1;")
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after place; want 1", len(h.g.Graphics))
	}
}

// --- Cursor movement policy (C=) ---

// C=1 on a=T must leave the cursor exactly where the image was placed;
// without it the placement advances one row per image row.
func TestParser_APC_KittyTransmitAndDisplay_NoCursorMove(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,C=1,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1", len(h.g.Graphics))
	}
	if h.g.CursorR != 0 {
		t.Fatalf("CursorR = %d after C=1 display; want 0", h.g.CursorR)
	}
}

// The C=0 default (and a missing C= key) moves the cursor past the image as
// kitty does: right of its last column, on its last row. A 1x1-cell image
// leaves it one column right on the same row.
func TestParser_APC_KittyTransmitAndDisplay_CursorMovesByDefault(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1", len(h.g.Graphics))
	}
	if h.g.CursorR != 0 || h.g.CursorC != 1 {
		t.Fatalf("cursor at (%d,%d); want (0,1), just right of the image",
			h.g.CursorR, h.g.CursorC)
	}
}

// C=1 must also suppress the advance on the place action (a=p), which is the
// path yazi uses to re-show an already-transmitted preview.
func TestParser_APC_KittyPlace_NoCursorMove(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=9,q=1;" + b64)
	h.feedAPC("a=p,i=9,C=1,q=1;")
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after place; want 1", len(h.g.Graphics))
	}
	if h.g.CursorR != 0 {
		t.Fatalf("CursorR = %d after C=1 place; want 0", h.g.CursorR)
	}
}

// Lowercase c= is the placement column count, not the cursor policy; it must
// not be mistaken for C=1.
func TestParser_APC_KittyLowercaseC_NotCursorPolicy(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,c=1,q=1;" + b64)
	if h.g.CursorR == 0 && h.g.CursorC == 0 {
		t.Fatal("c=1 suppressed the cursor advance; only C=1 should")
	}
}

// The place action without C= must keep advancing the cursor — the C=1 gate
// must not leak into the default path.
func TestParser_APC_KittyPlace_CursorMovesByDefault(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=10,q=1;" + b64)
	h.feedAPC("a=p,i=10,q=1;")
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after place; want 1", len(h.g.Graphics))
	}
	if h.g.CursorR != 0 || h.g.CursorC != 1 {
		t.Fatalf("cursor at (%d,%d) after default place; want (0,1)",
			h.g.CursorR, h.g.CursorC)
	}
}

// Only the exact value "1" suppresses the advance. Anything else — a
// non-numeric value, or a numeric one the spec doesn't define — falls back to
// moving the cursor, matching how m= is treated.
func TestParser_APC_KittyC_NonOneValuesMoveCursor(t *testing.T) {
	for _, val := range []string{"0", "2", "x", "", "01"} {
		t.Run("C="+val, func(t *testing.T) {
			h := newAPCHelper(t)
			_, b64 := makePNG(t)
			h.feedAPC("a=T,f=100,C=" + val + ",q=1;" + b64)
			if h.g.CursorR == 0 && h.g.CursorC == 0 {
				t.Fatalf("C=%q suppressed the cursor advance; only C=1 should", val)
			}
		})
	}
}

// An anonymous transmit (no i=) displays via the id == 0 branch of kittyFinish
// rather than the action == 'T' one; C=1 has to gate that branch too.
func TestParser_APC_KittyAnonymousTransmit_NoCursorMove(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,C=1,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1 (anonymous transmit displays)", len(h.g.Graphics))
	}
	if h.g.CursorR != 0 {
		t.Fatalf("CursorR = %d after anonymous C=1 display; want 0", h.g.CursorR)
	}
}

// A chunked transfer carries C= on its opening chunk only — the placement at
// m=0 must still honor it.
func TestParser_APC_KittyChunked_NoCursorMove(t *testing.T) {
	h := newAPCHelper(t)
	raw, _ := makePNG(t)
	full := base64.StdEncoding.EncodeToString(raw)
	mid := len(full) / 2
	h.feedAPC("a=T,f=100,C=1,i=11,m=1,q=1;" + full[:mid])
	h.feedAPC("m=0,q=1;" + full[mid:])
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1", len(h.g.Graphics))
	}
	if h.g.CursorR != 0 {
		t.Fatalf("CursorR = %d after chunked C=1 display; want 0", h.g.CursorR)
	}
}

// --- Chunked transmission ---

func TestParser_APC_KittyChunked(t *testing.T) {
	h := newAPCHelper(t)
	raw, _ := makePNG(t)
	// Split base64 into two halves.
	full := base64.StdEncoding.EncodeToString(raw)
	mid := len(full) / 2
	part1 := full[:mid]
	part2 := full[mid:]

	// First chunk: m=1 (more).
	h.feedAPC("a=T,f=100,i=5,m=1,q=1;" + part1)
	if len(h.g.Graphics) != 0 {
		t.Fatalf("should not display mid-chunk; got %d graphics", len(h.g.Graphics))
	}
	// Last chunk: m=0 (default / omitted).
	h.feedAPC("a=T,f=100,i=5,m=0,q=1;" + part2)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after final chunk; want 1", len(h.g.Graphics))
	}
}

// --- Delete (a=d) ---

func TestParser_APC_KittyDelete(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=9,q=1;" + b64)
	if h.p.kittyStore[9].path == "" {
		t.Fatal("transmit failed")
	}
	// Uppercase I: delete by id *and* free the stored data.
	h.feedAPC("a=d,d=I,i=9,q=2;")
	if h.p.kittyStore != nil && h.p.kittyStore[9].path != "" {
		t.Fatal("image not deleted from kittyStore")
	}
}

func TestParser_APC_KittyDeleteAll(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=10,q=1;" + b64)
	h.feedAPC("a=t,f=100,i=11,q=1;" + b64)
	// Lowercase a: placements go, stored data survives for a later a=p.
	h.feedAPC("a=d,d=a,q=2;")
	if len(h.p.kittyStore) != 2 {
		t.Fatalf("kittyStore has %d entries after d=a; want 2 (data kept)",
			len(h.p.kittyStore))
	}
}

// --- Delete removes the on-screen placement, not just the stored data ---

// The bug this covers: yazi (and other previewers) clear an image preview with
// ESC _ G q=2,a=d,d=A ESC \. Freeing only kittyStore left the image painted on
// screen for the rest of the session.
func TestParser_APC_KittyDeleteAll_RemovesPlacements(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=12,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after display; want 1", len(h.g.Graphics))
	}
	h.feedAPC("q=2,a=d,d=A;") // yazi's erase sequence, verbatim
	if len(h.g.Graphics) != 0 {
		t.Fatalf("got %d graphics after d=A; want 0", len(h.g.Graphics))
	}
	if len(h.p.kittyStore) != 0 {
		t.Fatalf("kittyStore has %d entries after d=A; want 0", len(h.p.kittyStore))
	}
}

// a=d is a Kitty command and Kitty owns only its own layer. Sixel and iTerm2
// images share the Graphics list but have no delete sequence at all — they go
// away only when the client paints over them — so d=a must step over them.
func TestParser_APC_KittyDeleteAll_LeavesSixel(t *testing.T) {
	h := newAPCHelper(t)
	// A non-KGP image (sixel/iTerm2 both land here) next to a Kitty one.
	h.g.CursorR, h.g.CursorC = 0, 0
	h.g.AddGraphic("sixel.png", 16, 32)
	h.g.CursorR, h.g.CursorC = 5, 0
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=19,q=1;" + b64)
	if len(h.g.Graphics) != 2 {
		t.Fatalf("setup: got %d graphics; want 2", len(h.g.Graphics))
	}

	h.feedAPC("q=2,a=d,d=A;")
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after d=A; want 1 (sixel must survive)",
			len(h.g.Graphics))
	}
	if got := h.g.Graphics[0].Src; got != "sixel.png" {
		t.Errorf("surviving graphic Src = %q; want sixel.png", got)
	}
	if h.g.Graphics[0].kgp {
		t.Error("surviving graphic is a KGP placement; d=A should have taken it")
	}
}

// No d= key at all means "delete all visible placements" per the spec.
func TestParser_APC_KittyDelete_NoSelectorDeletesAll(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=13,q=1;" + b64)
	h.feedAPC("a=d,q=2;")
	if len(h.g.Graphics) != 0 {
		t.Fatalf("got %d graphics after bare a=d; want 0", len(h.g.Graphics))
	}
	// Data kept: bare a=d is the lowercase (soft) form.
	if h.p.kittyStore[13].path == "" {
		t.Fatal("bare a=d freed the stored image data; want it kept")
	}
}

// d=i removes only the named image's placements and leaves the others.
func TestParser_APC_KittyDeleteByID_LeavesOthers(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=14,q=1;" + b64)
	h.feedAPC("a=T,f=100,i=15,q=1;" + b64)
	if len(h.g.Graphics) != 2 {
		t.Fatalf("got %d graphics; want 2", len(h.g.Graphics))
	}
	h.feedAPC("a=d,d=i,i=14,q=2;")
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics after d=i,i=14; want 1", len(h.g.Graphics))
	}
	if h.g.Graphics[0].ID != 15 {
		t.Fatalf("surviving graphic has ID %d; want 15", h.g.Graphics[0].ID)
	}
	// Lowercase i keeps the data, so the image can be re-placed.
	h.feedAPC("a=p,i=14,q=1;")
	if len(h.g.Graphics) != 2 {
		t.Fatalf("re-place after d=i failed; got %d graphics", len(h.g.Graphics))
	}
}

// Unimplemented selectors must be no-ops, not an accidental delete-by-id.
func TestParser_APC_KittyDelete_UnknownSelectorIsNoOp(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=16,q=1;" + b64)
	h.feedAPC("a=d,d=z,i=16,q=2;")
	if len(h.g.Graphics) != 1 {
		t.Fatalf("d=z removed %d graphics; want it ignored", 1-len(h.g.Graphics))
	}
	if h.p.kittyStore[16].path == "" {
		t.Fatal("d=z freed stored data; want it ignored")
	}
}

// --- Raw RGBA / RGB ---

func TestParser_APC_KittyRGBA(t *testing.T) {
	// 2×2 RGBA image: 4 pixels × 4 bytes = 16 bytes.
	raw := make([]byte, 16)
	for i := range 4 {
		raw[i*4+0] = 0xFF // R
		raw[i*4+3] = 0xFF // A
	}
	b64 := base64.StdEncoding.EncodeToString(raw)
	h := newAPCHelper(t)
	h.feedAPC("a=T,f=32,s=2,v=2,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics for RGBA; want 1", len(h.g.Graphics))
	}
}

func TestParser_APC_KittyRGB(t *testing.T) {
	// 2×2 RGB image: 4 pixels × 3 bytes = 12 bytes.
	raw := make([]byte, 12)
	for i := range 4 {
		raw[i*3+0] = 0xFF // R
	}
	b64 := base64.StdEncoding.EncodeToString(raw)
	h := newAPCHelper(t)
	h.feedAPC("a=T,f=24,s=2,v=2,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics for RGB; want 1", len(h.g.Graphics))
	}
}

// --- Error handling ---

func TestParser_APC_KittyBadBase64(t *testing.T) {
	h := newAPCHelper(t)
	// Invalid base64 → decode fails → image silently dropped.
	h.feedAPC("a=T,f=100,q=2;!!!notbase64!!!")
	if len(h.g.Graphics) != 0 {
		t.Fatalf("got %d graphics for bad base64; want 0", len(h.g.Graphics))
	}
}

func TestParser_APC_KittyRGBAMissingDimensions(t *testing.T) {
	raw := make([]byte, 16)
	b64 := base64.StdEncoding.EncodeToString(raw)
	h := newAPCHelper(t)
	// f=32 without s=/v= → w=0,h=0 → decode fails silently.
	h.feedAPC("a=T,f=32,q=2;" + b64)
	if len(h.g.Graphics) != 0 {
		t.Fatalf("got %d graphics with missing dims; want 0", len(h.g.Graphics))
	}
}

// --- kittyRawToNRGBA unit tests ---

func TestKittyRawToNRGBA_RGBA(t *testing.T) {
	raw := []byte{0xFF, 0x00, 0x00, 0xFF} // 1×1 opaque red RGBA
	img := kittyRawToNRGBA(raw, 1, 1, 4)
	if img == nil {
		t.Fatal("returned nil")
	}
	got := img.NRGBAAt(0, 0)
	want := color.NRGBA{R: 0xFF, G: 0, B: 0, A: 0xFF}
	if got != want {
		t.Errorf("pixel = %v; want %v", got, want)
	}
}

func TestKittyRawToNRGBA_RGB(t *testing.T) {
	raw := []byte{0x00, 0xFF, 0x00} // 1×1 green RGB
	img := kittyRawToNRGBA(raw, 1, 1, 3)
	if img == nil {
		t.Fatal("returned nil")
	}
	got := img.NRGBAAt(0, 0)
	want := color.NRGBA{R: 0, G: 0xFF, B: 0, A: 0xFF}
	if got != want {
		t.Errorf("pixel = %v; want %v", got, want)
	}
}

func TestKittyRawToNRGBA_TooShort(t *testing.T) {
	raw := []byte{0xFF, 0x00} // 2×2 RGBA needs 16 bytes
	if img := kittyRawToNRGBA(raw, 2, 2, 4); img != nil {
		t.Fatal("expected nil for too-short raw data")
	}
}

func TestKittyRawToNRGBA_InvalidDims(t *testing.T) {
	if img := kittyRawToNRGBA([]byte{0xFF}, 0, 1, 4); img != nil {
		t.Fatal("expected nil for w=0")
	}
}

// --- DoS guards ---

func TestParser_APC_KittyChunked_PendingChunkCap(t *testing.T) {
	h := newAPCHelper(t)
	// Fill maxKittyPendingChunks slots with open (m=1) streams.
	for i := 1; i <= maxKittyPendingChunks; i++ {
		h.feedAPC(fmt.Sprintf("a=T,f=100,i=%d,m=1;AAAA", i))
	}
	if len(h.p.kittyChunks) != maxKittyPendingChunks {
		t.Fatalf("kittyChunks = %d; want %d", len(h.p.kittyChunks), maxKittyPendingChunks)
	}
	// A new ID when the table is full trades places with the oldest entry
	// (see TestParser_APC_KittyChunked_PendingCapEvictsOldest); either way the
	// table never grows past the cap.
	h.feedAPC(fmt.Sprintf("a=T,f=100,i=%d,m=1;AAAA", maxKittyPendingChunks+1))
	if len(h.p.kittyChunks) > maxKittyPendingChunks {
		t.Fatalf("kittyChunks grew to %d; cap is %d", len(h.p.kittyChunks), maxKittyPendingChunks)
	}
}

func TestParser_APC_KittyStore_EvictsAtCapacity(t *testing.T) {
	h := newAPCHelper(t)
	// Pre-fill store to capacity with dummy (path-less) entries.
	h.p.kittyStore = make(map[uint32]kittyEntry, maxKittyStoreEntries)
	for i := uint32(1); i <= maxKittyStoreEntries; i++ {
		h.p.kittyStore[i] = kittyEntry{path: ""}
	}
	_, b64 := makePNG(t)
	h.feedAPC(fmt.Sprintf("a=t,f=100,i=%d,q=1;", maxKittyStoreEntries+1) + b64)
	// One old entry evicted, new entry added: total stays at capacity.
	if len(h.p.kittyStore) != maxKittyStoreEntries {
		t.Fatalf("store has %d entries after eviction; want %d", len(h.p.kittyStore), maxKittyStoreEntries)
	}
}

func TestParser_APC_KittyChunked_OversizeDropped(t *testing.T) {
	h := newAPCHelper(t)
	// Pre-fill accumulator to the per-image byte cap.
	h.p.kittyChunks = map[uint32]kittyPending{42: {b64: make([]byte, maxKittyImageBytes)}}
	// Additional data must be silently dropped (would exceed cap).
	h.feedAPC("a=T,f=100,i=42,m=1;AAAA")
	if got := len(h.p.kittyChunks[42].b64); got != maxKittyImageBytes {
		t.Fatalf("accumulator grew to %d after cap; want %d", got, maxKittyImageBytes)
	}
}

// A raw transmission declares its pixel dimensions on the opening chunk, so an
// image past the decoder's ceiling is refused there — buffering up to
// maxKittyImageBytes of base64 first only to have kittyRawToNRGBA reject it
// wastes tens of MB per hostile stream.
func TestParser_APC_KittyChunked_OversizeDimsRejectedUpFront(t *testing.T) {
	h := newAPCHelper(t)
	h.feedAPC("a=T,f=32,s=99999,v=10,i=7,m=1,q=0;AAAA")
	if len(h.p.kittyChunks) != 0 {
		t.Errorf("buffered %d pending transmissions; want 0 (dims rejected)",
			len(h.p.kittyChunks))
	}
	if len(h.replies) != 1 || !bytes.Contains(h.replies[0], []byte("EINVAL")) {
		t.Fatalf("replies = %q; want one EINVAL", h.replies)
	}
}

// A refused opening chunk leaves payload-only continuations still coming down
// the wire. They must be discarded: routing them to the previously open id
// would splice a hostile stream's bytes into an unrelated live transfer.
func TestParser_APC_KittyChunked_RefusedOpenerDiscardsContinuations(t *testing.T) {
	h := newAPCHelper(t)
	_, full := makePNG(t)
	mid := len(full) / 2

	h.feedAPC("a=t,f=100,i=21,m=1,q=1;" + full[:mid]) // legitimate, in flight
	// Refused: raw dimensions past the decoder's ceiling.
	h.feedAPC("a=T,f=32,s=99999,v=10,i=7,m=1,q=1;QUFB")
	h.feedAPC("m=1;QUFB") // continuation of the refused transfer
	h.feedAPC("m=0;QUFB") // its finalising chunk
	h.feedAPC("i=21,m=0,q=1;" + full[mid:])

	if h.p.kittyStore[21].path == "" {
		t.Fatal("live transfer 21 was corrupted by the refused transfer's chunks")
	}
	if len(h.p.kittyChunks) != 0 {
		t.Errorf("%d pending entries left behind; want 0", len(h.p.kittyChunks))
	}
	if h.p.kittyOpenDropped {
		t.Error("kittyOpenDropped still set after the refused transfer closed")
	}
}

// maxKittyImageBytes bounds one transmission; without a second, shared bound
// maxKittyPendingChunks abandoned transfers could each hold a full-size buffer.
func TestParser_APC_KittyChunked_TotalPendingByteCap(t *testing.T) {
	h := newAPCHelper(t)
	h.p.kittyChunks = make(map[uint32]kittyPending)
	// One transfer already holds the whole shared budget.
	h.p.putKittyPending(1, kittyPending{b64: make([]byte, maxKittyPendingBytes)})

	h.feedAPC("a=T,f=100,i=2,m=1,q=1;AAAA")
	if got := len(h.p.kittyChunks[2].b64); got != 0 {
		t.Errorf("second transfer buffered %d bytes; want 0 (budget spent)", got)
	}
	if got := h.p.kittyPendingBytes; got != maxKittyPendingBytes {
		t.Errorf("kittyPendingBytes = %d; want %d", got, maxKittyPendingBytes)
	}
}

// The shared budget is returned when a transmission completes, or a long
// session of chunked images would starve itself.
func TestParser_APC_KittyChunked_PendingBytesReleasedOnFinish(t *testing.T) {
	h := newAPCHelper(t)
	_, full := makePNG(t)
	mid := len(full) / 2

	h.feedAPC("a=t,f=100,i=31,m=1,q=1;" + full[:mid])
	if h.p.kittyPendingBytes != mid {
		t.Fatalf("kittyPendingBytes = %d after first chunk; want %d",
			h.p.kittyPendingBytes, mid)
	}
	h.feedAPC("i=31,m=0,q=1;" + full[mid:])
	if h.p.kittyPendingBytes != 0 {
		t.Errorf("kittyPendingBytes = %d after finish; want 0", h.p.kittyPendingBytes)
	}
}

// A transmission whose tail was dropped for exceeding a byte cap can only
// decode to garbage, so it must answer the client with an error rather than
// spending a full-size decode buffer on it — and must leave no graphic behind.
func TestParser_APC_KittyChunked_TruncatedRepliesError(t *testing.T) {
	h := newAPCHelper(t)
	h.p.kittyChunks = make(map[uint32]kittyPending)
	h.p.putKittyPending(42, kittyPending{b64: make([]byte, maxKittyImageBytes)})

	h.feedAPC("a=T,f=100,i=42,m=1,q=0;QUFB") // dropped: over the per-image cap
	h.feedAPC("i=42,m=0,q=0;QUFB")

	if len(h.g.Graphics) != 0 {
		t.Errorf("got %d graphics from a truncated transmission; want 0",
			len(h.g.Graphics))
	}
	if len(h.replies) != 1 || !bytes.Contains(h.replies[0], []byte("EINVAL")) {
		t.Fatalf("replies = %q; want one EINVAL", h.replies)
	}
	if h.p.kittyPendingBytes != 0 {
		t.Errorf("kittyPendingBytes = %d after finish; want 0", h.p.kittyPendingBytes)
	}
}

// --- Additional action tests ---

func TestParser_APC_KittyDeleteAll_Uppercase(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=10,q=1;" + b64)
	if h.p.kittyStore[10].path == "" {
		t.Fatal("transmit failed")
	}
	h.feedAPC("a=d,d=A,q=2;")
	if len(h.p.kittyStore) != 0 {
		t.Fatalf("kittyStore has %d entries after d=A; want 0", len(h.p.kittyStore))
	}
}

func TestParser_APC_KittyUnknownAction_ErrorReply(t *testing.T) {
	h := newAPCHelper(t)
	h.feedAPC("a=z,i=1;")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for unknown action", len(h.replies))
	}
	if !strings.Contains(string(h.replies[0]), "EINVAL") {
		t.Errorf("reply %q missing EINVAL", string(h.replies[0]))
	}
}

func TestParser_APC_KittyPlace_UnknownID_ErrorReply(t *testing.T) {
	h := newAPCHelper(t)
	h.feedAPC("a=p,i=99;")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for unknown id", len(h.replies))
	}
	if !strings.Contains(string(h.replies[0]), "ENOENT") {
		t.Errorf("reply %q missing ENOENT", string(h.replies[0]))
	}
}

// --- File/temp-file medium rejection ---

// A query must answer as the real transmission would. A client that reads OK for a
// medium go-term refuses (tgk with t=f) sends it, gets EINVAL, and shows nothing.
func TestParser_APC_KittyQueryMedium(t *testing.T) {
	const (
		ok      = "\x1b_Gi=5;OK\x1b\\"
		refused = "\x1b_Gi=5;EINVAL:unsupported\x1b\\"
	)
	cases := []struct{ name, keys, want string }{
		{"default", "", ok},
		{"direct", ",t=d", ok},
		{"file", ",t=f", refused},
		{"temp file", ",t=t", refused},
		{"shared memory", ",t=s", refused},
		{"unknown", ",t=x", refused},
		{"file q=1", ",t=f,q=1", refused},
		{"file q=2", ",t=f,q=2", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newAPCHelper(t)
			h.feedAPC("a=q,i=5" + tc.keys + ";")
			if got := string(bytes.Join(h.replies, nil)); got != tc.want {
				t.Errorf("reply = %q; want %q", got, tc.want)
			}
		})
	}
}

// Query and transmit must not disagree about a medium.
// The payload is a valid 1x1 RGBA pixel, so only the medium can cause a refusal.
func TestParser_APC_KittyQueryMediumMatchesTransmit(t *testing.T) {
	for _, medium := range []string{"f", "t", "s", "x"} {
		t.Run(medium, func(t *testing.T) {
			reply := func(action string) string {
				h := newAPCHelper(t)
				h.feedAPC("a=" + action + ",i=5,f=32,s=1,v=1,t=" + medium + ";/wAA/w==")
				return string(bytes.Join(h.replies, nil))
			}
			if q, tx := reply("q"), reply("t"); q != tx {
				t.Errorf("query reply %q; transmit reply %q", q, tx)
			}
		})
	}
}

func TestParser_APC_KittyFileMediumRejected(t *testing.T) {
	h := newAPCHelper(t)
	// t=f requests pixel data from a host file path — not implemented.
	h.feedAPC("a=t,t=f,i=1;/some/path")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for t=f", len(h.replies))
	}
	if !strings.Contains(string(h.replies[0]), "EINVAL") {
		t.Errorf("reply %q missing EINVAL", string(h.replies[0]))
	}
	if len(h.p.kittyStore) != 0 {
		t.Errorf("kittyStore must stay empty after t=f rejection, got %d entries", len(h.p.kittyStore))
	}
}

func TestParser_APC_KittyTempFileMediumRejected(t *testing.T) {
	h := newAPCHelper(t)
	// t=t (temp file) is also rejected.
	h.feedAPC("a=t,t=t,i=2;/tmp/img")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for t=t", len(h.replies))
	}
	if !strings.Contains(string(h.replies[0]), "EINVAL") {
		t.Errorf("reply %q missing EINVAL", string(h.replies[0]))
	}
	if len(h.p.kittyStore) != 0 {
		t.Errorf("kittyStore must stay empty after t=t rejection, got %d entries", len(h.p.kittyStore))
	}
}

func TestParser_APC_KittyShmMediumRejected(t *testing.T) {
	h := newAPCHelper(t)
	// t=s (shared memory) is also a host resource — reject before accumulating.
	h.feedAPC("a=t,t=s,i=4;kitty-shm-XXXXX")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for t=s", len(h.replies))
	}
	if !strings.Contains(string(h.replies[0]), "EINVAL") {
		t.Errorf("reply %q missing EINVAL", string(h.replies[0]))
	}
	if len(h.p.kittyStore) != 0 {
		t.Errorf("kittyStore must stay empty after t=s rejection, got %d entries", len(h.p.kittyStore))
	}
}

func TestParser_APC_KittyTransmitAndDisplay_FileMediumRejected(t *testing.T) {
	h := newAPCHelper(t)
	// a=T (transmit+display) with t=f must also be rejected — no image placed.
	h.feedAPC("a=T,t=f,i=3;/path")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for a=T,t=f", len(h.replies))
	}
	if !strings.Contains(string(h.replies[0]), "EINVAL") {
		t.Errorf("reply %q missing EINVAL", string(h.replies[0]))
	}
	if len(h.g.Graphics) != 0 {
		t.Errorf("Graphics must be empty after a=T,t=f rejection, got %d", len(h.g.Graphics))
	}
}

func TestParser_APC_KittyStore_EvictsFallback_AllVisible(t *testing.T) {
	h := newAPCHelper(t)
	tmpDir := t.TempDir()

	// Fill store to capacity; mark every entry as visible in Graphics
	// so the inUse check never fires — the fallback path must evict.
	h.p.kittyStore = make(map[uint32]kittyEntry, maxKittyStoreEntries)
	for i := uint32(1); i <= maxKittyStoreEntries; i++ {
		f, err := os.CreateTemp(tmpDir, "kgp-*.png")
		if err != nil {
			t.Fatalf("CreateTemp: %v", err)
		}
		path := f.Name()
		_ = f.Close()
		h.p.kittyStore[i] = kittyEntry{path: path, w: 1, h: 1}
		h.p.g.Graphics = append(h.p.g.Graphics, graphic{Src: path})
	}

	_, b64 := makePNG(t)
	h.feedAPC(fmt.Sprintf("a=t,f=100,i=%d,q=1;", maxKittyStoreEntries+1) + b64)

	if len(h.p.kittyStore) != maxKittyStoreEntries {
		t.Fatalf("store has %d entries after fallback eviction; want %d",
			len(h.p.kittyStore), maxKittyStoreEntries)
	}
	if len(h.p.g.Graphics) != maxKittyStoreEntries-1 {
		t.Errorf("Graphics should have one entry removed by fallback eviction: got %d; want %d",
			len(h.p.g.Graphics), maxKittyStoreEntries-1)
	}
}

// ---------------------------------------------------------------------------
// splitKGPPayload bad parameter handling
// ---------------------------------------------------------------------------

func TestSplitKGP_BadNumericParamsNoPanic(t *testing.T) {
	// Send a KGP payload with non-numeric values for every numeric key.
	// splitKGPPayload must not panic and must leave defaults in place.
	payload := []byte("f=abc,s=NaN,v=,i=99999999999999999999,q=x;AAAA")
	params, b64 := splitKGPPayload(payload)

	// f=abc → format stays at default 32.
	if params.format != 32 {
		t.Errorf("format = %d; want default 32 after bad f=", params.format)
	}
	// s=NaN → widthPx stays 0.
	if params.widthPx != 0 {
		t.Errorf("widthPx = %d; want 0 after bad s=", params.widthPx)
	}
	// v= (empty) → heightPx stays 0 (Atoi("") returns error).
	if params.heightPx != 0 {
		t.Errorf("heightPx = %d; want 0 after empty v=", params.heightPx)
	}
	// i= overflow → imageID stays 0.
	if params.imageID != 0 {
		t.Errorf("imageID = %d; want 0 after overflow i=", params.imageID)
	}
	// q=x → quiet stays 0.
	if params.quiet != 0 {
		t.Errorf("quiet = %d; want 0 after bad q=", params.quiet)
	}
	// Base64 portion should be "AAAA".
	if string(b64) != "AAAA" {
		t.Errorf("b64 = %q; want AAAA", b64)
	}
}

func TestSplitKGP_AllValidNumericParams(t *testing.T) {
	payload := []byte("f=100,s=640,v=480,i=42,q=1;AAAA")
	params, _ := splitKGPPayload(payload)

	if params.format != 100 {
		t.Errorf("format = %d; want 100", params.format)
	}
	if params.widthPx != 640 {
		t.Errorf("widthPx = %d; want 640", params.widthPx)
	}
	if params.heightPx != 480 {
		t.Errorf("heightPx = %d; want 480", params.heightPx)
	}
	if params.imageID != 42 {
		t.Errorf("imageID = %d; want 42", params.imageID)
	}
	if params.quiet != 1 {
		t.Errorf("quiet = %d; want 1", params.quiet)
	}
}

// --- Chunked transmission: control data lives on the opening chunk only ---

// Per the KGP spec a chunked transfer carries f=/s=/v=/a= on the first chunk;
// continuation chunks carry only m= and payload. Re-parsing each chunk in
// isolation made the finalising m=0 chunk decode with the protocol defaults
// (f=32, s=0, v=0), which silently dropped every chunked raw-format image —
// exactly what yazi sends when it uses the Kitty adapter.
func TestParser_APC_KittyChunked_RawKeepsOpeningParams(t *testing.T) {
	h := newAPCHelper(t)
	// 4×2 RGB image = 24 raw bytes.
	raw := make([]byte, 4*2*3)
	for i := range raw {
		raw[i] = byte(i)
	}
	full := base64.StdEncoding.EncodeToString(raw)
	mid := len(full) / 2

	h.feedAPC("a=T,f=24,s=4,v=2,m=1;" + full[:mid])
	h.feedAPC("m=0;" + full[mid:]) // continuation: no f=, s=, v=, a=
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1 (opening f=/s=/v= must carry over)",
			len(h.g.Graphics))
	}
	if got := h.g.Graphics[0].WidthPx; got != 4 {
		t.Errorf("image width = %d; want 4", got)
	}
}

// chafa opens a chunked transfer with a *control-only* chunk — no ';' and no
// payload at all — then sends payload-only continuations. Recording the
// opening params only once a chunk carried payload therefore threw away
// f=/s=/v=/q=, and the finalising chunk decoded a raw image with width 0:
// every `chafa -f kitty` render came back "EINVAL:unsupported".
func TestParser_APC_KittyChunked_ControlOnlyOpeningChunk(t *testing.T) {
	h := newAPCHelper(t)
	// 4×2 RGB image = 24 raw bytes.
	raw := make([]byte, 4*2*3)
	for i := range raw {
		raw[i] = byte(i)
	}
	full := base64.StdEncoding.EncodeToString(raw)
	mid := len(full) / 2

	h.feedAPC("a=T,f=24,s=4,v=2,m=1,q=2") // control only: no ';', no payload
	h.feedAPC("m=1;" + full[:mid])
	h.feedAPC("m=0;" + full[mid:])
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1 (control-only opener must be kept)",
			len(h.g.Graphics))
	}
	if got := h.g.Graphics[0].WidthPx; got != 4 {
		t.Errorf("image width = %d; want 4", got)
	}
	// q=2 rode in on the opening chunk; continuations never repeat it, so the
	// reply must still be suppressed.
	if len(h.replies) != 0 {
		t.Errorf("got %d replies %q; want none (opening q=2 suppresses all)",
			len(h.replies), h.replies)
	}
}

// A self-contained transmission needs no slot in the pending-chunk table, so
// abandoned chunked transfers filling that table must not swallow it. The
// earlier code returned silently, dropping the image with no reply at all.
func TestParser_APC_KittySingleShot_SurvivesFullPendingTable(t *testing.T) {
	h := newAPCHelper(t)
	h.p.kittyChunks = make(map[uint32]kittyPending, maxKittyPendingChunks)
	for i := range uint32(maxKittyPendingChunks) {
		h.p.kittyChunks[1000+i] = kittyPending{b64: []byte("AAAA")}
	}
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=17,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1 (full pending table must not block "+
			"an unchunked transmission)", len(h.g.Graphics))
	}
	if h.p.kittyStore[17].path == "" {
		t.Fatal("image not stored")
	}
}

// Opening a new chunked transfer with the table full evicts the oldest — and
// that transfer's client gets an error reply rather than waiting forever on a
// transmission that will never be answered.
func TestParser_APC_KittyChunked_FullTableRepliesError(t *testing.T) {
	h := newAPCHelper(t)
	h.p.kittyChunks = make(map[uint32]kittyPending, maxKittyPendingChunks)
	for i := range uint32(maxKittyPendingChunks) {
		h.p.kittyChunks[1000+i] = kittyPending{b64: []byte("AAAA")}
	}
	h.feedAPC("a=T,f=100,i=18,m=1,q=0;AAAA")
	if len(h.replies) != 1 {
		t.Fatalf("got %d replies; want 1 error reply for the evicted transfer", len(h.replies))
	}
	if _, ok := h.p.kittyChunks[18]; !ok {
		t.Fatal("the new transfer was refused; the oldest should have been evicted")
	}
	if !bytes.Contains(h.replies[0], []byte("EINVAL")) {
		t.Fatalf("reply = %q; want an EINVAL error", h.replies[0])
	}
}

// Continuation chunks carry no i= key, so they must be attributed to the
// transmission the opening chunk left open rather than to anonymous id 0.
func TestParser_APC_KittyChunked_ContinuationKeepsID(t *testing.T) {
	h := newAPCHelper(t)
	raw, _ := makePNG(t)
	full := base64.StdEncoding.EncodeToString(raw)
	mid := len(full) / 2

	h.feedAPC("a=t,f=100,i=21,m=1,q=1;" + full[:mid])
	h.feedAPC("m=0,q=1;" + full[mid:])
	if h.p.kittyStore[21].path == "" {
		t.Fatal("chunked image not stored under its opening id")
	}
	if len(h.p.kittyChunks) != 0 {
		t.Fatalf("%d pending chunk entries left behind", len(h.p.kittyChunks))
	}
}

// ---------------------------------------------------------------------------
// Unicode placeholder placement (U=1)
// ---------------------------------------------------------------------------

// U=1 creates a virtual placement: nothing on screen, no cells consumed, no
// cursor movement. The image waits for placeholder cells to name it.
func TestParser_APC_KittyVirtualPlacement(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.g.Put('X') // text the placement must not disturb
	h.feedAPC("a=T,f=100,i=7,U=1,c=4,r=2,q=1;" + b64)

	if len(h.g.Graphics) != 0 {
		t.Fatalf("virtual placement added %d screen placements; want 0",
			len(h.g.Graphics))
	}
	v, ok := h.g.virtualImages[7]
	if !ok {
		t.Fatal("no virtual placement recorded for image 7")
	}
	if v.Cols != 4 || v.Rows != 2 {
		t.Errorf("virtual rect = %dx%d; want 4x2", v.Cols, v.Rows)
	}
	if v.Src == "" {
		t.Error("virtual placement has no image file")
	}
	if h.g.CursorR != 0 || h.g.CursorC != 1 {
		t.Errorf("cursor moved to (%d,%d); want (0,1)", h.g.CursorR, h.g.CursorC)
	}
	if got := h.g.Cells[0].Ch; got != 'X' {
		t.Errorf("cell 0 = %q; want 'X' — virtual placement blanked cells", got)
	}
}

// a=p,U=1 turns a previously transmitted image into a virtual placement.
func TestParser_APC_KittyVirtualPlace(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=3,q=1;" + b64)
	h.feedAPC("a=p,i=3,U=1,c=2,r=1,q=1;")

	if len(h.g.Graphics) != 0 {
		t.Fatalf("a=p,U=1 added %d screen placements; want 0", len(h.g.Graphics))
	}
	if _, ok := h.g.virtualImages[3]; !ok {
		t.Fatal("no virtual placement recorded for image 3")
	}
}

// A virtual placement with no i= key can never be addressed by a placeholder
// cell, so it is refused. The refusal is silent: with no id there is no one to
// reply to (see kittyReplyMsg), so the only effect is that nothing is stored.
func TestParser_APC_KittyVirtualWithoutID(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,U=1,c=2,r=2;" + b64)

	if len(h.g.virtualImages) != 0 {
		t.Fatalf("recorded %d virtual placements; want 0", len(h.g.virtualImages))
	}
	if len(h.replies) != 0 {
		t.Fatalf("replies = %q; want none for a command without an id", h.replies)
	}
}

// Omitting c= and r= falls back to the pixel-derived footprint rather than
// producing a zero-sized placement that could never be drawn.
func TestParser_APC_KittyVirtualWithoutRect(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=9,U=1,q=1;" + b64)

	v, ok := h.g.virtualImages[9]
	if !ok {
		t.Fatal("no virtual placement recorded")
	}
	if v.Cols < 1 || v.Rows < 1 {
		t.Fatalf("virtual rect = %dx%d; want at least 1x1", v.Cols, v.Rows)
	}
}

// d=i names one image, so its virtual placement goes with it. d=a means
// "every placement visible on screen" — a virtual placement occupies no
// screen rectangle, so it survives.
func TestParser_APC_KittyDelete_VirtualPlacements(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)

	h.feedAPC("a=T,f=100,i=4,U=1,c=2,r=2,q=1;" + b64)
	h.feedAPC("q=2,a=d,d=a")
	if _, ok := h.g.virtualImages[4]; !ok {
		t.Fatal("d=a deleted a virtual placement; it owns no screen cells")
	}

	h.feedAPC("q=2,a=d,d=i,i=4")
	if _, ok := h.g.virtualImages[4]; ok {
		t.Fatal("d=i did not delete the named image's virtual placement")
	}

	// Uppercase frees the image data, which leaves nothing to draw.
	h.feedAPC("a=T,f=100,i=5,U=1,c=2,r=2,q=1;" + b64)
	h.feedAPC("q=2,a=d,d=A")
	if len(h.g.virtualImages) != 0 {
		t.Fatalf("d=A left %d virtual placements", len(h.g.virtualImages))
	}
}

// Store eviction prefers images nothing is displaying. A virtual placement is
// a display, so its PNG must not be deleted out from under the placeholder
// cells showing it.
func TestParser_APC_KittyStore_VirtualCountsAsInUse(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=1,U=1,c=2,r=2,q=1;" + b64)

	v := h.g.virtualImages[1]
	if !h.g.graphicsUseSrc(v.Src) {
		t.Fatal("graphicsUseSrc does not count a virtual placement as a user")
	}
}

// ---------------------------------------------------------------------------
// Explicit cell footprint (c= / r=) on ordinary placements
// ---------------------------------------------------------------------------

func TestParser_APC_KittyExplicitCellRect(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,c=6,r=3,C=1,q=1;" + b64)

	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1", len(h.g.Graphics))
	}
	if got := h.g.Graphics[0]; got.Cols != 6 || got.Rows != 3 {
		t.Fatalf("footprint = %dx%d; want 6x3", got.Cols, got.Rows)
	}
}

// c= and r= are client-supplied and feed a float64 derivation, so an absurd
// value is clamped at parse time rather than overflowing the conversion back
// to int.
func TestParser_APC_KittyCellRectClamped(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=8,U=1,c=99999999999,r=99999999999,q=1;" + b64)

	v, ok := h.g.virtualImages[8]
	if !ok {
		t.Fatal("no virtual placement recorded")
	}
	if v.Cols > MaxGridDim || v.Rows > MaxGridDim {
		t.Fatalf("footprint = %dx%d; want at most %dx%d",
			v.Cols, v.Rows, MaxGridDim, MaxGridDim)
	}
}

// With only one of c=/r= given the other follows from the aspect ratio, so
// the image is displayed without distortion. Cells are 8x16 here, and the
// image is 32x32 px: 4 columns wide is 32 screen px, so 32 px tall is 2 rows.
func TestParser_APC_KittyCellRectFromAspect(t *testing.T) {
	h := newAPCHelper(t)
	b64 := makeSquarePNGBase64(t, 32)
	h.feedAPC("a=T,f=100,c=4,C=1,q=1;" + b64)

	if len(h.g.Graphics) != 1 {
		t.Fatalf("got %d graphics; want 1", len(h.g.Graphics))
	}
	if got := h.g.Graphics[0]; got.Cols != 4 || got.Rows != 2 {
		t.Fatalf("footprint = %dx%d; want 4x2", got.Cols, got.Rows)
	}
}

// Re-transmitting an id replaces its store entry. The PNG the old entry owned
// must go with it: a client that animates by re-sending one id would otherwise
// leave one file per frame in the graphics directory, bounded by disk rather
// than by maxKittyStoreEntries.
func TestParser_APC_KittyRetransmit_RemovesOldFile(t *testing.T) {
	h := newAPCHelper(t)
	// Two *different* pictures: encodePNGFile names a file after its content,
	// so re-sending identical bytes reuses the file and leaks nothing.
	first64 := makeSquarePNGBase64(t, 2)
	second64 := makeSquarePNGBase64(t, 3)

	h.feedAPC("a=t,f=100,i=7,q=1;" + first64)
	first := h.p.kittyStore[7].path
	if first == "" {
		t.Fatal("first transmission stored no path")
	}

	h.feedAPC("a=t,f=100,i=7,q=1;" + second64)
	second := h.p.kittyStore[7].path
	if second == "" || second == first {
		t.Fatalf("second transmission path = %q; want a new file (first %q)", second, first)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("old PNG %q still on disk after re-transmit (stat err %v)", first, err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Errorf("new PNG %q missing: %v", second, err)
	}
	if len(h.p.kittyStore) != 1 {
		t.Errorf("store has %d entries; want 1", len(h.p.kittyStore))
	}
}

// Replacing an existing id does not grow the store, so it must not evict a
// bystander the way a genuinely new id does.
func TestParser_APC_KittyRetransmit_AtCapacityEvictsNothing(t *testing.T) {
	h := newAPCHelper(t)
	h.p.kittyStore = make(map[uint32]kittyEntry, maxKittyStoreEntries)
	for i := uint32(1); i <= maxKittyStoreEntries; i++ {
		h.p.kittyStore[i] = kittyEntry{}
	}
	_, b64 := makePNG(t)

	h.feedAPC("a=t,f=100,i=1,q=1;" + b64)

	if len(h.p.kittyStore) != maxKittyStoreEntries {
		t.Fatalf("store has %d entries after replacing an existing id; want %d",
			len(h.p.kittyStore), maxKittyStoreEntries)
	}
	for i := uint32(2); i <= maxKittyStoreEntries; i++ {
		if _, ok := h.p.kittyStore[i]; !ok {
			t.Fatalf("replacing id 1 evicted id %d", i)
		}
	}
}

// A full pending table evicts the oldest transfer rather than refusing the new
// one. Nothing expires a pending entry, so refusing would let a stream that
// opens transfers and never finalises them deny every later image for the life
// of the pane.
func TestParser_APC_KittyChunked_PendingCapEvictsOldest(t *testing.T) {
	h := newAPCHelper(t)
	for i := 1; i <= maxKittyPendingChunks; i++ {
		h.feedAPC(fmt.Sprintf("a=T,f=100,i=%d,m=1;AAAA", i))
	}
	newID := maxKittyPendingChunks + 1
	h.feedAPC(fmt.Sprintf("a=T,f=100,i=%d,m=1;BBBB", newID))

	if len(h.p.kittyChunks) != maxKittyPendingChunks {
		t.Fatalf("kittyChunks = %d; want %d", len(h.p.kittyChunks), maxKittyPendingChunks)
	}
	if _, ok := h.p.kittyChunks[uint32(newID)]; !ok {
		t.Errorf("new transfer %d refused; the oldest should have been evicted instead", newID)
	}
	if _, ok := h.p.kittyChunks[1]; ok {
		t.Errorf("oldest transfer 1 survived; eviction took some other entry")
	}
}

// RIS is the only recovery a user has. Without it an abandoned transfer keeps
// its slot and its buffered base64 for the life of the pane.
func TestParser_APC_RIS_ClearsPendingTransfers(t *testing.T) {
	h := newAPCHelper(t)
	for i := 1; i <= 4; i++ {
		h.feedAPC(fmt.Sprintf("a=T,f=100,i=%d,m=1;AAAA", i))
	}
	if h.p.kittyPendingBytes == 0 {
		t.Fatal("no bytes buffered; the test would prove nothing")
	}
	h.feed("\x1bc")
	if len(h.p.kittyChunks) != 0 || h.p.kittyPendingBytes != 0 {
		t.Fatalf("after RIS: %d pending chunks, %d bytes; want 0, 0",
			len(h.p.kittyChunks), h.p.kittyPendingBytes)
	}
	if h.p.kittyOpenID != 0 || h.p.kittyOpenDropped {
		t.Fatalf("after RIS: openID=%d dropped=%v; want 0, false",
			h.p.kittyOpenID, h.p.kittyOpenDropped)
	}
}

// RIS clears images, which includes the off-screen store and the files it owns.
func TestParser_APC_RIS_DropsStoreAndFiles(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=3,q=1;" + b64)
	path := h.p.kittyStore[3].path
	if path == "" {
		t.Fatal("transmission stored no path")
	}
	h.feed("\x1bc")
	if len(h.p.kittyStore) != 0 {
		t.Errorf("store kept %d entries after RIS", len(h.p.kittyStore))
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("PNG %q still on disk after RIS (stat err %v)", path, err)
	}
}

// Re-transmitting an image id updates the picture its existing placements
// draw. Only a fresh a=p creates a virtual placement, so deleting it here
// would blank the placeholder cells for the life of the pane.
func TestParser_APC_KittyRetransmitKeepsVirtualPlacement(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=9,U=1,c=4,r=2,q=1;" + b64)

	old := h.p.kittyStore[9].path
	if old == "" || h.g.virtualImages[9].Src != old {
		t.Fatalf("setup: store=%q virtual=%q", old, h.g.virtualImages[9].Src)
	}

	// Same id, different picture — a new content-addressed file.
	h.feedAPC("a=t,f=100,i=9,q=1;" + makeSquarePNGBase64(t, 2))

	v, ok := h.g.virtualImages[9]
	if !ok {
		t.Fatal("re-transmission deleted the virtual placement")
	}
	newPath := h.p.kittyStore[9].path
	if newPath == old {
		t.Fatal("setup: second transmission reused the first file")
	}
	if v.Src != newPath {
		t.Errorf("virtual Src = %q; want the new file %q", v.Src, newPath)
	}
	if v.Cols != 4 || v.Rows != 2 {
		t.Errorf("placement rect = %dx%d; want the client's 4x2", v.Cols, v.Rows)
	}
	if v.WidthPx != 2 || v.HeightPx != 2 {
		t.Errorf("source size = %dx%d; want the new image's 2x2",
			v.WidthPx, v.HeightPx)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old file still on disk: %v", err)
	}
}

// The same rule for an on-screen placement: it keeps its rectangle and draws
// the new file rather than disappearing.
func TestParser_APC_KittyRetransmitKeepsScreenPlacement(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=11,c=3,r=2,q=1;" + b64)

	if len(h.g.Graphics) != 1 {
		t.Fatalf("setup: %d placements; want 1", len(h.g.Graphics))
	}
	old := h.p.kittyStore[11].path

	h.feedAPC("a=t,f=100,i=11,q=1;" + makeSquarePNGBase64(t, 2))

	if len(h.g.Graphics) != 1 {
		t.Fatalf("re-transmission left %d placements; want 1", len(h.g.Graphics))
	}
	if got := h.g.Graphics[0].Src; got != h.p.kittyStore[11].path {
		t.Errorf("placement Src = %q; want the new file %q",
			got, h.p.kittyStore[11].path)
	}
	if got := h.g.Graphics[0].Cols; got != 3 {
		t.Errorf("placement lost its footprint: cols = %d; want 3", got)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old file still on disk: %v", err)
	}
}

// An opener refused for its dimensions must not evict a pending transfer: it
// never takes a slot, so it must not cost a bystander one. A stream of such
// openers would otherwise kill one legitimate in-flight transmission apiece.
func TestParser_APC_KittyRefusedOpenerEvictsNothing(t *testing.T) {
	h := newAPCHelper(t)

	// Fill the pending table with open (m=1) streams.
	for i := 1; i <= maxKittyPendingChunks; i++ {
		h.feedAPC(fmt.Sprintf("a=T,f=100,i=%d,m=1;AAAA", i))
	}
	if len(h.p.kittyChunks) != maxKittyPendingChunks {
		t.Fatalf("setup: kittyChunks = %d; want %d",
			len(h.p.kittyChunks), maxKittyPendingChunks)
	}

	// A raw opener whose stated size is over the decode ceiling: refused.
	h.feedAPC(fmt.Sprintf("a=T,f=32,s=%d,v=%d,i=9999,m=1;AAAA",
		maxSixelWidth+1, maxSixelHeight+1))

	if _, ok := h.p.kittyChunks[9999]; ok {
		t.Error("refused opener took a pending slot")
	}
	if len(h.p.kittyChunks) != maxKittyPendingChunks {
		t.Fatalf("kittyChunks = %d after a refused opener; want %d untouched",
			len(h.p.kittyChunks), maxKittyPendingChunks)
	}
	if _, ok := h.p.kittyChunks[1]; !ok {
		t.Error("refused opener evicted the oldest pending transfer")
	}
}

// d=I,i= frees one id's data. encodePNGFile is content-addressed, so a second
// id holding the same picture shares the file and must keep it — a bare
// os.Remove there leaves the survivor pointing at a dead path.
func TestParser_APC_KittyDeleteIDKeepsSharedFile(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=t,f=100,i=1,q=1;" + b64)
	h.feedAPC("a=t,f=100,i=2,q=1;" + b64)

	shared := h.p.kittyStore[1].path
	if shared == "" || h.p.kittyStore[2].path != shared {
		t.Fatalf("setup: identical images did not share a file (%q vs %q)",
			shared, h.p.kittyStore[2].path)
	}

	h.feedAPC("a=d,d=I,i=1,q=1;")

	if _, ok := h.p.kittyStore[1]; ok {
		t.Error("d=I left image 1 in the store")
	}
	if _, ok := h.p.kittyStore[2]; !ok {
		t.Fatal("d=I,i=1 removed image 2 from the store")
	}
	if _, err := os.Stat(shared); err != nil {
		t.Errorf("file image 2 still owns was removed: %v", err)
	}

	// The last owner going takes the file with it.
	h.feedAPC("a=d,d=I,i=2,q=1;")
	if _, err := os.Stat(shared); !os.IsNotExist(err) {
		t.Errorf("file survived its last owner: %v", err)
	}
}

// d=A frees every image's data. Placements parked by the alt screen draw
// those files too, so they must go with them — otherwise ExitAlt restores
// placements pointing at removed PNGs.
func TestParser_APC_KittyDeleteAllDropsParkedPlacements(t *testing.T) {
	h := newAPCHelper(t)
	_, b64 := makePNG(t)
	h.feedAPC("a=T,f=100,i=5,c=2,r=1,q=1;" + b64)
	if len(h.g.Graphics) != 1 {
		t.Fatalf("setup: %d placements; want 1", len(h.g.Graphics))
	}

	h.g.EnterAlt() // parks the main-screen placement in mainSaved
	h.feedAPC("a=d,d=A,q=1;")

	if n := len(h.g.mainSaved.graphics); n != 0 {
		t.Errorf("d=A left %d parked placements pointing at removed files", n)
	}
	h.g.ExitAlt()
	if n := len(h.g.Graphics); n != 0 {
		t.Errorf("ExitAlt restored %d placements after d=A; want 0", n)
	}
}

// makeColorPNG encodes a w x h PNG filled with one gray level, so frames of the same
// size still differ in content (and so in their content-hash file name).
func makeColorPNG(t *testing.T, w, h int, level byte) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = level, level, level, 0xFF
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// feedTimgFrames plays n frames the way timg's Kitty canvas animates a video: each
// frame after the first moves the cursor up over the last one, then sends an a=T
// PNG with q=2 whose image id flips between two values, then a newline.
func feedTimgFrames(t *testing.T, h *apcHelper, n int) {
	t.Helper()
	// 16x32 px on 8x16 cells is a 2x2-cell frame. timg moves up by the frame's row
	// count: kitty leaves the cursor on the frame's last row, and the newline takes it
	// one row below, so 2 rows up is the frame's first row again.
	for i := range n {
		if i > 0 {
			h.feed("\x1b[2A")
		}
		b64 := base64.StdEncoding.EncodeToString(makeColorPNG(t, 16, 32, byte(i*10)))
		h.feedAPC(fmt.Sprintf("a=T,i=%d,q=2,f=100;%s", 100+i%2, b64))
		h.feed("\r\n") // timg writes "\n"; the pty's ONLCR delivers CR LF
	}
}

// A client that animates by re-sending a=T at the same place (timg) must not pile up
// one placement per frame: each frame would stay in g.Graphics and be drawn again
// every frame, under the newer ones, until maxGraphics evicts it.
func TestParser_APC_KittyAnimationReplacesSameIDPlacement(t *testing.T) {
	h := newAPCHelper(t)
	feedTimgFrames(t, h, 10)

	if n := len(h.g.Graphics); n != 2 {
		t.Fatalf("got %d placements after 10 frames on one rectangle; want 2 (one per id)", n)
	}
	// The newest frame (frame 9, id 101) must be the last one drawn, so it is on top.
	last := h.g.Graphics[len(h.g.Graphics)-1]
	if last.ID != 101 {
		t.Errorf("top placement has id %d; want 101 (the newest frame)", last.ID)
	}
	if last.Src != h.p.kittyStore[101].path {
		t.Errorf("top placement draws %q; want the newest transmission %q",
			last.Src, h.p.kittyStore[101].path)
	}
}

// Replacement is only for the same id on the same rectangle. A second picture of the
// same id somewhere else is a separate placement, and Kitty keeps both.
func TestParser_APC_KittySameIDOtherRectKept(t *testing.T) {
	h := newAPCHelper(t)
	b64 := base64.StdEncoding.EncodeToString(makeColorPNG(t, 16, 32, 0x40))
	h.feedAPC("a=T,i=7,q=2,f=100;" + b64) // rows 0-1, cursor ends on row 2
	h.feedAPC("a=T,i=7,q=2,f=100;" + b64) // rows 2-3
	if n := len(h.g.Graphics); n != 2 {
		t.Fatalf("got %d placements; want 2 (same id, different rows)", n)
	}
}

// Anonymous images (no i=) have no identity to replace by; each one is kept.
func TestParser_APC_KittyAnonymousSameRectKept(t *testing.T) {
	h := newAPCHelper(t)
	for i := range 3 {
		b64 := base64.StdEncoding.EncodeToString(makeColorPNG(t, 16, 32, byte(i*40)))
		h.feedAPC("a=T,C=1,q=2,f=100;" + b64)
	}
	if n := len(h.g.Graphics); n != 3 {
		t.Fatalf("got %d placements; want 3 anonymous ones", n)
	}
}

// With q=2 nobody reads a reply, so the client's PNG is written as it came instead
// of being decoded and encoded again (three PNG codecs per frame for a video).
func TestParser_APC_KittyQuietPNGPassThrough(t *testing.T) {
	h := newAPCHelper(t)
	// Encoded with no compression, so a re-encode (default compression) would give
	// different bytes and the test can tell the two paths apart.
	img := image.NewNRGBA(image.Rect(0, 0, 16, 32))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	h.feedAPC("a=T,i=3,q=2,f=100;" + base64.StdEncoding.EncodeToString(raw))

	e, ok := h.p.kittyStore[3]
	if !ok {
		t.Fatal("image not stored")
	}
	if e.w != 16 || e.h != 32 {
		t.Errorf("stored size %dx%d; want 16x32", e.w, e.h)
	}
	got, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Error("q=2 PNG was re-encoded; want the client's bytes written as they came")
	}
	if n := len(h.g.Graphics); n != 1 {
		t.Errorf("got %d placements; want 1", n)
	}
}

// The pass-through still reads the PNG header: one that is not a PNG, or too large
// to draw, is refused before anything is written or placed.
func TestParser_APC_KittyQuietPNGHeaderChecked(t *testing.T) {
	h := newAPCHelper(t)
	h.feedAPC("a=T,i=3,q=2,f=100;" + base64.StdEncoding.EncodeToString([]byte("not a png")))
	big := makeColorPNG(t, maxSixelWidth+1, 1, 0)
	h.feedAPC("a=T,i=4,q=2,f=100;" + base64.StdEncoding.EncodeToString(big))
	if n := len(h.g.Graphics); n != 0 {
		t.Errorf("got %d placements; want 0", n)
	}
	if len(h.p.kittyStore) != 0 {
		t.Errorf("stored %d images; want 0", len(h.p.kittyStore))
	}
	entries, _ := os.ReadDir(h.dir)
	if len(entries) != 0 {
		t.Errorf("graphics dir holds %d files; want 0", len(entries))
	}
}

// A q=2 PNG that is cut off after its header must not replace the image already
// stored under its id. Kitty keeps the old image when a transmission fails; a stored
// file that cannot be decoded would draw nothing.
func TestParser_APC_KittyQuietTruncatedPNGKeepsStoredImage(t *testing.T) {
	h := newAPCHelper(t)
	good := makeColorPNG(t, 16, 32, 0x80)
	h.feedAPC("a=t,i=3,q=2,f=100;" + base64.StdEncoding.EncodeToString(good))
	before, ok := h.p.kittyStore[3]
	if !ok {
		t.Fatal("first image not stored")
	}

	other := makeColorPNG(t, 16, 32, 0x20)
	for _, cut := range [][]byte{
		other[:33],            // signature + IHDR only
		other[:len(other)-12], // IEND missing
		other[:len(other)-20], // last IDAT cut short
	} {
		h.feedAPC("a=t,i=3,q=2,f=100;" + base64.StdEncoding.EncodeToString(cut))
		if got := h.p.kittyStore[3]; got.path != before.path {
			t.Errorf("truncated PNG (%d bytes) replaced the stored image: %q, want %q",
				len(cut), got.path, before.path)
		}
	}
}

// pngChunksComplete accepts a whole PNG and refuses one with a bad CRC, a chunk that
// runs past the end, no IDAT, or no IEND.
func TestPNGChunksComplete(t *testing.T) {
	good := makeColorPNG(t, 4, 4, 0x10)
	if !pngChunksComplete(good) {
		t.Fatal("whole PNG refused")
	}
	badCRC := bytes.Clone(good)
	badCRC[len(badCRC)-13] ^= 0xFF // last byte of the CRC before IEND
	noIDAT := append(bytes.Clone(good[:33]), good[len(good)-12:]...)
	for name, b := range map[string][]byte{
		"empty":     nil,
		"signature": good[:8],
		"header":    good[:33],
		"no IEND":   good[:len(good)-12],
		"bad CRC":   badCRC,
		"no IDAT":   noIDAT,
	} {
		if pngChunksComplete(b) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Kitty makes a new placement for each a=p that names no placement id, even at the
// same rectangle, so two placements of a semi-transparent image draw darker than
// one. Only a re-transmission (a=T) replaces the older placement.
func TestParser_APC_KittyRepeatedPlaceKept(t *testing.T) {
	h := newAPCHelper(t)
	b64 := base64.StdEncoding.EncodeToString(makeColorPNG(t, 16, 32, 0x40))
	h.feedAPC("a=t,i=7,q=2,f=100;" + b64)
	h.feedAPC("a=p,i=7,C=1,q=2")
	h.feedAPC("a=p,i=7,C=1,q=2")
	if n := len(h.g.Graphics); n != 2 {
		t.Fatalf("got %d placements after two a=p at one rectangle; want 2", n)
	}
}

// A client that asked for replies still gets an error for a PNG whose header is good
// but whose body is corrupt, so q=0/1 keep the full decode.
func TestParser_APC_KittyCorruptPNGBodyRepliesError(t *testing.T) {
	h := newAPCHelper(t)
	raw := makeColorPNG(t, 16, 32, 0x80)
	// Keep the IHDR chunk (8-byte signature + 25-byte IHDR) and cut the rest.
	cut := raw[:33]
	h.feedAPC("a=T,i=3,q=0,f=100;" + base64.StdEncoding.EncodeToString(cut))
	if len(h.replies) != 1 || !strings.Contains(string(h.replies[0]), "EINVAL") {
		t.Fatalf("replies = %q; want one EINVAL", h.replies)
	}
	if n := len(h.g.Graphics); n != 0 {
		t.Errorf("got %d placements; want 0", n)
	}
}

// After a placement the cursor goes where kitty puts it (graphics.c handle_put_command,
// screen.c screen_handle_graphics_command): right by the image's column count, down by
// its row count minus one, wrapping to the next line's first column when that passes
// the right edge. timg depends on this: it sends ESC[<rows>A + image + "\n" per frame,
// which comes back to the same row only with this policy. Moving down one row per image
// row instead made each video frame land one row lower and scroll the screen.
func TestParser_APC_KittyCursorAfterPlacement(t *testing.T) {
	tests := []struct {
		name           string
		wPx, hPx       int // 8x16 px cells
		startC         int
		wantR, wantC   int
		wantPlacements int
	}{
		{"narrow image ends right of it on its last row", 16, 32, 0, 1, 2, 1},
		{"one cell", 8, 16, 3, 0, 4, 1},
		{"reaching the right edge wraps to the next line", 80 * 8, 32, 0, 2, 0, 1},
		{"truncated at the right edge wraps too", 16, 16, 79, 1, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newAPCHelper(t)
			h.g.MoveCursor(0, tt.startC)
			b64 := base64.StdEncoding.EncodeToString(makeColorPNG(t, tt.wPx, tt.hPx, 0x80))
			h.feedAPC("a=T,f=100,q=2;" + b64)
			if n := len(h.g.Graphics); n != tt.wantPlacements {
				t.Fatalf("got %d placements; want %d", n, tt.wantPlacements)
			}
			if h.g.CursorR != tt.wantR || h.g.CursorC != tt.wantC {
				t.Errorf("cursor at (%d,%d); want (%d,%d)",
					h.g.CursorR, h.g.CursorC, tt.wantR, tt.wantC)
			}
		})
	}
}

// timg's frames are narrower than the screen. Played in a pane with scrollback at the
// bottom of the screen, every frame must land on the same rows, so the screen does not
// scroll and each id keeps one placement.
func TestParser_APC_KittyTimgFramesStayInPlace(t *testing.T) {
	h := newAPCHelper(t)
	h.g.ScrollbackCap = 100       // a real pane keeps history
	h.g.MoveCursor(h.g.Rows-3, 0) // the frame (2 rows) + timg's newline just fit
	sb := h.g.Scrollback.Len()
	feedTimgFrames(t, h, 10)
	if got := h.g.Scrollback.Len(); got != sb {
		t.Errorf("scrollback grew by %d rows; frames should not scroll the screen", got-sb)
	}
	if n := len(h.g.Graphics); n != 2 {
		t.Fatalf("got %d placements; want 2", n)
	}
	if a, b := h.g.Graphics[0].OriginR, h.g.Graphics[1].OriginR; a != b {
		t.Errorf("frames at content rows %d and %d; want one row", a, b)
	}
}

// A chunked transfer leaves its buffers for the next one, so a stream of images (a
// video) does not grow two new buffers per image; a buffer past maxKittySpareBytes is
// not kept.
func TestParser_APC_KittyChunkBuffersReused(t *testing.T) {
	h := newAPCHelper(t)
	full := base64.StdEncoding.EncodeToString(makeColorPNG(t, 16, 32, 0x80))
	mid := len(full) / 2
	send := func() {
		h.feedAPC("a=T,i=1,q=2,f=100,C=1,m=1;" + full[:mid])
		h.feedAPC("m=0;" + full[mid:])
	}
	send()
	if cap(h.p.kittyB64Spare) == 0 || cap(h.p.kittyRawSpare) == 0 {
		t.Fatal("finished transfer left no spare buffers")
	}
	// Same backing arrays before and after the next transfer means they were reused.
	b64 := &h.p.kittyB64Spare[:1][0]
	raw := &h.p.kittyRawSpare[:1][0]
	send()
	if &h.p.kittyB64Spare[:1][0] != b64 || &h.p.kittyRawSpare[:1][0] != raw {
		t.Fatal("next transfer did not reuse the spare buffers")
	}

	if got := keepKittySpare(make([]byte, 0, maxKittySpareBytes+1)); got != nil {
		t.Errorf("kept a %d-byte spare; want nil past maxKittySpareBytes", cap(got))
	}
}
