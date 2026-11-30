package workspace

import (
	"strings"
	"time"
	"unicode/utf8"

	glyph "github.com/go-gui-org/go-glyph"
	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-term/term"
)

// Help-page geometry. The page takes over the content area like the theme
// browser and flows its sections into two columns, or one when the window is too
// narrow: a single 330px column ran ~700px tall once the command registry
// grew past ~35 entries, which overflows a laptop viewport.
const (
	helpColW    = 330 // per-column content width, px
	helpColGap  = 28  // gap between columns, px
	helpMaxCols = 2

	// helpSectionGap is the blank space above every section header except the
	// first in a column, px. It is only on the help page: the palette and theme
	// browser share helpHeader and have a single header each.
	helpSectionGap = 10

	// helpHeaderExtra is the per-section cost above one text line: the
	// header's own padding, the divider rule and the gap above it.
	helpHeaderExtra = 6 + helpSectionGap

	// helpLineFactor converts a font size to a rendered line height. An
	// estimate — no DrawContext exists at view-build time — deliberately
	// rounded up so the column choice never under-reports height.
	helpLineFactor = 1.45

	// helpAboutGap is the vertical space between the shortcut table and the
	// about box, px.
	helpAboutGap = 28

	// helpAboutPad is the padding inside the about box, px.
	helpAboutPad = 8

	// helpAboutCopyInsetY is the gap between the copy button and the box top
	// edge, px.
	helpAboutCopyInsetY = 7

	// helpAboutCopyInsetX is the horizontal gap to the right edge, px. Smaller
	// than the vertical gap: the padded line already leaves room on that side.
	helpAboutCopyInsetX = 5

	// helpAboutCopySpaces is how many no-break spaces go on each side of the
	// longest about line, widening the box so the copy button clears the text.
	helpAboutCopySpaces = 3
)

// helpScrollID keys the scroll state of the page body. Stable across
// rebuilds so the scroll position survives a re-render.
const helpScrollID = "goterm-help-scroll"

// helpSection is one titled block of the cheatsheet. Building the page as
// data first lets the column packer measure it before any view is built.
type helpSection struct {
	title string
	rows  []term.ShortcutInfo // reuses the existing Label/Keys pair

	// opensColumn pins the section to the top of the second column when the
	// page has two. The Terminal section sets it: it is the list readers look
	// up most, and a fixed place beats one that moves as other sections grow.
	opensColumn bool
}

// toggleHelp shows or hides the keyboard-shortcut page and rebuilds
// the view. Bound to Cmd+/ (toggle) and Escape (close, when visible).
func (ws *Workspace) toggleHelp() {
	ws.helpVisible = !ws.helpVisible
	ws.refresh()
}

// closeHelp hides the page and rebuilds the view. Separate from toggleHelp
// so Escape cannot accidentally re-open it.
func (ws *Workspace) closeHelp() {
	ws.helpVisible = false
	ws.refresh()
}

// helpSections builds the cheatsheet content. The workspace section is
// generated from the live command registry; the terminal section from the
// active pane's effective bindings, so rebound shortcuts show their real
// chords rather than the built-in defaults. Neither is hand-maintained.
func (ws *Workspace) helpSections() []helpSection {
	wsRows := make([]term.ShortcutInfo, 0, len(ws.commands))
	for _, cmd := range ws.commands {
		// The tab 1–9 commands carry no Label and are skipped.
		if cmd.Label == "" || !cmd.Shortcut.IsSet() {
			continue
		}
		wsRows = append(wsRows, term.ShortcutInfo{
			Label: cmd.Label,
			Keys:  cmd.Shortcut.String(),
		})
	}

	// Fall back to the package defaults when no pane is live (e.g. the last
	// shell exited but the page is still up).
	termRows := term.Shortcuts()
	if active := ws.ActivePane(); active != nil {
		termRows = active.Shortcuts()
	}

	secs := []helpSection{
		{title: "Workspace", rows: wsRows},
		{title: "Terminal", rows: termRows, opensColumn: true},
		{title: "Mouse", rows: ws.helpMouseRows()},
		{title: "Lists and search", rows: ws.helpOverlayRows()},
		{title: "Palette only", rows: ws.helpPaletteOnlyRows()},
		{title: "Session", rows: ws.helpSessionRows()},
	}
	// An empty section would print a header over nothing.
	out := secs[:0]
	for _, s := range secs {
		if len(s.rows) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// sectionUnits is a section's height in text lines: one per row plus the
// header line. The divider is sub-line height and is folded into
// helpHeaderExtra instead.
func sectionUnits(s helpSection) int { return len(s.rows) + 1 }

// packSections lays sections out in cols columns. With two columns and a
// section marked opensColumn, that section tops column two and the rest are
// shared between the columns to even their heights (packPinned). Otherwise
// sections keep their order (packContiguous).
func packSections(secs []helpSection, cols int) [][]helpSection {
	if cols == 2 {
		for i, s := range secs {
			if s.opensColumn {
				return packPinned(secs, i)
			}
		}
	}
	return packContiguous(secs, cols)
}

// packPinned puts secs[pin] first in column two and divides every other
// section between the two columns so the taller column is as short as
// possible. Order inside a column follows the input order. Ties go to the
// split that keeps the earliest sections in column one, so a page that is
// already even reads in its natural order.
//
// It tries every subset: with k free sections that is 2^k, and k is under ten.
func packPinned(secs []helpSection, pin int) [][]helpSection {
	free := make([]int, 0, len(secs)-1)
	for i := range secs {
		if i != pin {
			free = append(free, i)
		}
	}
	k := len(free)
	pinUnits := sectionUnits(secs[pin])

	bestMask, bestMax := 0, -1
	// Bit (k-1-j) set means free[j] goes to column one. Counting down from the
	// all-ones mask visits "earliest sections in column one" first, and the
	// strict < below keeps the first such mask among equals.
	for mask := 1<<k - 1; mask >= 0; mask-- {
		h1, h2 := 0, pinUnits
		for j, idx := range free {
			if mask>>(k-1-j)&1 == 1 {
				h1 += sectionUnits(secs[idx])
			} else {
				h2 += sectionUnits(secs[idx])
			}
		}
		if m := max(h1, h2); bestMax < 0 || m < bestMax {
			bestMask, bestMax = mask, m
		}
	}

	var c1, c2 []helpSection
	c2 = append(c2, secs[pin])
	for j, idx := range free {
		if bestMask>>(k-1-j)&1 == 1 {
			c1 = append(c1, secs[idx])
		} else {
			c2 = append(c2, secs[idx])
		}
	}
	return [][]helpSection{c1, c2}
}

// packContiguous distributes whole sections across cols, in order, so that the
// tallest column is as short as it can be. A section is never split: a title
// repeated over a continuation read as two different sections, and the reader
// could not tell that the second column finished the first one's list. The
// price is a less even balance when one section is much taller than the rest;
// the page scrolls for any overflow anyway.
//
// This is the linear-partition problem. The smallest column capacity that
// still fits every section in cols columns is found by binary search, then
// sections fill columns greedily to that capacity. Section counts are tiny,
// so the cost does not matter.
func packContiguous(secs []helpSection, cols int) [][]helpSection {
	if cols < 1 {
		cols = 1
	}
	// Bounds for the search: no column can be shorter than the tallest section
	// (it is never split), and one column holding everything is always enough.
	lo, hi := 0, 0
	for _, s := range secs {
		u := sectionUnits(s)
		lo = max(lo, u)
		hi += u
	}
	// fits reports whether greedy filling to capacity c needs <= cols columns.
	fits := func(c int) bool {
		used, n := 0, 1
		for _, s := range secs {
			u := sectionUnits(s)
			if used+u > c {
				n++
				used = 0
			}
			used += u
		}
		return n <= cols
	}
	for lo < hi {
		mid := (lo + hi) / 2
		if fits(mid) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}

	out := make([][]helpSection, 0, cols)
	cur := make([]helpSection, 0, len(secs))
	used := 0
	for _, s := range secs {
		u := sectionUnits(s)
		if used+u > lo && len(cur) > 0 {
			out = append(out, cur)
			cur, used = nil, 0
		}
		cur = append(cur, s)
		used += u
	}
	out = append(out, cur)
	for len(out) < cols {
		out = append(out, nil) // keep the result shape predictable
	}
	return out
}

// packedHeight estimates the rendered height of the tallest column.
func packedHeight(packed [][]helpSection, rowH float32) float32 {
	var maxH float32
	for _, col := range packed {
		var h float32
		for _, s := range col {
			h += float32(sectionUnits(s))*rowH + helpHeaderExtra
		}
		if h > maxH {
			maxH = h
		}
	}
	return maxH
}

// helpPanelWidth is the page body's content width for n columns.
func helpPanelWidth(n int) float32 {
	return float32(n)*helpColW + float32(n-1)*helpColGap
}

// helpColumns picks the widest layout the window can show: two columns by
// default, one only when the window is too narrow for two. Height does not
// pick the count — a short window scrolls instead. Returns the column count
// and the estimated content height, so the caller knows whether the body will
// scroll.
func helpColumns(secs []helpSection, ww, wh int, rowH float32) (int, float32) {
	wBudget := float32(ww) - 2*browserPad

	// n == 1 always fits: a too-narrow window falls back to one column and
	// scrolls. The width guard only applies from two columns up.
	n := helpMaxCols
	for n > 1 && helpPanelWidth(n) > wBudget {
		n--
	}
	return n, packedHeight(packSections(secs, n), rowH)
}

// helpView builds the whole shortcuts page. Like the theme browser it takes
// over the content area outright, so the panes are removed from the tree
// rather than covered: no OnDraw runs for them and no PTY resize is
// published — reopening finds them unchanged.
func (ws *Workspace) helpView(w, h float32) gui.View {
	theme := gui.CurrentTheme()

	// The dimensions come from the window; a NaN or Inf would propagate
	// through every Fixed size below and out into the layout. Fall back to a
	// size that still renders a usable page rather than trying to draw an
	// undefined one.
	if !finiteF32(w) || w <= 0 {
		w = browserListMinW
	}
	if !finiteF32(h) || h <= 0 {
		h = browserListMinW
	}

	// M6 is the mono style at SizeTextTiny+1; derive the line height from the
	// same size so a themed font shifts the column choice with it.
	rowStyle := theme.TextStyleCodeTiny
	headStyle := theme.TextStyleCodeTiny
	headStyle.Typeface = glyph.TypefaceBold
	rowH := (theme.SizeTextTiny + 1) * helpLineFactor

	secs := ws.helpSections()
	cols, _ := helpColumns(secs, int(w), int(h), rowH)
	packed := packSections(secs, cols)

	colViews := make([]gui.View, 0, len(packed))
	for _, col := range packed {
		c := tight(gui.FixedFit)
		c.Width = helpColW
		c.Spacing = gui.SpacingTight
		views := make([]gui.View, 0, len(col)*2)
		for i, s := range col {
			// A gap above all but the column's first header, so both columns
			// still start level under the title.
			if i > 0 {
				views = append(views, gui.Rectangle(gui.RectangleCfg{
					Sizing: gui.FillFixed,
					Height: helpSectionGap,
				}))
			}
			views = append(views, ws.helpHeader(s.title, theme, headStyle))
			for _, r := range s.rows {
				views = append(views, ws.helpRow(r.Label, r.Keys, rowStyle))
			}
		}
		c.Content = views
		colViews = append(colViews, gui.Column(c))
	}

	colsRow := tight(gui.FitFit)
	colsRow.Spacing = gui.SpacingPx(helpColGap)
	colsRow.Content = colViews

	// The title centers over the columns, not the page: title and columns
	// live in one fixed-width block (exactly as wide as the columns) that
	// is itself centered in the page with equal fills.
	block := tight(gui.FixedFit)
	block.Width = helpPanelWidth(cols)
	block.Spacing = gui.SpacingSmall
	block.Content = []gui.View{
		ws.helpTitle(headStyle),
		gui.Row(colsRow),
	}
	if about := ws.helpAbout(theme, helpPanelWidth(cols)); about != nil {
		block.Content = append(block.Content, about)
	}

	center := tight(gui.FillFit)
	center.Content = []gui.View{
		gui.Row(tight(gui.FillFill)),
		gui.Column(block),
		gui.Row(tight(gui.FillFill)),
	}

	// The body scrolls when the tallest column overflows the page (a short
	// window, or a future, much longer command list). The ID is stable so
	// the scroll position survives a rebuild.
	inner := tight(gui.FillFill)
	inner.ID = helpScrollID
	inner.Scrollable = true
	inner.ScrollMode = gui.ScrollVerticalOnly
	inner.Clip = true
	// Reserve the scrollbar's lane; the last column's key text runs to the
	// right edge, exactly where the thumb would otherwise land.
	inner.Padding = gui.NewPadding(0, scrollGutter(), 0, 0)
	inner.Content = []gui.View{gui.Row(center)}

	main := tight(gui.FillFill)
	main.Padding = gui.NewPadding(browserPad, browserPad, browserPad, browserPad)
	main.Spacing = gui.SpacingSmall
	main.Content = []gui.View{
		gui.Column(inner),
	}

	page := tight(gui.FixedFixed)
	page.Width = w
	page.Height = h
	page.Color = theme.ColorPanel
	page.Content = []gui.View{gui.Column(main), ws.helpFooter(theme)}
	return gui.Column(page)
}

// helpAbout renders the embedder's about lines below the shortcut columns:
// app name, version, build metadata, centered like the title. Nil when
// Cfg.About is empty, so the page shows no gap for it.
func (ws *Workspace) helpAbout(theme gui.Theme, width float32) gui.View {
	if len(ws.cfg.About) == 0 {
		return nil
	}
	style := theme.TextStyleSecondary
	// Small, not Tiny: the rows above use the mono style at Tiny+1, and the
	// about box at plain Tiny read as smaller than the table it sits under.
	style.Size = theme.SizeTextSmall
	style.Align = gui.TextAlignCenter
	lines := make([]gui.View, 0, len(ws.cfg.About)+1)
	for _, ln := range helpAboutDisplayLines(ws.cfg.About) {
		lines = append(lines, gui.Text(gui.TextCfg{Text: ln, TextStyle: style}))
	}
	if len(lines) == 0 {
		return nil
	}
	// Copy button: a floating text label pinned to the box's top-right corner.
	// A float takes no layout space, so the centered lines do not shift. Handy
	// for pasting version info into a bug report.
	copyStyle := theme.TextStyleSecondary
	copyStyle.Size = theme.SizeTextTiny
	btn := tight(gui.FitFit)
	btn.Float = true
	btn.FloatAnchor = gui.FloatTopRight
	btn.FloatTieOff = gui.FloatTopRight
	btn.FloatOffsetX = -helpAboutCopyInsetX
	btn.FloatOffsetY = helpAboutCopyInsetY
	btn.FloatZIndex = 998
	btn.Content = []gui.View{
		gui.Text(gui.TextCfg{Text: aboutCopyGlyph(ws.aboutCopied), TextStyle: copyStyle}),
	}
	btn.OnClick = func(ctx gui.EventCtx) {
		ws.copyAbout()
		ctx.Consume()
	}
	lines = append(lines, gui.Column(btn))
	// The box shrink-wraps the about text and is centered under the table. A
	// thin frame replaces the old divider rule. HAlign centers each line within
	// the widest one, so unequal lines stay centered like the title.
	box := tight(gui.FitFit)
	box.HAlign = gui.HAlignCenter
	box.Padding = gui.NewPadding(helpAboutPad, helpAboutPad, helpAboutPad, helpAboutPad)
	box.SizeBorder = gui.BorderThin
	box.ColorBorder = theme.ColorBorder
	box.Content = lines

	// Equal fills on both sides center the box across the table width.
	boxRow := tight(gui.FillFit)
	boxRow.Content = []gui.View{
		gui.Row(tight(gui.FillFill)),
		gui.Column(box),
		gui.Row(tight(gui.FillFill)),
	}

	// A fixed spacer above the box opens a gap well beyond the block's normal
	// row spacing, so the box does not read as one more table row.
	wrap := tight(gui.FixedFit)
	wrap.Width = width
	wrap.Content = []gui.View{
		gui.Rectangle(gui.RectangleCfg{Sizing: gui.FillFixed, Height: helpAboutGap}),
		gui.Row(boxRow),
	}
	return gui.Column(wrap)
}

// helpAboutDisplayLines drops empty lines and pads the longest ones with
// no-break spaces on both sides. The box shrink-wraps its widest line, so the
// padding makes room at the right edge for the floating copy button; padding
// both sides keeps the line centered. No-break spaces survive any trimming or
// wrapping the text widget might do. Length is counted in runes, which only
// approximates width in a proportional font, but a near-tie is harmless.
func helpAboutDisplayLines(about []string) []string {
	out := make([]string, 0, len(about))
	longest := 0
	for _, ln := range about {
		if ln == "" {
			continue
		}
		out = append(out, ln)
		longest = max(longest, utf8.RuneCountInString(ln))
	}
	pad := strings.Repeat("\u00a0", helpAboutCopySpaces)
	for i, ln := range out {
		if utf8.RuneCountInString(ln) == longest {
			out[i] = pad + ln + pad
		}
	}
	return out
}

// aboutText joins the non-empty about lines, one per line, for the clipboard.
func (ws *Workspace) aboutText() string {
	var b strings.Builder
	for _, ln := range ws.cfg.About {
		if ln == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(ln)
	}
	return b.String()
}

// aboutCopyGlyph is the copy button's face: a copy icon, or a checkmark for
// a moment after a click so the user sees the copy happened.
func aboutCopyGlyph(copied bool) string {
	if copied {
		return "✓"
	}
	return "⧉"
}

// aboutCopiedFor is how long the checkmark shows after a copy.
const aboutCopiedFor = 1500 * time.Millisecond

// copyAbout puts the about text on the system clipboard and flips the button
// to a checkmark. A timer flips it back; the timer fires off the main thread,
// so the state change goes through QueueCommand like every other gui touch.
func (ws *Workspace) copyAbout() {
	txt := ws.aboutText()
	if txt == "" {
		return
	}
	ws.w.SetClipboard(txt)
	ws.aboutCopied = true
	ws.refresh()
	// Restart-safe: a second click while the check shows just schedules a
	// second reset; the earlier one reverts a little early, which is harmless.
	time.AfterFunc(aboutCopiedFor, func() {
		ws.w.QueueCommand(func(*gui.Window) {
			ws.aboutCopied = false
			ws.refresh()
		})
	})
}

// helpFooter is the key-hint strip. The toggle chord is read from the live
// command table so a rebound toggle shows its real binding.
func (ws *Workspace) helpFooter(theme gui.Theme) gui.View {
	toggle := "toggle"
	for _, cmd := range ws.commands {
		if cmd.ID == "workspace.toggleHelp" && cmd.Shortcut.IsSet() {
			toggle = cmd.Shortcut.String() + " toggle"
			break
		}
	}
	bar := tight(gui.FillFit)
	bar.Padding = gui.NewPadding(8, browserPad, 8, browserPad)
	bar.Spacing = gui.SpacingMedium

	hint := func(s string) gui.View {
		return gui.Text(gui.TextCfg{Text: s, TextStyle: theme.TextStyleCodeTiny})
	}
	fill := tight(gui.FillFit)
	bar.Content = []gui.View{
		hint("Esc close"),
		hint(toggle),
		gui.Row(fill),
	}

	wrap := tight(gui.FillFit)
	wrap.Content = []gui.View{
		gui.Rectangle(gui.RectangleCfg{
			Sizing: gui.FillFixed,
			Height: 1,
			Color:  theme.ColorBorder,
		}),
		gui.Row(bar),
	}
	return gui.Column(wrap)
}

// helpTitle renders the page title: uppercase and centered, with no divider.
// Separate from helpHeader, which stays left-aligned with a divider for the
// section titles and the theme picker.
func (ws *Workspace) helpTitle(style gui.TextStyle) gui.View {
	style.Align = gui.TextAlignCenter
	titleRow := tight(gui.FillFit)
	titleRow.Padding = gui.NewPadding(3, 0, 1, 0)
	// Equal fills on both sides center the title: the text box hugs its
	// content, so Align alone has nothing to center within.
	titleRow.Content = []gui.View{
		gui.Row(tight(gui.FillFill)),
		gui.Text(gui.TextCfg{Text: "KEYBOARD SHORTCUTS", TextStyle: style}),
		gui.Row(tight(gui.FillFill)),
	}
	return gui.Row(titleRow)
}

// helpHeader renders a section label with a thin divider below. style is
// passed in so the help page can run tighter type than the theme picker,
// which shares this helper.
func (ws *Workspace) helpHeader(text string, theme gui.Theme, style gui.TextStyle) gui.View {
	headerRow := tight(gui.FillFit)
	headerRow.Padding = gui.NewPadding(3, 0, 1, 0)
	headerRow.Content = []gui.View{gui.Text(gui.TextCfg{Text: text, TextStyle: style})}

	col := tight(gui.FillFit)
	col.Spacing = gui.NoSpacing
	col.Content = []gui.View{
		gui.Row(headerRow),
		gui.Rectangle(gui.RectangleCfg{
			Sizing: gui.FillFixed,
			Height: 1.2,
			Color:  theme.ColorBorder,
		}),
	}
	return gui.Column(col)
}

// helpRow renders one "label … keys" line with the keys right-aligned.
func (ws *Workspace) helpRow(label, keys string, style gui.TextStyle) gui.View {
	fill := tight(gui.FillFit)
	row := tight(gui.FillFit)
	row.Content = []gui.View{
		gui.Text(gui.TextCfg{Text: label, TextStyle: style}),
		gui.Row(fill),
		gui.Text(gui.TextCfg{Text: keys, TextStyle: style}),
	}
	return gui.Row(row)
}
