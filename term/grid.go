package term

import (
	"sync"
	"time"

	"github.com/rivo/uniseg"
)

// contentPos is a stable content-row coordinate, independent of ViewOffset.
// Rows 0..len(Scrollback)-1 index scrollback oldest-first;
// rows len(Scrollback)..len(Scrollback)+Rows-1 index the live grid.
type contentPos struct{ Row, Col int }

// searchMatch pairs a content position with the column-span of the match.
// Len is in rune columns (not bytes), matching the cell column space.
type searchMatch struct {
	contentPos
	Len int
}

// runeWidth returns the display width of r in cells: 0 (drop / combining),
// 1 (normal), or 2 (east-asian wide, emoji). ASCII fast-paths to 1
// without entering uniseg. Non-ASCII costs one small allocation for the
// uniseg call — uniseg takes a string, and borrowing a stack buffer via
// unsafe still escapes it to the heap, so the plain conversion is kept.
func runeWidth(r rune) int {
	if r < 0x80 {
		if r < 0x20 {
			return 0
		}
		return 1
	}
	w := uniseg.StringWidth(string(r))
	switch {
	case w <= 0:
		// uniseg zero-widths emoji skin-tone modifiers (they are
		// Grapheme_Extend), but wcwidth renders a standalone one as wide.
		// Match wcwidth; genuine combining marks (uniseg 0, not an emoji
		// modifier) stay 0.
		if isEmojiModifier(r) {
			return 2
		}
		return 0
	case w >= 2:
		return 2
	}
	// uniseg reports width 1, but its width data is frozen at Unicode 15.0.0.
	// Consult the current East Asian Width table (eawWide) so codepoints
	// reclassified Wide in a later release match the wcwidth model. This only
	// ever upgrades 1 -> 2; the zero-width and existing-wide cases are settled
	// above and left to uniseg.
	if eawWide(r) {
		return 2
	}
	return 1
}

//go:generate go run gen_eaw.go
//go:generate go run gen_kgpdiacritics.go

// eawWide reports whether r should occupy two cells under the current Unicode
// East Asian Width data (Wide or Fullwidth) — the up-to-date override on
// uniseg's Unicode-15.0.0 width decision. eawWideRanges is generated from
// term/ucd/EastAsianWidth.txt by gen_eaw.go. Regional indicators
// (U+1F1E6..1F1FF) are East_Asian_Width Neutral, but wcwidth — the model
// ucs-detect measures against — renders a lone one as wide, so they are
// special-cased here. A regional-indicator *pair* forms a single grapheme
// cluster uniseg already widths at 2, so this only affects a solitary one.
func eawWide(r rune) bool {
	if r >= 0x1F1E6 && r <= 0x1F1FF {
		return true
	}
	// Binary search over the sorted, non-overlapping ranges.
	lo, hi := 0, len(eawWideRanges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		switch {
		case r < eawWideRanges[mid].lo:
			hi = mid
		case r > eawWideRanges[mid].hi:
			lo = mid + 1
		default:
			return true
		}
	}
	return false
}

// isEmojiModifier reports whether r is an emoji skin-tone modifier
// (Emoji_Modifier, U+1F3FB..1F3FF). uniseg zero-widths these (Grapheme_Extend),
// but wcwidth renders a standalone one as wide. Combined with an emoji base
// they form one grapheme cluster whose width comes from the base, so this only
// affects a solitary modifier — see runeWidth and leadingAkshara.
func isEmojiModifier(r rune) bool {
	return r >= 0x1F3FB && r <= 0x1F3FF
}

// cell attribute bits. cell.Attrs is uint16; bits 0..8 are the SGR visual
// attributes, bit 9 is DECSCA protection, bit 10 marks a wide-glyph wrap pad. Widening from uint8 was free —
// the second byte lands in padding cell already carried.
const (
	attrBold uint16 = 1 << iota
	attrUnderline
	attrInverse
	attrDim
	attrItalic
	attrStrikethrough
	attrBlink    // SGR 5/6 — glyph hidden on alternating half-cycles
	attrConceal  // SGR 8 — glyph never drawn (ncurses A_INVIS, password fields)
	attrOverline // SGR 53 — rule along the cell top, cleared by 55

	// attrProtected is DECSCA (CSI Ps " q), not an SGR attribute: SGR 0 must
	// not clear it, and it has no visual effect. Only the selective erases —
	// DECSEL (CSI ? K), DECSED (CSI ? J) and DECSERA (CSI … $ {) — honor it;
	// EL/ED/ECH, scrolling and ordinary overwrites ignore it entirely. Cells
	// blanked by any erase path while DECSCA is on come out protected, since
	// the blank carries CurAttrs (xterm does the same — its ClearCells masks
	// with ATTRIBUTES, which includes PROTECTED).
	attrProtected

	// attrWrapPad marks the blank putCell leaves in the last column when a
	// wide glyph does not fit there and wraps early. The blank is not text:
	// a copy across the soft wrap skips it, so "你好" + wrap + "世界" copies
	// as "你好世界" and not "你好 世界". Like attrProtected it is not visual,
	// and SGR never sets it. Any write to the cell replaces it.
	attrWrapPad

	// attrVisual is every bit a renderer looks at — i.e. Attrs minus
	// protection. Blank-cell fast paths compare against this so a protected
	// space is still recognized as an untouched blank.
	attrVisual = attrProtected - 1
)

// Charset designator bytes used in ESC ( F / ESC ) F sequences.
const (
	charsetASCII      byte = 'B' // ECMA-48 default (US ASCII)
	charsetDECSpecial byte = '0' // DEC Special Graphics line-drawing set
)

// Underline style constants for cell.ULStyle and grid.CurULStyle.
// ulNone means no underline. The others select the decoration shape.
const (
	ulNone   uint8 = 0
	ulSingle uint8 = 1
	ulDouble uint8 = 2
	ulCurly  uint8 = 3
	ulDotted uint8 = 4
	ulDashed uint8 = 5
)

const (
	CursorStyleBlock CursorStyle = iota
	CursorStyleUnderline
	CursorStyleBar
)

// DECSCUSRParam returns the current cursor-style parameter for DECRQSS.
func (g *grid) DECSCUSRParam() int {
	switch g.cursorShape {
	case CursorStyleUnderline:
		if g.CursorBlink {
			return 3
		}
		return 4
	case CursorStyleBar:
		if g.CursorBlink {
			return 5
		}
		return 6
	default:
		if g.CursorBlink {
			return 1
		}
		return 2
	}
}

// MaxGridDim caps each dimension of the cell buffer. Real terminals stay
// well below this; the cap exists so a runaway resize (huge canvas, NaN
// metrics, malicious caller) can't allocate hundreds of megabytes.
const MaxGridDim = 1024

// MaxScrollbackCap bounds ScrollbackCap so a malicious or mistaken
// Cfg.ScrollbackRows can't lead to multi-GB allocations as rows scroll.
// At MaxGridDim cols and ~17 B/cell this is roughly 1.7 GB worst case;
// callers should pick a value far below this.
const MaxScrollbackCap = 100000

// clampScrollback bounds n to [0, MaxScrollbackCap].
func clampScrollback(n int) int {
	if n < 0 {
		return 0
	}
	if n > MaxScrollbackCap {
		return MaxScrollbackCap
	}
	return n
}

// clampDim bounds a row or column count to [1, MaxGridDim].
func clampDim(n int) int {
	if n < 1 {
		return 1
	}
	if n > MaxGridDim {
		return MaxGridDim
	}
	return n
}

// BeginSync starts a synchronized-update block (mode 2026 DECSET or the
// legacy DCS =1s): repaints are suppressed until EndSync or the widget's
// watchdog timeout. A begin while a block is already open is idempotent —
// SyncBegan is NOT refreshed, so an app spamming BSU without ever ending
// cannot extend suppression past one timeout window. Legit frame cycles
// (begin → draw → end) each get a full window because EndSync clears
// SyncActive between frames.
func (g *grid) BeginSync() {
	if !g.SyncActive {
		g.SyncBegan = time.Now()
		g.syncOpenSeq = g.mutSeq
	}
	g.SyncActive = true
}

// EndSync ends a synchronized-update block; the caller's next redraw
// check observes SyncActive == false and flushes accumulated dirty rows.
// SyncFrameReady records that a complete frame is now sitting in the grid
// unpainted, which lets the widget flush it even if the application
// immediately opened the next block (see SyncFrameQuiescent).
func (g *grid) EndSync() {
	g.SyncActive = false
	g.SyncFrameReady = true
}

// SyncFrameQuiescent reports whether the grid currently holds a finished,
// unpainted frame with nothing written on top of it — true when a block
// closed and any block opened since has not touched a cell yet. Painting is
// safe exactly then: once the next frame starts writing, the grid holds a
// half-drawn mix and only EndSync (or the watchdog) may release it.
// Caller holds Mu.
func (g *grid) SyncFrameQuiescent() bool {
	return g.SyncFrameReady && g.mutSeq == g.syncOpenSeq
}

// cell.FG and cell.BG are packed uint32 values. The high byte is the
// encoding tag:
//
//	0x00       — palette index, low byte 0..255 (xterm 256-color table)
//	0x01       — direct RGB,   low 24 bits = R<<16 | G<<8 | B
//	0xFF       — default-color sentinel (defer to defaultFG/defaultBG)
//
// SGR 39/49 reset to defaultColor. Plain palette indices encode as
// their numeric value (paletteColor(1) == 1) so equality comparisons
// against small int literals keep working in tests.
const (
	colorPalette uint32 = 0x00 << 24
	colorRGB     uint32 = 0x01 << 24
	defaultColor uint32 = 0xFF << 24
)

// paletteColor encodes a 256-color palette index.
func paletteColor(i uint8) uint32 { return colorPalette | uint32(i) }

// rgbColor encodes a 24-bit RGB triple.
func rgbColor(r, g, b uint8) uint32 {
	return colorRGB | uint32(r)<<16 | uint32(g)<<8 | uint32(b)
}

// cell is one terminal grid cell.
//
// Width encodes east-asian wide / emoji handling:
//
//	1 — normal single-cell glyph (default, including ASCII space)
//	2 — wide head; the cell at column+1 is its right-half continuation
//	0 — continuation cell (right half of a width-2 char to the left).
//	    Ch == 0 in this state; the renderer skips it.
//
// ULColor uses the same packed uint32 encoding as FG/BG. defaultColor
// means "use the cell's foreground color." ULStyle selects the decoration
// shape; 0 (ulNone) means no underline regardless of ULColor.
//
// clusterID handles multi-codepoint grapheme clusters (combining marks,
// ZWJ emoji, flags, variation selectors). 0 means the cell is a single
// rune in Ch (the overwhelmingly common case, no sidecar lookup). Non-zero
// indexes grid.clusters for the full cluster string; Ch still holds the
// base (first) rune so width/RTL/geometry checks stay allocation-free.
type cell struct {
	Ch        rune
	FG        uint32 // packed Color (palette index, RGB, or defaultColor)
	BG        uint32
	ULColor   uint32 // packed underline color; defaultColor = use FG
	Attrs     uint16
	Width     uint8
	ULStyle   uint8  // ulNone..ulDashed
	LinkID    uint16 // 0 = no link; non-zero indexes grid.links
	clusterID uint16 // 0 = single rune (Ch); non-zero indexes grid.clusters
}

func defaultCell() cell {
	return cell{Ch: ' ', FG: defaultColor, BG: defaultColor, ULColor: defaultColor, Width: 1}
}

// blankCell returns a space-filled cell carrying the supplied SGR
// state. Used by erase / insert / scroll paths that need to clear
// runs to the *current* attributes (so e.g. an Erase under inverse
// fills with inverse background). Blank cells never carry underline
// decoration (invisible on spaces; ULStyle=0 signals that).
func blankCell(fg, bg uint32, attrs uint16) cell {
	return cell{Ch: ' ', FG: fg, BG: bg, ULColor: defaultColor, Attrs: attrs, Width: 1}
}

// continuation returns a copy of c with Ch cleared and Width zeroed,
// preserving all visual attributes. Used when appending the trailing
// cell of a wide (Width==2) character.
func (c cell) continuation() cell {
	c.Ch = 0
	c.Width = 0
	c.clusterID = 0
	return c
}

const (
	markPromptStart  markKind = iota // OSC 133;A — beginning of prompt
	markCommandStart                 // OSC 133;B — start of user input
	markOutputStart                  // OSC 133;C — command submitted, output begins
	markCommandEnd                   // OSC 133;D — command finished (optional exit code)
)

// maxMarks caps the mark ring to avoid unbounded growth in very long sessions.
const maxMarks = 10000

// maxClusters caps the grapheme-cluster intern pool. clusterID is uint16, so
// 65535 distinct multi-codepoint clusters is the hard ceiling; once full, new
// clusters degrade to their base rune (width preserved, combining marks lost).
const maxClusters = 1<<16 - 1

// grid is a fixed-size character grid. All public methods are safe for
// concurrent callers via Mu; the parser writes under Mu, OnDraw reads
// under Mu.
type grid struct {
	links   map[uint16]string
	linkIDs map[string]uint16

	// Cwd is the most recent value reported via OSC 7 (e.g.
	// "file://host/path"). Embedders read it through Term.Cwd().
	// Empty until the shell emits an OSC 7.
	Cwd string

	// Cells is the screen's own cell slab, len = Rows*Cols. It is neither
	// row-major nor complete: screen row r is slots[rowMap[r]], which may be any
	// piece of Cells or a row that came over from the scrollback ring. Read and
	// write rows through row(r). Only a freshly allocated slab (newGrid,
	// EnterAlt) may be indexed flat.
	Cells []cell

	// Screen row r lives in slots[rowMap[r]]. Two levels, because the two hot
	// operations want different things:
	//   - Scrolls, IL and DL rotate rowMap. It holds plain int32s, so the rotation
	//     is a memmove with no GC write barriers. (Rotating the []cell headers
	//     directly cost +10 ns per scroll.) A line feed on a 50x200 screen used to
	//     memmove ~240 KB of cells.
	//   - A row scrolling into history is handed to the ring by reference in
	//     exchange for the ring's spare row (scrollbackRing.PushSwap). That
	//     rewrites one slots entry.
	// Code that needs row-major cells (reflow) goes through flatScreen.
	slots  [][]cell
	rowMap []int32
	// rowTmp is scratch for rotateRowsUp/Down, len Rows, so a scroll never
	// allocates.
	rowTmp []int32
	// rowsBorrowed is true once slots may hold storage carved from the ring's
	// slab. sbGen is the ring generation those rows were taken under. When the
	// ring reuses or drops its slab its gen moves on, and borrowed rows are
	// copied to a slab of our own before the next swap — see scrollUpRegion.
	rowsBorrowed bool
	sbGen        uint32

	// RowWrapped[r] is true when row r ended with an autowrap (the cursor
	// reached the right margin and wrapped onto row r+1). During Resize,
	// runs of wrapped rows are joined into a logical line and re-wrapped
	// at the new width. Reset to false whenever a row is filled with blank
	// cells (erase, insert, scroll).
	RowWrapped []bool // len = Rows, parallel to live cell buffer

	// Dirty[r] is set whenever row r has a cell-level mutation since the
	// last render. The widget's readLoop reads this (under Mu) to decide
	// whether to bump drawVersion; onDraw calls ClearDirty at the start
	// of each render cycle. dirtyCount tracks how many rows are dirty,
	// letting HasDirtyRows avoid a linear scan. Allocation mirrors
	// RowWrapped: len = Rows.
	Dirty []bool

	// Marks records OSC 133 semantic shell-integration boundaries in
	// content-row coordinates (same space as contentPos). Appended by
	// AddMark; adjusted by scrollback trim and Resize; capped at maxMarks.
	Marks []mark

	// marksVer is bumped on every Marks mutation. It is the cache key for
	// failRows below, so the draw path never rescans the mark stream.
	marksVer uint64

	// failRows caches the prompt rows of failed commands, oldest first, as
	// derived by failureRows(). failRowsValid distinguishes "never built"
	// from "built and legitimately empty at version 0".
	failRows      []int
	failRowsVer   uint64
	failRowsValid bool

	// resizeTrack lets the widget ride extra content rows through the same
	// reflow re-map Resize applies to marks, selection and graphics. Copy
	// mode's cursor and anchor live in the widget, so the grid cannot
	// collect them itself. Set it immediately before Resize; Resize rewrites
	// the entries in place (-1 for a row the re-wrap discarded) and the
	// caller clears it afterwards.
	resizeTrack []int

	kittyFlagStack []uint32

	// Graphics holds decoded images (Phase 32) belonging to the *active*
	// screen. Origin is in content coordinates so images travel through
	// scrollback alongside the text near them. Capped at maxGraphics; oldest
	// evicted first.
	//
	// The list is per-screen, like Cells: EnterAlt stashes the main-screen
	// images in mainSaved and starts the alt screen with none, ExitAlt
	// restores them and drops whatever the alt screen placed. That is what
	// every image-capable terminal does — an image belongs to the screen it
	// was drawn on — and it is what makes `chafa img.png` followed by yazi
	// behave: the picture disappears while the full-screen app is up and
	// comes back when it exits.
	Graphics []graphic

	// virtualImages holds Kitty *virtual* placements (U=1), keyed by image id.
	// Unlike Graphics these own no cells and no origin row, so they are neither
	// per-screen nor adjusted by scroll/reflow — see grid_virtual.go. The
	// renderer pairs them with U+10EEEE placeholder cells found in the
	// viewport. virtualSeq orders insertions for oldest-first eviction.
	virtualImages map[uint32]virtualImage
	virtualSeq    uint64

	// occludeMaxR is one past the highest content row covered by any
	// occludable (non-KGP) graphic — the bound that lets the per-write
	// occlusion check in putCell/eraseSpan skip its scan once every image has
	// scrolled off the live screen. occludeBoundUnknown means "not known,
	// scan and recompute". The invariant is one-directional on purpose: this
	// value may be too high (a wasted scan) but never too low (a missed
	// occlusion), so every path that moves origins upward may simply mark it
	// unknown rather than track the exact maximum.
	occludeMaxR int

	// searchRunes and searchCols are reusable buffers for searchRow,
	// persisted on the grid so repeated Find / ViewportMatches calls
	// don't re-allocate them from nil every time. searchText is the
	// matching scratch for the regex search and URL-detection paths: the
	// row's UTF-8 encoding, rebuilt per call by appendSearchBytes without
	// allocating.
	searchRunes []rune
	searchCols  []int
	searchText  []byte

	// URL-detection scratch (joinRows, shared by detectURLAt and hintTargets),
	// persisted for the same reason. urlRunes is the joined clean text of a
	// logical line; urlRows / urlCols map each rune back to its content row and
	// grid column; urlBytes maps each rune to its byte offset in
	// string(urlRunes) so regexp byte spans convert back to rune indices.
	// urlMatches collects the trimmed rune ranges of one line's URL matches.
	urlRunes   []rune
	urlRows    []int
	urlCols    []int
	urlBytes   []int
	urlMatches [][2]int

	// rectBuf is DECCRA's scratch copy of the source rectangle, kept on the
	// grid so an overlapping copy costs no allocation after the first call.
	rectBuf []cell

	// reflowArena is the rowArena reused across Resize reflows: the blocks
	// one reflow carves are re-carved by the next, so steady-state resizing
	// allocates no per-resize scrollback volume (issue #156). Reset to the
	// zero value wherever the scrollback backing is dropped (RIS, ED 3,
	// scrollback cap changes) so a shrink actually returns the memory.
	reflowArena rowArena

	// clusters interns multi-codepoint grapheme cluster strings. A cell's
	// clusterID indexes here (0 = none, index 0 is unused). clusterIDs is the
	// reverse map for deduplication. The pool grows only, bounded by the
	// number of distinct clusters ever seen (capped at maxClusters); short
	// sessions and a tiny realistic emoji/grapheme set keep it small.
	clusters   []string
	clusterIDs map[string]uint16

	// lastGraphic* remember the most recent character committed by putCell so
	// REP (CSI Ps b) can repeat it. lastGraphicW == 0 means "nothing printed
	// yet", which makes REP a no-op. The cluster ID stays valid because the
	// intern pool only grows.
	lastGraphic   rune
	lastGraphicID uint16
	lastGraphicW  uint8

	// gphBuf holds the UTF-8 of the in-progress grapheme cluster during
	// streaming input (PutRune/FlushGrapheme). Reused across cells; only the
	// trailing incomplete cluster is ever retained. Carries across Feed calls
	// only when input ends mid-rune (so a cluster split by the read buffer
	// still joins). Direct Put (tests) bypasses this entirely.
	gphBuf []byte

	// Scrollback ring of rows that have scrolled off the top. Index 0
	// is oldest, Len()-1 is newest. Cap of 0 disables scrollback (rows
	// are dropped on scrollUp). ViewOffset > 0 freezes the viewport at
	// `ViewOffset` rows back from live; OnDraw renders accordingly.
	Scrollback scrollbackRing
	mainSaved  altSavedScreen

	saved savedCursor

	// Selection state in content coordinates (scrollback + live, stable across
	// ViewOffset changes). SelActive == false means no selection (single-click
	// position pre-drag). Anchor and Head may appear in any order; helpers
	// normalize. contentPos row: 0..len(Scrollback)-1 for scrollback rows,
	// len(Scrollback)..len(Scrollback)+Rows-1 for live rows. Col is a cell
	// *boundary* in [0, Cols]; the selected span is half-open [start, end), so a
	// one-cell drag selects exactly one cell.
	SelAnchor contentPos
	SelHead   contentPos
	Rows      int
	Cols      int
	CursorR   int
	CursorC   int

	// LRMode is DECLRMM (DEC ?69). While it is set, DECSLRM can move Left and
	// Right, the 0-based inclusive column margins. While it is clear they are
	// always 0 and Cols-1, so margin-aware code needs no mode test.
	LRMode      bool
	Left, Right int

	// pendingInset says on which column a deferred wrap (CursorC == Cols) is
	// parked: Cols-1-pendingInset. It is 0 for the last column and positive for
	// a wrap parked on an inner right margin. It has a meaning only while
	// CursorC == Cols, so any other cursor write cancels it.
	pendingInset int

	// BellCount is incremented each time the terminal receives BEL (0x07).
	// The widget watches for changes to trigger a visual flash.
	BellCount uint64

	// OverlayVersion is bumped by parser state that repaints an overlay but
	// dirties no row (OSC 9;4 progress today). Without it the readLoop's
	// HasDirtyRows test would swallow the change and go-gui's tessellation
	// cache would skip OnDraw entirely — the state would land in the grid and
	// never reach the screen. The widget mirrors the value the way it mirrors
	// BellCount.
	OverlayVersion uint64

	// ProgressState / ProgressValue are OSC 9;4 (ConEmu progress), rendered as
	// a fill in the scrollbar track. State: 0 none, 1 normal, 2 error,
	// 3 indeterminate, 4 paused. ProgressValue is 0..100 and meaningless in
	// states 0 and 3.
	ProgressState uint8
	ProgressValue uint8

	// status holds the OSC 7501 program status records (grid_status.go),
	// capped at maxStatusRecords. statusSeq orders updates for LRU eviction.
	// StatusVersion moves on every change to the set; the widget compares it
	// the way it compares OverlayVersion, to know when to tell the embedder.
	status        []statusRec
	statusSeq     uint64
	StatusVersion uint64

	// PointerShape is OSC 22 — the mouse cursor an application asked for over
	// this pane. A hovered hyperlink outranks it (see updateHover).
	PointerShape pointerShape

	// Top, Bottom define the scroll region (inclusive, 0-based).
	// Default 0..Rows-1 (full screen). Set via DECSTBM (CSI Pt;Pb r).
	// scrollUpRegion / scrollDownRegion / IND / RI / IL / DL all
	// honor this window; rows outside are untouched.
	Top           int
	Bottom        int
	ScrollbackCap int
	ViewOffset    int
	dirtyCount    int

	// ViewFrozen pins the live view (ViewOffset 0, ViewSubPx 0) against
	// incoming output. Copy mode sets it, because a moving target is unusable
	// to select from. Any view scrolled back from the live bottom, even by a
	// fraction of a row, is pinned whether or not this is set. So the flag
	// only changes behavior at the live bottom. Clearing it does not make a
	// scrolled-back view drift again.
	//
	// The pin: scrollUpRegion bumps ViewOffset by one for every row pushed
	// into scrollback, so the same content rows stay on screen. This stays
	// exact when the ring evicts. An eviction moves every content index down
	// by one, and the bump moves the view top (Len - ViewOffset) down by the
	// same one. The pin stops only when ViewOffset reaches Scrollback.Len().
	// The clamp then holds the view at the oldest row, and each eviction
	// moves the view by one row. Do not add eviction compensation on top of
	// the bump; it would correct twice. Main-thread writes under Mu; read by
	// the reader goroutine in scrollUpRegion, which already holds Mu.
	// TestGrid_ScrolledViewPinnedThroughEviction tests this.
	ViewFrozen bool

	Mu         sync.Mutex
	CurFG      uint32 // packed Color
	CurBG      uint32
	CurULColor uint32 // current underline color; defaultColor = use fg
	// CursorColor is the fill color for the block cursor, set via OSC 12.
	// defaultColor means "invert the cell under the cursor" (the default).
	CursorColor uint32

	// 0 ≤ ViewSubPx < cellH; with ViewOffset gives the exact scroll position.
	ViewSubPx float32

	// ViewGlidePx is the distance in pixels that an eased mouse-wheel scroll
	// still has to travel: positive = back into scrollback. It is a distance
	// and not a target position, so it stays correct when output arrives
	// mid-glide and the scrollback pin moves ViewOffset. stepGlide consumes
	// it. Every absolute viewport move must zero it, or the view would keep
	// scrolling after the jump.
	ViewGlidePx float32

	// Kitty Keyboard Protocol state. KittyKeyFlags is the current effective
	// flags bitset (0 = legacy mode). Flag bits:
	//   1 (bit 0) — disambiguate escape codes (Tab≠Ctrl+I, Enter≠Ctrl+M, …)
	//   2 (bit 1) — report event types (press/repeat/release)
	//   4 (bit 2) — report alternate keys
	//   8 (bit 3) — report all keys as escape codes
	//  16 (bit 4) — report associated text
	// kittyFlagStack supports CSI > u (push) / CSI < u (pop) nesting.
	KittyKeyFlags uint32

	// CellPxW, CellPxH are advisory cell-pixel sizes set by the widget
	// after its first measurement (under Mu in onDraw). Used to convert
	// pixel-space image dimensions into cell-space cursor advancement
	// at AddGraphic time. Zero before the first measurement.
	CellPxW, CellPxH float32

	// Hyperlink registry (OSC 8). CurLinkID is the active link applied
	// by Put; 0 means no link. links/linkIDs are a sidecar map so cell
	// stays compact — URLs live here, not in each cell. A full registry
	// drops the ids no cell refers to (sweepLinks); RIS clears it.
	CurLinkID uint16
	nextLink  uint16
	// linkSweepWait counts down refused internLink calls before the next
	// sweep of a full registry; see linkSweepBackoff.
	linkSweepWait int

	// TabStops[c] is true when column c has a tab stop set. Initialized to
	// every 8 columns (xterm default). ESC H sets; CSI g clears. Tab()
	// advances to the next set stop, or to Cols-1 when none remains.
	TabStops [MaxGridDim]bool

	// Theme controls the 16 ANSI base colors and the default fg/bg used
	// when rendering cells. Set via Term.SetTheme; defaults to DefaultTheme.
	Theme Theme

	// baseTheme is the theme the embedder set, before any OSC 10/11 override.
	// OSC 110/111 restore Theme's DefaultFG/DefaultBG from it. Kept as a whole
	// Theme so grid.go needs no go-gui import. Written only by setTheme (and
	// newGrid).
	baseTheme Theme

	// pal is the effective 256-color table the render path reads: the
	// static xterm table with Theme.ANSI merged over 0–15 and any OSC 4
	// overrides merged on top. Derived state — never assign g.Theme
	// directly, go through setTheme so this stays in sync.
	//
	// palOverride is the sparse OSC 4 layer feeding it, nil until the child
	// app sets an entry (so sessions that never use OSC 4 pay nothing). It
	// is kept separate from Theme so an embedder SetTheme cannot clobber
	// child state, so Theme stays a small comparable value, and so RIS can
	// drop child colors without touching embedder ones. Both types live in
	// palette.go so grid.go needs no go-gui import.
	pal         palTable
	palOverride *palTable

	// MinContrast is the WCAG contrast ratio a cell's foreground must reach
	// against its background; <= 1 disables the clamp (the default). Set via
	// Term.SetMinimumContrast / Cfg.MinimumContrast. contrast memoizes the
	// per-pair result for the foreground pass — see palette_contrast.go.
	MinContrast float64
	contrast    contrastMemo

	// ov holds the overlay colors (scrollbar lane, bell wash, HUD pills)
	// resolved for the current theme. Derived state like pal — rebuilt by
	// rebuildPalette and SetDynColor, never assigned directly. See
	// palette_overlay.go for the derivation rules.
	ov overlayColors

	CurAttrs   uint16
	CurULStyle uint8 // current underline style (ulNone..ulDashed)

	// RectExtent is DECSACE (CSI Ps * x): 0/1 = stream (the default — the run
	// of character positions from the first corner to the second, wrapping
	// through whole rows in between), 2 = rectangle. Consulted only by
	// DECCARA and DECRARA; the erase/fill/copy rectangle operations are
	// always rectangular.
	RectExtent uint8

	CharsetG0      byte  // ESC ( F — designated set for GL when ActiveG=0
	CharsetG1      byte  // ESC ) F — designated set for GL when ActiveG=1
	ActiveG        uint8 // 0 = SI selects G0 into GL, 1 = SO selects G1
	AutoWrap       bool  // DEC ?7 — autowrap at right margin
	OriginMode     bool  // DEC ?6 — CUP/HVP/VPA relative to scroll region
	InsertMode     bool  // CSI 4 h/l — insert vs replace on Put
	CursorVisible  bool  // hidden via DEC ?25 l, shown via ?25 h
	BracketedPaste bool  // DEC ?2004 — wrap pasted text in markers
	FocusReporting bool  // DEC ?1004 — report focus in/out to host
	SyncOutput     bool  // DEC ?2026 — set/reset via DECSET/DECRST; gates the legacy DCS BSU/ESU form
	SyncActive     bool  // currently inside a synchronized update block (DECRQM-reported)
	AppCursorKeys  bool  // DEC ?1 — application cursor key mode
	AppKeypad      bool  // DECNKM — application keypad mode

	// ColorSchemeUpdates is DEC ?2031. When set, the widget pushes an
	// unsolicited CSI ? 997 ; Ps n at the child whenever the light/dark
	// character of the theme flips, so a running neovim/delta/bat can
	// re-pick its syntax palette without being restarted. Off by default:
	// an unsolicited report to an app that never asked for one lands in
	// its input stream as garbage.
	ColorSchemeUpdates bool

	// ReverseScreen is DECSCNM (DEC ?5) — reverse video applied to the whole
	// screen. Purely a rendering flag: the cells keep their real colors, so
	// selection copy, search and the recording format are unaffected.
	ReverseScreen bool

	// AllowColumnMode is DEC ?40 (xterm's allow80to132). DECCOLM is inert
	// until a client asks for it, because a stray ?3h from a confused app
	// would otherwise silently narrow the pane.
	AllowColumnMode bool

	// ColumnMode is the column count DECCOLM (?3) has pinned the grid to —
	// 80, 132, or 0 when the width follows the window as usual. The widget
	// derives rows from the canvas either way; only the width is pinned, so
	// a pinned grid simply leaves the surplus canvas width unpainted.
	//
	// This is what lets vttest's cursor-movement screens pass in a window
	// that is not 80 columns wide: they test clamping at the right margin,
	// and the margin has to be where vttest asked for it.
	ColumnMode int

	// SyncBegan records when the current synchronized-update block started
	// (see BeginSync). The widget's watchdog uses it as the deadline base so
	// a block whose end never arrives cannot suppress repaints forever.
	SyncBegan time.Time

	// SyncFrameReady is set by EndSync and cleared once the widget paints:
	// a completed frame is sitting in the grid. mutSeq counts cell-level
	// mutations; syncOpenSeq snapshots it when a block opens, so comparing
	// the two says whether the newly opened block has written anything yet.
	// Together they let a finished frame be flushed immediately even when
	// the application has already opened the next block — see
	// SyncFrameQuiescent.
	SyncFrameReady bool
	mutSeq         uint64
	syncOpenSeq    uint64

	// Cursor shape + blink. Set via DECSCUSR (CSI Ps SP q), seeded from
	// Cfg.CursorStyle / Cfg.CursorBlink. Default is a steady block.
	cursorShape CursorStyle
	CursorBlink bool

	// The embedder's cursor settings, written only by setCursorDefaults.
	// defaultShape/defaultBlink are what HardReset restores — a `reset` must
	// return to the *configured* cursor, not to the built-in block.
	// cursorLocked pins the pair: ApplyDECSCUSR is dropped while it is set,
	// so a child cannot take the cursor over.
	defaultShape CursorStyle
	defaultBlink bool
	cursorLocked bool

	// Mouse reporting modes. Multiple may be active at once; the
	// widget emits the broadest report any of them enables. The
	// encoding flags layer on top and are ranked SGR > urxvt > legacy
	// X10 byte-encoding, which is what a child gets when it asks for
	// none of them (see mouseSnap.encoding).
	MouseTrack     bool // ?1000 — button press/release
	MouseTrackBtn  bool // ?1002 — press/release + drag (button held)
	MouseTrackAny  bool // ?1003 — any motion, even with no button
	MouseURXVT     bool // ?1015 — urxvt-style decimal "b;c;rM" encoding
	MouseSGR       bool // ?1006 — SGR-style "<b;c;rM/m" encoding
	MouseSGRPixels bool // ?1016 — pixel-precise coordinates in SGR reports

	// Alt-screen state. EnterAlt swaps g.Cells with a fresh blank buffer
	// and stashes main-screen state in mainSaved; ExitAlt restores it.
	// While AltActive, scrollback writes are suppressed (kitty/iTerm/
	// ghostty default) so vim/htop/less don't fill history with their
	// repaint output.
	AltActive bool
	SelActive bool

	// hasSelAnchor is true once a left-click has placed SelAnchor and remains
	// true after a plain click collapses the selection (SelActive == false),
	// so a following Shift+click can extend from that anchor. ClearSelection
	// resets it, so any selection-invalidating event (scroll, reset, alt-screen
	// swap, reflow) forces the next Shift+click to start a fresh anchor rather
	// than extend from a now-meaningless content position.
	hasSelAnchor bool

	// selShift is the running total of content-row moves applied under the
	// selection (negative = toward row 0). The widget compares it with its own
	// copy to move the positions it holds — see Term.rebaseContentPos.
	selShift int

	// SelMode is the shape of the current selection: how anchor and head are
	// turned into per-row column spans. selChar (the default) is the linear
	// stream everything used to assume; selWord/selLine are linear too but
	// were snapped to unit boundaries when they were made; selBlock is the
	// rectangle Alt+drag produces. Only selBlock changes the span geometry —
	// see selRowSpan, which is the single place the distinction is applied.
	SelMode selMode
}

// selMode is the geometry of a selection. Distinct from copySelMode
// (widget_state.go), which is copy mode's keyboard-driven notion of whether
// a selection is being built at all; this one describes the shape of the
// span that both mouse and copy mode ultimately produce.
type selMode uint8

// selMode values.
const (
	selChar  selMode = iota // linear, cell-granular
	selWord                 // linear, snapped to word bounds
	selLine                 // linear, whole logical lines
	selBlock                // rectangular column band
)

// PushKittyKeyFlags saves the current KittyKeyFlags on the stack and ORs in
// the new flags. Called by CSI > flags u. The stack is capped at 8 entries so
// runaway nesting can't grow it without bound.
//
// A push past the cap drops the *oldest* entry rather than the new one. The
// flags are ORed in either way, so refusing the save would leave the next pop
// restoring the state from before the previous push — one level off, and every
// pop after it shifted with it. Evicting the bottom keeps the innermost eight
// push/pop pairs exact and costs only the outermost restores, which fall back
// to legacy mode on an empty stack. Kitty's own stack evicts the oldest too.
func (g *grid) PushKittyKeyFlags(flags uint32) {
	const maxStack = 8
	if len(g.kittyFlagStack) >= maxStack {
		copy(g.kittyFlagStack, g.kittyFlagStack[len(g.kittyFlagStack)-maxStack+1:])
		g.kittyFlagStack = g.kittyFlagStack[:maxStack-1]
	}
	g.kittyFlagStack = append(g.kittyFlagStack, g.KittyKeyFlags)
	g.KittyKeyFlags |= flags
}

// PopKittyKeyFlags pops n entries from the KKP flag stack, restoring the
// last pushed flags each time. Called by CSI < n u. Popping past an empty
// stack sets flags to 0 (legacy mode).
func (g *grid) PopKittyKeyFlags(n int) {
	if n < 1 {
		n = 1
	}
	for range n {
		if len(g.kittyFlagStack) == 0 {
			g.KittyKeyFlags = 0
			return
		}
		last := len(g.kittyFlagStack) - 1
		g.KittyKeyFlags = g.kittyFlagStack[last]
		g.kittyFlagStack = g.kittyFlagStack[:last]
	}
}

// SetKittyKeyFlags sets KittyKeyFlags to flags without touching the stack.
// Called by CSI = flags u.
func (g *grid) SetKittyKeyFlags(flags uint32) { g.KittyKeyFlags = flags }

// viewportToContent converts a viewport row (0..Rows-1) to its content row
// (0..len(Scrollback)+Rows-1) at the current ViewOffset. Caller must hold Mu.
func (g *grid) viewportToContent(r int) int {
	sb := g.Scrollback.Len()
	off := clamp(g.ViewOffset, 0, sb)
	return sb - off + r
}

// MouseReporting reports whether any of the press/drag/any-motion
// modes (?1000/?1002/?1003) are active. The widget consults this to
// decide between local selection and host-side report emission.
func (g *grid) MouseReporting() bool {
	return g.MouseTrack || g.MouseTrackBtn || g.MouseTrackAny
}

// Bell increments BellCount. Called by the parser on 0x07 (BEL). Caller
// holds Mu.
func (g *grid) Bell() { g.BellCount++ }

func (g *grid) markDirty(r int) {
	if r < 0 || r >= len(g.Dirty) {
		return
	}
	// mutSeq counts every mutation, not just the first per row, so
	// SyncFrameQuiescent can tell "nothing written since this block opened"
	// from "this row was already dirty before it opened". Counted
	// unconditionally: gating it on SyncActive measured no better, and the
	// increment itself is within noise on BenchmarkParserFeed_PlainText
	// (82.6 MB/s without it, 84.3 with, medians of 6).
	g.mutSeq++
	if !g.Dirty[r] {
		g.Dirty[r] = true
		g.dirtyCount++
	}
}

func (g *grid) markAllDirty() {
	g.mutSeq++
	// A full-screen scroll calls this on every line feed, and between two frames the
	// rows are almost always dirty already. The mutation still counts (mutSeq above).
	if g.dirtyCount == len(g.Dirty) {
		return
	}
	for i := range g.Dirty {
		g.Dirty[i] = true
	}
	g.dirtyCount = len(g.Dirty)
}

// SetDynColor updates the OSC dynamic color for ps (10=foreground,
// 11=background, 12=cursor). c must be an rgbColor-tagged packed value.
// Marks all rows dirty so the next render picks up the change.
// Called from the parser while Mu is held.
func (g *grid) SetDynColor(ps int, c uint32) {
	col := rgbToGUIColor(c)
	switch ps {
	case 10:
		g.Theme.DefaultFG = col
		g.rebuildOverlay()
	case 11:
		g.Theme.DefaultBG = col
		// A child that repaints the background light with OSC 11 has changed
		// the color scheme as far as DSR ?996 is concerned; the overlays have
		// to follow it for the same reason they follow a theme swap.
		g.rebuildOverlay()
	case 12:
		g.CursorColor = c
	}
	g.markAllDirty()
}

// ResetDynColor undoes SetDynColor for ps (110=foreground, 111=background,
// 112=cursor): the foreground and background go back to the embedder's theme,
// the cursor back to "invert the cell under it". A program that recolors the
// pane with OSC 10/11/12 sends these on exit; without them the pane kept the
// program's colors. Called from the parser while Mu is held.
func (g *grid) ResetDynColor(ps int) {
	switch ps {
	case 110:
		g.Theme.DefaultFG = g.baseTheme.DefaultFG
		g.rebuildOverlay()
	case 111:
		g.Theme.DefaultBG = g.baseTheme.DefaultBG
		g.rebuildOverlay()
	case 112:
		g.CursorColor = defaultColor
	default:
		return
	}
	g.markAllDirty()
}

// dynColorRGB returns the r,g,b components of the dynamic color for ps.
// 10=foreground, 11=background, 12=cursor (falls back to DefaultFG when
// CursorColor is unset). Called from the parser while Mu is held.
func (g *grid) dynColorRGB(ps int) (r, gr, b uint8) {
	switch ps {
	case 10:
		c := g.Theme.DefaultFG
		return c.R, c.G, c.B
	case 11:
		c := g.Theme.DefaultBG
		return c.R, c.G, c.B
	default:
		if g.CursorColor != defaultColor {
			return uint8(g.CursorColor >> 16), uint8(g.CursorColor >> 8), uint8(g.CursorColor)
		}
		c := g.Theme.DefaultFG
		return c.R, c.G, c.B
	}
}

// HasDirtyRows reports whether any row is marked dirty since the last
// ClearDirty call. Called under Mu by the widget's readLoop.
func (g *grid) HasDirtyRows() bool { return g.dirtyCount > 0 }

// ClearDirty resets all dirty flags. Called by onDraw under Mu at the
// start of each render cycle so new mutations are captured next frame.
func (g *grid) ClearDirty() {
	clear(g.Dirty)
	g.dirtyCount = 0
}

// absInt returns |v|.
func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// clamp bounds v to [lo, hi]. lo <= hi assumed.
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// newGrid allocates a rows×cols grid filled with default cells.
func newGrid(rows, cols int) *grid {
	rows = clampDim(rows)
	cols = clampDim(cols)
	g := &grid{
		Rows:          rows,
		Cols:          cols,
		Cells:         make([]cell, rows*cols),
		RowWrapped:    make([]bool, rows),
		Dirty:         make([]bool, rows),
		CurFG:         defaultColor,
		CurBG:         defaultColor,
		CurULColor:    defaultColor,
		CharsetG0:     charsetASCII,
		CharsetG1:     charsetASCII,
		AutoWrap:      true,
		CursorVisible: true,
		cursorShape:   CursorStyleBlock,
		CursorBlink:   false,
		defaultShape:  CursorStyleBlock,
		defaultBlink:  false,
		CursorColor:   defaultColor,
		Top:           0,
		Bottom:        rows - 1,
		Right:         cols - 1,
		Theme:         DefaultTheme,
		baseTheme:     DefaultTheme,
		links:         make(map[uint16]string),
		linkIDs:       make(map[string]uint16),
		nextLink:      1,
	}
	for i := range g.Cells {
		g.Cells[i] = defaultCell()
	}
	g.resetRows()
	for c := 8; c < MaxGridDim; c += 8 {
		g.TabStops[c] = true
	}
	g.rebuildPalette()
	return g
}

// maxLinkEntries caps the hyperlink registry so an OSC 8 stream with many
// unique URLs can't grow the maps without bound.
const maxLinkEntries = 4096

// linkSweepBackoff is how many refused internLink calls must pass before a
// sweep that reclaimed little is tried again. A sweep scans every cell of the
// screen and the scrollback; when nearly every id is still on screen or in
// history, retrying it for each new URL would repeat that scan per link.
const linkSweepBackoff = maxLinkEntries / 8

// internLink returns the ID for url, creating one if needed. Called under Mu.
//
// When the registry is full, ids that no cell refers to any more are dropped
// (sweepLinks) and the new URL takes one of the freed slots. Only when every
// id is still live — 4096 distinct links on screen or in the scrollback — does
// it return 0, and those cells carry no link. Before the sweep a full registry
// stayed full until RIS, so a few `ls --hyperlink` runs ended clickable links
// for the rest of the session.
func (g *grid) internLink(url string) uint16 {
	if id, ok := g.linkIDs[url]; ok {
		return id
	}
	if len(g.linkIDs) >= maxLinkEntries {
		if g.linkSweepWait > 0 {
			g.linkSweepWait--
			return 0
		}
		if g.sweepLinks() < linkSweepBackoff {
			g.linkSweepWait = linkSweepBackoff
		}
		if len(g.linkIDs) >= maxLinkEntries {
			return 0
		}
	}
	// A swept registry has holes, so after nextLink wraps the next id may
	// still be taken. The registry is never full here, so the loop ends.
	id := g.nextLink
	for id == 0 || g.links[id] != "" {
		id++
	}
	g.nextLink = id + 1
	g.links[id] = url
	g.linkIDs[url] = id
	return id
}

// sweepLinks drops every registry entry no cell refers to and returns how
// many it dropped. A live id is one held by a cell on the screen, in the
// scrollback, or on the main screen parked behind the alt screen, or the id
// the next Put will write (CurLinkID, and the parked main screen's copy).
// Called under Mu, only when the registry is full.
func (g *grid) sweepLinks() int {
	// One bit per possible id: 8 KB on the stack, no allocation.
	var live [1 << 16 / 64]uint64
	mark := func(id uint16) { live[id/64] |= 1 << (id % 64) }
	markRow := func(row []cell) {
		for i := range row {
			if id := row[i].LinkID; id != 0 {
				mark(id)
			}
		}
	}
	for r := range g.Rows {
		markRow(g.row(r))
	}
	for i := range g.Scrollback.Len() {
		markRow(g.Scrollback.Row(i))
	}
	if g.AltActive {
		for _, slot := range g.mainSaved.rowMap {
			markRow(g.mainSaved.slots[slot])
		}
		markRow(g.mainSaved.cells)
		mark(g.mainSaved.curLinkID)
	}
	mark(g.CurLinkID)

	dropped := 0
	for id, url := range g.links {
		if live[id/64]&(1<<(id%64)) == 0 {
			delete(g.links, id)
			delete(g.linkIDs, url)
			dropped++
		}
	}
	return dropped
}

// LinkURL returns the URL for the given link ID, or "" for ID 0 / unknown.
func (g *grid) LinkURL(id uint16) string {
	if id == 0 {
		return ""
	}
	return g.links[id]
}

// At returns a pointer to the cell at (r,c) or nil if out of range.
// Caller holds Mu.
func (g *grid) At(r, c int) *cell {
	if r < 0 || c < 0 || r >= g.Rows || c >= g.Cols {
		return nil
	}
	return &g.row(r)[c]
}

// translateRune maps printable bytes through the active GL charset.
// Today we honor the DEC Special Graphics set (`0`), which TUIs use for
// box-drawing via SI/SO or ESC ( 0 / ESC ) 0 designation.
func (g *grid) translateRune(ch rune) rune {
	if ch < 0x20 || ch > 0x7e {
		return ch
	}
	charset := g.CharsetG0
	if g.ActiveG == 1 {
		charset = g.CharsetG1
	}
	if charset != charsetDECSpecial {
		return ch
	}
	switch ch {
	case '`':
		return '◆'
	case 'a':
		return '▒'
	case 'f':
		return '°'
	case 'g':
		return '±'
	case 'h':
		return '␤'
	case 'i':
		return '␋'
	case 'j':
		return '┘'
	case 'k':
		return '┐'
	case 'l':
		return '┌'
	case 'm':
		return '└'
	case 'n':
		return '┼'
	case 'o':
		return '⎺'
	case 'p':
		return '⎻'
	case 'q':
		return '─'
	case 'r':
		return '⎼'
	case 's':
		return '⎽'
	case 't':
		return '├'
	case 'u':
		return '┤'
	case 'v':
		return '┴'
	case 'w':
		return '┬'
	case 'x':
		return '│'
	case 'y':
		return '≤'
	case 'z':
		return '≥'
	case '{':
		return 'π'
	case '|':
		return '≠'
	case '}':
		return '£'
	case '~':
		return '·'
	default:
		return ch
	}
}

// ReverseIndex moves the cursor up one row, scrolling the region down
// when at Top. At Top with the cursor outside the left/right margins it does
// nothing. Above Top (outside region) the cursor moves up without
// scrolling. Implements ESC M (RI).
func (g *grid) ReverseIndex() {
	switch {
	case g.CursorR == g.Top:
		if g.inColumnMargins() {
			g.scrollDownRegion(1)
		}
	case g.CursorR > 0:
		g.markDirty(g.CursorR)
		g.CursorR--
		g.markDirty(g.CursorR)
	}
}

// ClearAll wipes every cell to default and homes the cursor.
// Caller holds Mu.
func (g *grid) ClearAll() {
	g.fillScreen(defaultCell())
	// The fill joins nothing: drop the wrap flags with the text, or the
	// next Resize splices blank rows into one logical line.
	for r := range g.RowWrapped {
		g.RowWrapped[r] = false
	}
	// Sixel/iTerm2 images are removed only by painting over their cells, so
	// the direct fill has to do it explicitly — eraseSpan, which normally
	// carries this, is bypassed here. Matches ED 2's direct-fill path.
	if len(g.Graphics) != 0 {
		g.occludeGraphics(0, g.Rows, 0, g.Cols)
	}
	g.CursorR, g.CursorC = 0, 0
	g.markAllDirty()
}

// regionValid reports whether Top/Bottom describe a usable region.
// A degenerate region (Top > Bottom or out of bounds) is treated as
// "no region active" so callers fall back to full-screen behavior.
func (g *grid) regionValid() bool {
	return g.Top >= 0 && g.Bottom < g.Rows && g.Top <= g.Bottom
}

// regionFeedsScrollback reports whether rows leaving the top of the scroll
// region are history worth keeping. The test is the region *top* only: a row
// pushed off row 0 scrolled off the screen, so it belongs in scrollback even
// when a bottom margin reserves rows for a fixed status or input area. This
// is what Ghostty does (Terminal.index -> cursorScrollAbove), and it is what
// inline TUIs that keep a prompt pinned to the bottom rely on for history —
// without it their whole transcript is unreachable.
//
// A region whose top is *not* row 0 keeps a header pane on screen, so its
// displaced rows are redraw churn, not history; those never reach scrollback.
func (g *grid) regionFeedsScrollback() bool {
	return g.regionValid() && g.Top == 0
}

// ViewCellAt returns the cell visible at viewport position (r, c)
// honoring ViewOffset. When the viewport row falls inside scrollback,
// that row's stored cells are returned. Outside-range coords yield a
// default cell (never panics). Resize keeps scrollback row widths in
// sync with Cols, so no per-row width clamp is needed here.
// Caller holds Mu.
func (g *grid) ViewCellAt(r, c int) cell {
	if r < 0 || r >= g.Rows || c < 0 || c >= g.Cols {
		return defaultCell()
	}
	sb := g.Scrollback.Len()
	off := clamp(g.ViewOffset, 0, sb)
	if off == 0 {
		return g.row(r)[c]
	}
	n := min(off, g.Rows)
	if r < n {
		return g.Scrollback.Row(sb - off + r)[c]
	}
	return g.row(r - n)[c]
}

// ContentRows returns the total number of content rows (scrollback + live).
func (g *grid) ContentRows() int { return g.Scrollback.Len() + g.Rows }

// ContentCellAt returns the cell at content-coordinate (row, col).
// Bounds-safe: out-of-range inputs return a default cell (never panics).
// Caller must hold Mu.
func (g *grid) ContentCellAt(row, col int) cell {
	sb := g.Scrollback.Len()
	if row < 0 || row >= sb+g.Rows || col < 0 || col >= g.Cols {
		return defaultCell()
	}
	if row < sb {
		return g.Scrollback.Row(row)[col]
	}
	return g.row(row - sb)[col]
}

// ContentRowToViewport maps a content row to its viewport row at the current
// ViewOffset. Returns (vr, true) when the content row is visible, (0, false)
// when it is off-screen.
func (g *grid) ContentRowToViewport(contentRow int) (int, bool) {
	vr := g.ContentRowToScreen(contentRow)
	if vr >= 0 && vr < g.Rows {
		return vr, true
	}
	return 0, false
}

// ContentRowToScreen maps a content row to its screen row without clamping.
// The result may be negative (above viewport) or >= g.Rows (below viewport).
// Use ContentRowToViewport for the ok-gated form.
func (g *grid) ContentRowToScreen(contentRow int) int {
	sb := g.Scrollback.Len()
	off := clamp(g.ViewOffset, 0, sb)
	n := min(off, g.Rows)
	if contentRow < sb {
		return contentRow - (sb - off)
	}
	return contentRow - sb + n
}

// partialTopRow returns the scrollback row just above the current viewport top —
// visible when ViewSubPx > 0. Returns nil when no such row exists. Caller must hold Mu.
func (g *grid) partialTopRow() []cell {
	sb := g.Scrollback.Len()
	idx := sb - clamp(g.ViewOffset, 0, sb) - 1
	if idx < 0 {
		return nil
	}
	return g.Scrollback.Row(idx)
}
