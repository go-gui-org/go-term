# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- Smooth mouse-wheel scrolling. A notch still moves three rows, but the view
  eases there in about 200 ms. It is on by default. `smooth-scroll = off`
  (`Cfg.NoSmoothScroll`, `SetSmoothScroll`) restores the jump. Copy mode always
  jumps.
- Insert column and delete column (DECIC `CSI Pn ' }`, DECDC `CSI Pn ' ~`). They
  shift the columns from the cursor to the right margin on each row of the
  scroll region. (#354)
- Left and right margins (DECLRMM `CSI ? 69 h`, DECSLRM `CSI Pl ; Pr s`), so an
  application such as tmux can scroll one side-by-side pane without a redraw.
  Autowrap, CR, BS, tabs, cursor movement, origin mode, CPR, scrolling,
  insert/delete of lines and characters, and rectangle operations obey the
  margins. DECRQM and DECRQSS report them. While the mode is on, `CSI s` sets
  the margins instead of saving the cursor. A scroll limited to some columns
  does not add to scrollback and removes images that touch the area. A resize
  restores full width. (#352)

- The child environment sets `TIMG_PIXELATION=kitty`, so `timg` shows images and
  video with the Kitty protocol. Before, it fell back to sixel, and the libsixel
  debug text printed on every frame scrolled a video. A value already set in the
  environment is kept; `[env]` can change or remove it.

### Changed

- Bumped go-gui v0.101.0 → v0.103.0 and go-glyph v1.31.0 → v1.33.0. On macOS,
  the default UI font is now SF, and the focus ring shows for keyboard use only.
- **Drawing and parsing allocate and cost less.** A right-to-left row is
  reordered only when its text changes, text runs share memory blocks, and plain
  text skips the wide-character cleanup. On a 60x200 screen, a static frame
  drops from 195 to 16 allocations (4272 to 13 when every row is right-to-left,
  and 2.7x faster). Plain-text parsing is about 11-15% faster.
- **Heavy output and redraws use less CPU.** A line end or escape sequence after
  plain text no longer runs the grapheme segmenter, a scroll does not mark rows
  that are already dirty, and the draw passes reuse the text style of
  neighboring cells that look the same.

### Fixed

- A Kitty graphics query (`a=q`) for a file, temporary file or shared memory
  transmission now gets an error, not `OK`. go-term does not read these media.
  Before, `tg show` sent a file path and failed with `EINVAL: unsupported`. A
  client now sends the image data inline.
- Kitty Unicode placeholder images are visible on cells that have a background
  color. The cell fills painted over them, so an application such as diurnal
  showed blank areas. Transparent pixels show the cell background.
- The Kitty feature query (`a=q,e=T`) gets a reply that lists the supported
  keys. diurnal now selects the Kitty protocol automatically.
- The terminal keeps 192 Kitty virtual placements instead of 64. Older pictures
  no longer go blank in a long session.
- Sixel images no longer vanish when the client repaints the row or column next
  to them, such as a selection border in `diurnal`. The cell size is fractional
  but is reported in whole pixels, so an image could get one row or column more
  than the client meant.
- A selection now stays on its text when output scrolls the terminal. Before,
  the highlight stayed at the same screen position once the scrollback was full,
  on the alternate screen, inside a scroll region, or with scrollback off. The
  selection is cleared when its text is removed or torn apart.
- Insert and delete characters (`CSI Ps @`, `CSI Ps P`) no longer break a wide
  character that moves whole, such as one at the cursor after an insert.
- Video played with `timg` is faster and no longer piles up old frames. Before,
  timg used sixel in go-term by default.
  - Sixel: a sixel frame took 16 ms to decode, encode and write; it now takes
    3.5 ms, and allocates 37 KB instead of 9.5 MB. The decoder writes a run of
    pixels at once and sizes the image from the raster attributes. Image files
    are written with filter None and fast deflate.
  - Sixel: an opaque image removes the older images that it covers fully.
    Before, every frame stayed in the list and was drawn again on each frame, up
    to 256 images.
  - Kitty: after an image, the cursor now goes where kitty puts it: right of the
    image, on its last row. Before, it went to the row below the image. Each
    `timg -pk` frame then landed one row lower and scrolled the screen.
  - Kitty: a new transmission (`a=T`) with the same id on the same cells
    replaces the old placement. Repeated `a=p` placements are kept, as in kitty.
  - Kitty: with `q=2` (no reply), a PNG is written to disk as it came. Before,
    each frame was decoded and encoded again: 16 ms per 1280x768 frame, now 0.5
    ms. A PNG that is cut off or damaged is refused, and the image already
    stored under its id stays.

## [0.21.0] - 2026-12-01

### Added

- Drag a tab left or right to reorder tabs. The tab follows the pointer and the
  others slide aside to open a gap. A click without movement still selects the
  tab. (#347, #348)
- Drag a split divider with the mouse to resize panes. The pointer shows a
  resize cursor over the divider. The grab area is 6px wide, centered on the 1px
  line. (#346)
- `[font] disable-ligatures = on` turns off font ligatures (`liga`, `calt`,
  `clig`, `dlig`). Default is off, so ligatures stay on. Needs go-glyph v1.31.0
  with OpenType feature shaping. (#345)
- Help page shows Mouse gestures (drag, double/triple click, Alt-drag,
  Shift-click, Cmd/Ctrl-click, middle-click paste) and Session facts (theme,
  font size, shell PID, broadcast state, config path). The About box gains a
  copy button that copies the version lines to the clipboard. (#340, #341)

### Changed

- Help page defaults to two columns whenever the window is wide enough (window
  height no longer picks the count; a short window scrolls), frames the About
  block in a bordered box centered under the table, pins the Terminal section to
  the top of the second column, and never splits a section across columns. The
  "Palette only" and "Lists and search" sections are gone. (#339, #343)
- Bumped go-gui v0.100.1 → v0.101.0 and go-glyph v1.30.0 → v1.31.0 (#345, #349).

## [0.20.0] - 2026-11-27

### Added

- `workspace.Cfg.About` lists the lines shown below the shortcut columns on the
  help page (app name, version, ...). Empty (default) shows nothing. Falcon
  passes its app name, version, build date and commit there. (#337)

### Changed

- The keyboard-shortcut help is now a full-window page instead of a floating
  overlay. It takes over the content area like the theme browser: panes leave
  the tree (no redraws, no PTY resizes), with the sections in one or two
  side-by-side columns under a centered title. While it or the theme browser is
  up, structural tab/pane commands no-op and the tab bar is hidden; Esc and the
  toggle close the page. (#336)
- Falcon's About dialog is gone; the app name, version, build date and commit
  now render as centered lines below the shortcut columns on the help page, so
  there is one place for version info instead of two. (#337)
- Bumped go-gui v0.99.1 → v0.100.1 and go-glyph v1.29.2 → v1.30.0 (#334, #335).

### Fixed

- **IME pre-edit text no longer hides the text after the cursor.** The pre-edit
  strip was painted over the cells at the cursor, so the text it covered was not
  visible while the user composed. This looked like the IME typed over it. Now
  the rest of the line moves right to make room, as it does when the shell
  inserts the committed text.
- **The cursor covers all of a wide character.** On a CJK or emoji cell the
  block and underline cursors covered only the left column, so only half of the
  glyph was inverted. They now cover both columns. The copy-mode cursor does the
  same. While composing with an IME, the caret now takes the width of the
  pre-edit character it is on, not of the grid cell below it.
- **IME conversion shows the selected clause.** During multi-clause conversion
  the pre-edit strip had one thin underline from end to end, so it did not show
  which clause the candidate window was for. The clause that is being converted
  now has a thick underline, and the other pre-edit text keeps the thin one.
  This is how macOS, Windows and IBus show marked text. Also, a redraw during
  composition no longer allocates two new slices. (#326)
- **The caret no longer covers the selected IME clause.** During conversion the
  caret sat on the first cell of the selected clause and hid the start of its
  thick underline, so the clause looked one cell short. The caret is now hidden
  while a clause is selected, as on macOS and Windows. The candidate window
  still opens at the clause start. (#329)
- **A text field beside a Term takes keyboard input.** A click on a `gui.Input`
  in the same window as a focused pane moved focus to the field, but the pane
  took it back on the next rebuild, so every key went to the terminal. A pane
  now takes focus back only when focus is empty or was never its own since the
  last `SetFocused` change. After the user moves focus to another widget, the
  pane leaves it there and dims its cursor. A click on the pane, or
  `SetFocused`, gives the pane the keyboard again. (#323)
- **CJK characters fill their two cells.** A wide cell now reaches go-glyph with
  `TextStyle.CellWidth` set, so go-glyph sizes a CJK fallback font so that one
  ideograph is exactly two cells wide. Before, an ideograph filled only 80–85%
  of its box and a gap showed after each one. This applies to the text pass, the
  cursor, the copy-mode cursor and IME pre-edit text. Narrow cells stay as
  before, so box-drawing lines are not changed. go-glyph is bumped to v1.29.3,
  which has the fit (go-glyph#207). (#312)

## [0.19.3] - 2026-11-22

### Changed

- The macOS `.dmg` is now Apple-silicon only. go-gui dropped Intel Macs, so the
  amd64 half no longer links and there is nothing to fuse with `lipo`;
  `build-macos` builds arm64 only. The `.dmg` keeps its filename, and Linux and
  Windows still ship both architectures. (#320)

## [0.19.2] - 2026-11-22

### Fixed

- **A Term inside an ID-bearing container takes keyboard input (go-gui#1284).**
  A pane placed in a `gui.TabControl`, or in any container with an `ID`, did not
  respond to the keyboard. That ID joins the pane's focus ID (`tabs:term-1`),
  but `View` and `SetFocused` set focus with the bare leaf (`term-1`). No widget
  had that ID, so go-gui moved focus to the first tab stop on every rebuild.
  Focus now uses the effective ID. `View` builds its tree when go-gui generates
  it, so the ID resolves in the correct scope also when a parent's `Content`
  calls `tm.View(w)` directly. `FocusID` still returns the leaf; pass it through
  `Window.ResolveID` to address the pane. (#315)

### Changed

- Bumped go-gui v0.98.0 → v0.99.1 and go-glyph v1.28.0 → v1.29.2 (#317, #318).

## [0.19.1] - 2026-11-19

### Changed

- Bumped go-gui v0.97.0 → v0.98.0 and go-glyph v1.26.5 → v1.28.0 (#313).

## [0.19.0] - 2026-11-18

### Added

- `gotermrec` imports asciicast v2 (`import-cast`): external repros and demo
  libraries convert to .gtr for falcon replay and fixture capture. Markers are
  dropped with a warning, unknown event codes are skipped with a warning, and
  resize events are preserved as .gtr resize frames. Event timing is validated
  but not reproduced (recfmt stamps wall-clock deltas; frames land
  back-to-back).

### Fixed

- `term`: right and middle presses reach the program in the terminal again.
  go-gui v0.81.0 made a canvas's `OnClick` left-only, so the grid dropped every
  other button: right-click menus in terminal apps (ttt) did not open, middle
  button reports were lost, and middle-click paste did not work. The grid now
  uses go-gui's `DrawCanvasCfg.OnAnyClick`.
- `term`: a view scrolled back into history now stays on the rows being read
  while output streams in, as in other terminals. Before, it kept the same
  distance from the bottom, so the text slid up under the reader. A view at the
  bottom still follows output.
- `term`: scrolled-viewport frames resolve each row once and share the result
  across the BiDi scan and both text passes instead of re-calling `ViewCellAt`
  per cell (~8% faster on a 60x200 mid-history frame, allocations unchanged).
- `term`: ignore DEL (0x7F) in the ground state instead of routing it through
  the grapheme assembler, where it split clusters (e.g. dropping a combining
  mark that followed it). Cursor and cells are unchanged by DEL, as in xterm.
- `term`: narrow width-2 glyphs to one cell on a 1-column pane instead of
  leaving a continuation-less Width-2 head.
- Recordings, raw captures, and saved workspace state are now created owner-only
  (0600 files, 0700 directories). Files written by older versions keep their
  existing modes until re-recorded/re-saved.
- `term`: malformed Kitty-graphics diagnostics no longer print to stderr
  unconditionally; set GOTERM_DEBUG=1 to see them.
- Docs: `make prepush` description no longer claims the benchmark gate; README
  version pin bumped to v0.18.0; test commands use GOWORK=off.
- Docs: canonical GOTERM_* environment variable reference in
  docs/terminal-verification.md; architecture diagram covers action dispatch,
  program status, and workspace recording/overlay files.

## [0.18.0] - 2026-11-13

### Added

- `term`: jump to the last failed command (`term.jump-failure`) now draws a red
  box around the prompt and output of the command it jumps to. The box stays
  while you scroll. Typing, pasting or the start of a new command removes it.

- `term`: new action `term.jump-failure-next` (`Cmd+Ctrl+E`, `Ctrl+Alt+Shift+E`
  on Windows) jumps to the next newer failed command. After the newest failure
  it wraps to the oldest. It moves the same red box.

- `term`: while the failure box shows, `Enter` (`term.copy-failure`) copies the
  boxed prompt and output to the clipboard and returns to the prompt. It is not
  sent to the shell. With no box, `Enter` goes to the shell as before.

### Fixed

- `term`: pressing jump to the last failed command again now goes to the
  previous failure when the failures are on the live screen. Before, each press
  found the newest failure again, because a row on the live screen cannot be
  scrolled to the top of the view.

### Changed

- Bumped go-gui v0.92.0 → v0.96.0 and go-glyph v1.26.4 → v1.26.5 (#290, #291,
  #292, #293).

## [0.17.1] - 2026-10-23

### Fixed

- `term`: Kitty graphics now honor `o=z` (zlib-compressed payload). It was
  ignored, so ttt, which compresses every image, got no image or an error.
  Without `o=z` support, compressed bytes were also drawn as pixels when there
  were enough of them. The inflated size is capped at the size the image needs,
  so a small payload cannot expand to gigabytes.

- `term`: the pty winsize now carries the text-area size in device pixels
  (`ws_xpixel`/`ws_ypixel`). It was always 0, so children that read the cell
  size from `TIOCGWINSZ` turned image support off. ttt is one of them: it
  detected falcon as a Kitty graphics terminal but showed no images. A cell-size
  change at fixed rows and columns (font zoom, a display change) now also
  updates the winsize.

## [0.17.0] - 2026-10-22

### Added

- `Cfg.IdentityVersion` (also on `workspace.Cfg`) gives the embedder's own
  version. It goes in `TERM_PROGRAM_VERSION` and the XTVERSION reply.

### Changed

- `Cfg.Identity` now also names the terminal in the XTVERSION reply (`CSI > q`).
  Falcon reports `falcon 0.17.0` to tools such as ucs-detect, not `go-term 0.1`.
- The XTVERSION reply uses the `name version` form, not `name(version)`. The
  default is now `go-term 0.1`.
- Bumped go-gui v0.91.0 → v0.92.0 (#284).

## [0.16.2] - 2026-10-19

### Fixed

- The active tab now shows a working (`…`) or blocked (`?`) marker in the tab
  bar and in the window title when a program reports that state over OSC 7501.
  Claude Code removes its own title spinner when the terminal answers its OSC
  7501 query. Before, the active tab showed no marker, and a window with one tab
  has no tab bar. Thus nothing on screen showed that the program was working.
  Latched markers (bell, done, failed) stay on background tabs only.

### Changed

- Bumped go-gui v0.88.1 → v0.91.0 and go-glyph v1.26.3 → v1.26.4.

## [0.16.1] - 2026-10-12

### Fixed

- CJK and other composing input methods (IME) can type into the terminal again.
  go-gui started the input method only for widgets with a built-in text shape,
  and the terminal draws its text on a canvas, so the input method never
  started. The focused pane now sets go-gui's new
  `ContainerCfg.AcceptsTextInput`. Requires go-gui v0.88.1.

## [0.16.0] - 2026-10-11

### Added

- OSC 7501 program status protocol (spec revision 0.3). A child program can
  report its state (working, blocked, done, error) with one record per id. Each
  report replaces the record whole and is checked against the protocol's limits
  table; a report that fails any check is dropped. OSC 133 A and child exit drop
  working and blocked records; RIS drops all of them (#265).
- New public API: `ProgramStatus`, `ProgramState`, `Term.ProgramStatus` (a
  snapshot of the current records) and `Cfg.OnProgramStatus` (a coalesced hook
  with no data; read the snapshot when it fires).
- Smart selection. A double-click on a URL, file path, IP address, hex hash, or
  a quote mark selects that unit without the characters around it, so
  `(https://go.dev).` gives the URL and `--out=/tmp/x` gives the path. Other
  text still selects the plain word (#267).
- The workspace tab bar shows program status on background tabs: `?` blocked,
  `✗` error, `!` bell, `✓` done, `…` working. Done and error clear when the tab
  is opened.

### Changed

- Bumped go-gui v0.85.0 → v0.86.0 and go-glyph v1.26.1 → v1.26.2 (#263).
- Bumped go-gui v0.86.0 → v0.87.0 and go-glyph v1.26.2 → v1.26.3 (#274).
- Bumped golang.org/x/sys v0.48.0 → v0.49.0 and golang.org/x/text v0.42.0 →
  v0.43.0, plus the indirect golang.org/x/image v0.47.0 and goldmark v1.8.6.
- `ROADMAP.md` is removed. The v1.0.0 gate is tracked in #266 and backlog items
  are GitHub issues (#267–#271). The architecture diagram and version policy
  moved to `CONTRIBUTING.md`, and the pre-1.0 phase history moved to
  `docs/history/ROADMAP-v0.md`.

## [0.15.1] - 2026-10-05

### Changed

- Cursor blink repaints the canvas without a view rebuild or layout pass, so an
  idle blinking cursor costs less per tick (#261).
- Bumped go-gui v0.84.0 → v0.85.0 (adds `DrawCanvasCfg.VersionFn`, used by the
  blink repaint).
- Bumped the pinned golangci-lint to v2.14.0 (#259).

## [0.15.0] - 2026-10-01

### Changed

- Bumped go-gui v0.78.0 → v0.84.0 and go-glyph v1.25.2 → v1.26.1.
- Workspace panels, the palette, the theme browser and the help overlay take
  theme roles for spacing, radius and border, so they follow the theme. Gaps and
  corners snap to the nearest step, so they move by a few pixels: palette rows
  are 2 px apart (was 1), help columns 28 px (was 22), row corners 4 px (was 3).
  A 1 px panel border is `gui.BorderThin`, so it goes away under
  `Theme.WithBorders(false)`.
- macOS: right Option types what the keyboard layout prints (@, [, ], { and } on
  a German layout). Left Option stays Meta for readline's Alt+f, Alt+b and Alt+.
  keys.
- Alt on cursor, editing and function keys is sent in xterm's modifier form
  (Alt+Left is `CSI 1;3D`) instead of an ESC prefix.
- `Term.View` pads the pane 4pt on every side and the tab bar insets 4pt left
  and right (2pt around the tab separator), so the grid no longer slides under
  the macOS window outline with a hidden titlebar. Cell math and hit tests
  account for the inset.

### Added

- Mouse reports are sent in the legacy X10 byte encoding and the urxvt encoding
  (`?1015`), not only SGR (`?1006`). An application that enabled `?1000`,
  `?1002` or `?1003` without also enabling `?1006` previously got no reports at
  all. Not available on Windows builds whose ConPTY consumes the mouse mode sets
  — see `docs/terminal-verification.md`.
- `workspace.Cfg.ExtraCommands`: embedder window commands that join the built-in
  table, appear in the palette and help overlay, survive config reloads, and
  rebind by full ID. Falcon backs About (palette-only) and Settings (`Cmd+,`,
  opens the config file) with it.

### Fixed

- Windows: a character typed at a shell prompt could render one column to the
  left of where it belongs (`> i` drawn as `>i`), recovering on the next full
  repaint. The foreground pass coalesced a run of glyphs across a zero-valued
  cell that no wide character owns, so every glyph after it drew one column
  early.
- Alt+digit and Alt+punctuation sent nothing, and Alt+Shift+letter sent the
  lowercase letter.
- `Ctrl+Space`, `Ctrl+\`, `Ctrl+]`, `Ctrl+/` and `Ctrl+^` sent nothing.
  Ctrl+Delete and Ctrl+PageUp/PageDown sent the plain key.
- Kitty keyboard protocol: Alt chords were ESC-prefixed on top of their CSI u
  form. Plain Enter, Tab and Backspace were CSI u under flag 1. Release events
  were sent for keys the terminal kept (search bar, copy mode, shortcuts) and
  for unsent modifier presses. Cursor and function key releases used a different
  form than their presses.
- A mouse drag reported to an app (vim, tmux) and released outside the pane
  never sent its release.
- `?1016` pixel mouse reports were in points, not device pixels, so they were
  off by the display scale. Motion within a cell was not reported.
- A trackpad touch at the moment a coast was about to start could still start
  it.
- OSC 52 copies over about 3 KB were cut short on the clipboard, with no error.
  Copies up to 6 MB now arrive whole, and a larger one leaves the clipboard
  unchanged.
- After 4096 different OSC 8 hyperlinks, new links stopped working until
  `reset`. A full link table now drops the links no cell shows any more.
- OSC 110, 111 and 112 did nothing, so a program that changed the text,
  background or cursor color with OSC 10, 11 or 12 left them changed after it
  exited.
- Kitty graphics commands sent without an image id got a reply, which landed on
  the shell's command line as text. Placing an unknown image id now answers
  `ENOENT` instead of `EINVAL`.
- A CSI sequence with an intermediate byte the terminal does not know ran the
  plain command: `CSI 2 SP @` inserted blanks and `CSI 2 SP A` moved the cursor
  up. These are now ignored.
- The cursor position report ignored origin mode. It now counts rows from the
  top margin, as xterm does.
- The DECRQSS reply for `m` left out italic, dim, blink, conceal, strikethrough,
  overline, underline style and underline color.
- XTGETTCAP now reports `ech`, `ccc`, `initc`, `oc`, `flash`, and the Alt arrow
  keys (`kUP3` and the rest).
- Lowering the scrollback limit left prompt marks and images on the wrong rows,
  so jump-to-prompt landed below the prompt.
- After an erase (ED 0, ED 1, EL 0, or ECH up to the right edge), a window
  resize joined the erased rows onto the next line and moved its text down or
  right.
- With the cursor waiting to wrap after the last column, EL 0, ECH, ICH and DCH
  skipped the last cell and the next character still wrapped. They now act on
  the last column and cancel the wrap, as xterm does. `CSI g` in that state
  cleared no tab stop.
- DECCRA (copy rectangle) over a sixel or iTerm2 image left the image drawn over
  the copied text.
- A PTY read that moved only the cursor scheduled no frame, so the cursor stayed
  painted behind (backspacing over blank cells froze it on ConPTY until a real
  erase caught up). Cursor-only moves now repaint, DECTCEM and DECSCUSR dirty
  the cursor row on change, and the blink cycle re-phases on cursor moves so a
  moving cursor stays solid.
- New tabs inherit the source pane font size. Tab bar labels are vertically
  centered instead of flush to the top edge.
- Bidi selection anchors handle RTL boundaries and spans; early-wrap blanks
  carry wrap-pad so CJK copy skips padding; selection and copy work over
  main-screen history shown above the alt screen.
- Downloads publish by hard link so they never replace a file another program
  saved (rename fallback only where links are unavailable); workspace Save and
  downloads share one atomic temp-sync-rename writer, and quitting saves the
  last session from the live tab before teardown. Close waits briefly (about 2s)
  for a transfer in progress, then returns; no download callback or notification
  starts after Close begins.
- Clipboard and notification hardening: hint-copy of OSC 8 URLs carrying control
  bytes fails closed, empty OSC 9/777 notifications are dropped, and the
  download placeholder is verified after create.
- Grid, bidi, search, selection, clipboard and PTY review sweep: audit panics
  fixed across wrap, occlusion and link state, with allocation guards.

## [0.14.0] - 2026-09-21

- Migrate mono rungs to go-gui semantic text roles and bump go-gui v0.77.0 →
  v0.78.0.

## [0.13.0] - 2026-09-14

### Added

- `term.select-all` (`Cmd+A`) selects all text, including the scrollback buffer.
  On the alt screen it selects the visible screen only; in copy mode it expands
  the copy selection; with the Find bar open it still runs. The viewport does
  not move. Rebindable via `[keybindings]` like every other `term.*` action.

### Changed

- Scrolling no longer copies the screen. Screen rows live in slots addressed
  through a row map, so scrolls and insert/delete lines rotate the map and blank
  the exposed rows instead of moving every cell.
- Scrolled-off rows move to the scrollback ring by reference instead of by copy.
  The ring hands back its spare slot storage, so no cells move on a line feed.
- Unicode input is faster. Runs of CJK ideographs and Hangul syllables commit
  without a grapheme pass, Brahmic width checks return early without a lookup
  when no virama or mark is present, and interned cluster lookups no longer copy
  the bytes.
- The `falcon` About dialog follows the Ghostty layout. It names the app, shows
  Version / Built / Commit rows with the commit linked to GitHub, and links Docs
  and GitHub along the bottom. There is no OK button; Escape, Enter, and a click
  on the terminal behind it all close it.
- Bumped go-gui v0.74.0 → v0.76.1.

### Fixed

- Answer XTWINOPS character-geometry and state reports (CSI 11/13/15/18/
  19/20/21t). The missing CSI 18t reply stalled tools that reset with it,
  waiting out a read timeout after every screen clear.
- Free the scrollback ring slab as soon as scrollback is dropped or resized.
  Screen rows swapped in from the old slab no longer pin it, so lowering the cap
  or switching scrollback off shrinks the footprint at once.

## [0.12.0] - 2026-09-11

### Added

- The `falcon` example gains a Help menu with Show/Hide Shortcuts (Cmd+/, via
  the workspace command registry) and About. The app-menu About entry is omitted
  in favor of the Help one. Unstamped dev builds prefix the VCS/dev fallback
  with the release line, so About shows e.g. v0.12.0 (dev-1a2b3c4) instead of a
  bare hash. `releaseVersion` is test-guarded against the newest CHANGELOG
  entry.

### Security

- OSC 0/1/2 window titles are stripped of ASCII control bytes and capped at 512
  bytes before they are published. The title is the one OSC payload that leaves
  the terminal — it reaches the platform title bar and, through `Cfg.OnTitle`,
  an embedder's tab strip — so a child process could previously smuggle C0 bytes
  and up to 4 KB of text into both. Every other caller-visible OSC string was
  already sanitized or capped.
- Notification delivery puts `--` ahead of the `notify-send` and `osascript`
  positionals, so a child emitting OSC 9/777 with a leading-dash title or body
  cannot have its output parsed as delivery options (icon, urgency, or app-name
  spoofing). Notification titles go through `sanitizeOSCString` and bodies
  through a variant that keeps newline and tab, which `notify-send` renders.

### Changed

- The quit confirmation in the `falcon` example now defaults to "Yes", so Enter
  quits. The dialog is only reached after a deliberate quit gesture; Esc and the
  "No" button still cancel.

- Bumped go-glyph to v1.25.1 and go-gui to v0.74.0 (via v0.71.0–v0.73.0, which
  re-exports `DialogCfg.DefaultButton` and renames `UpdateWindow` to
  `InvalidateLayout` and `UpdateView` to `SetView`).

### Fixed

- Cmd+hover and Cmd+click open links again inside full-screen apps that read the
  mouse (Claude Code, `mdr`, anything using `?1002`/`?1003`). The motion report
  returned before hover resolution, so nothing highlighted, and the press report
  returned before the link-open path, so nothing opened. Cmd is now honored for
  both: the link under the pointer always resolves, and a Cmd+click is taken
  locally only when it lands on a link — every other click and every drag still
  goes to the child. Cmd carries no SGR modifier bit, so the child could not
  tell these clicks from plain ones in any case.

- Mouse drags report under `?1003` any-motion mode. Presses armed the drag
  report but motion events were dropped unless a mouse-tracking mode that
  includes drags was set, so a drag inside a `?1003` app never reached the
  child.

- The default (SGR 58-less) underline color follows dimmed, contrast-adjusted,
  and hovered text instead of the base foreground, so underlines stay legible on
  faded runs and visible against the hover highlight.

- Bounded the Kitty graphics stores that grew without limit. Re-transmitting an
  image id replaces its store entry and now releases the PNG the old entry owned
  (content-addressed files stay alive while another id shares them via a use
  count), and existing placements — on screen, parked, and virtual — retarget at
  the new file instead of orphaning or blanking. A full pending-chunk table
  evicts the oldest transfer with an error reply instead of refusing every new
  image for the life of the pane. `RIS` now clears the in-flight transfers,
  their buffered base64, the open slot, the image store with its files, and the
  OSC 8 link registry alongside the title stack, so `reset` recovers a pane that
  hit any of those caps. A Kitty-flags push past the 8-entry cap evicts the
  oldest entry instead of dropping the save while still ORing the flags in,
  which had shifted every later pop one level out; replacing an existing store
  id no longer evicts a bystander. `addMark` trims by copying down so the
  backing array stays at `maxMarks` instead of drifting and doubling.

## [0.11.0] - 2026-09-07

### Fixed

- `falcon.exe` no longer opens a console window behind the terminal. The binary
  is now linked `-H windowsgui`, which marks the PE as a GUI-subsystem image, so
  the Windows loader stops allocating a console for the process.

### Changed

- Release archives cover both architectures on every platform. amd64-only
  archives left arm64 Linux and Windows on ARM with nothing to download.
- The macOS download is one universal `.dmg`, fused with `lipo` from an arm64
  and an amd64 build. The previous build inherited the runner's architecture, so
  the `.dmg` would not run on an Intel Mac at all.
- Packaging moved into the Makefile, and the release workflow calls the same
  targets, so a release can be rehearsed with `make release` before the tag is
  pushed.
- CI no longer installs SDL2, FreeType, HarfBuzz, Pango or fontconfig, and no
  longer sets up an MSYS2 toolchain. The build is cgo-free on Linux and Windows:
  the ConPTY layer is pure-Go syscalls, go-glyph shapes in pure Go, and go-gui
  reaches GL through purego. None of those packages had a caller.

## [0.10.0] - 2026-09-02

### Added

- Cursor appearance is now a user setting. `[general] cursor-style` (`block`,
  `underline`, `bar`) and `cursor-blink` set the cursor a pane starts with and
  the one `reset` returns to; `cursor-lock` makes go-term ignore an
  application's `DECSCUSR`, pinning both. All three are also rows in the command
  palette, applied to every open pane for the session. `term.Cfg` gains
  `CursorStyle`, `CursorLocked`, and the live setters `SetCursorStyle`,
  `SetCursorBlink`, `SetCursorLocked`.
- Pane activity indicators: `term` now reports bells and OSC 133 command ends
  via `Cfg.OnActivity` / `ActivityKind`, and notifies command completion for
  background panes (`Cfg.NotifyAfter` / `SetNotifyAfter`) without synthesizing
  window focus events.
- `falcon`: soft heap limit to bound RSS after heavy sessions; `GOTERM_PPROF`
  profiling hook that keeps symbols when stripping.

### Changed

- **Breaking:** `term.Cfg.CursorBlink` is now a `bool` rather than a `*bool`,
  and seeds the cursor instead of overriding the application. The "override"
  half of the old pointer moved to the new `CursorLocked`, which covers shape
  and blink together. `nil` becomes `false`; `*true` becomes
  `CursorBlink: true, CursorLocked: true`.
- The internal `cursorShape` type is now the exported `term.CursorStyle`, so the
  configured value and the grid state are one type.
- `falcon` keeps config and workspace state under `~/.config/falcon` rather than
  `~/.config/go-term`.
- Blink, auto-scroll, and momentum tickers park when idle to reduce CPU/wakeups.
- Dependencies: go-gui v0.59.2 → v0.66.1, go-glyph v1.20.1 → v1.24.0
  (single-method `View`, per-scope IDs, and related API migrations).

### Fixed

- Bottom-margin scroll regions now correctly feed scrollback.
- Cmd-hover hyperlink highlight appears without requiring a mouse move.
- Mouse scroll coast velocity uses the latest sample instead of the first.
- Windows: ConPTY now measures text by grapheme cluster.

### Security

- URL-open injection fix; third-party GitHub Actions pinned by SHA with
  least-privilege release token.

### Build

- macOS app bundle signs via `SIGN_IDENTITY` (go-gui #303).
- `make prepush` local validation gate added.

## [0.9.0] - 2026-08-12

### API freeze

v0.9.0 fixes the public surface that v1.0.0 will inherit. Every exported symbol
now has a deliberate reason and a complete doc comment; what had no external
consumer is unexported. This is the release to build against — the intent is
that v1.0.0 (when go-gui reaches it) changes nothing here except removing the
remaining deprecation shims.

**Unexported in `term`:** `DefaultColor` (internal packed-color encoding).
`Fixture`/`CaptureFixture` stay public but are explicitly marked test
infrastructure with no compatibility guarantee.

**Unexported in `term/workspace`:** `Tab`, `SplitDir`/`SplitVertical`/
`SplitHorizontal`, and the keyboard-command methods an embedder never called —
`AddTab`, `CloseTab`, `ClosePane`, `SplitPane`, `NextPane`, `PrevPane`,
`GoToTab`, `MoveTabLeft/Right`, `NextTab`, `PrevTab`, `FocusPane`, `ToggleHelp`,
`TogglePalette`, `ToggleThemeBrowser`, `ToggleRecording`, `ToggleBroadcast`,
`Broadcasting`, `ReloadConfig`. The workspace keeps `Workspace`, `New`,
`Restore`, `Close`, `View`, `Cfg`, `Save`, `DefaultWorkspacePath`,
`DefaultConfigPath`, `LiveTermCount` and `ActivePane` (the last two because
falcon, the reference embedder, uses them).

**`RunAction` reaches every action.** It dispatches through a real
`Action → handler` table instead of synthesizing the action's chord, so an
action a user unbinds from the keyboard is still invocable from a command
palette. The copy-mode, search-bar and alt-screen mode gates move into the
dispatch path, byte-for-byte the same rules the keyboard applies; the copy-mode
key handlers now share one operation table with direct dispatch, so the two
cannot diverge.

### Added

- `term`: `GOTERM_LATENCY` keystroke-to-frame instrumentation. Set it to `1` (or
  to a sample-batch size) and every 25 keystrokes logs percentiles for the spans
  a keystroke passes through: `key→echo` (the child's round-trip), `echo→wake`
  (reader goroutine to the main thread picking the repaint up), `wake→paint`
  (the frame itself), and their total, alongside how long `onDraw` ran and how
  many PTY reads landed while the keystroke was outstanding — a shell echo is
  one, a full-screen TUI frame is many, and each one takes `grid.Mu`. Plus
  go-gui's own view-generation / layout / render-build split when the embedder
  enables `WindowCfg.Timings` (falcon does so under the same variable). Off by
  default and inert when off. It measures up to the end of `onDraw` only — GPU
  submit, compositor and vsync are invisible from inside the process and add
  another 8–17 ms on a 60 Hz display, so the numbers are a lower bound.
- `term`: `[env]` section in the config file plus `Cfg.Identity`: the host
  terminal's identity variables are scrubbed from each child's environment and
  `TERM_PROGRAM` names this terminal (`go-term`, or whatever the config says),
  so image-picking apps (yazi, superfile) choose a protocol go-term actually
  speaks.
- `term/workspace`: **Cmd+S saves the workspace.** New `workspace.save` command
  bound to Super+S (rebindable like every command); it writes the layout to the
  new `Cfg.SavePath` field, falling back to the default workspace path. Falcon
  sets `SavePath` to its effective save target, so Cmd+S and quit save to the
  same file.
- `falcon`: window icon and `WM_CLASS` on Linux/Windows; release workflow with
  packaging and a Homebrew tap.

### Changed

- **BREAKING: event callbacks take a single `gui.EventCtx`.** Bump go-gui
  v0.51.1 → v0.59.0. `(*gui.Layout, *gui.Event, *gui.Window)` becomes
  `func(gui.EventCtx)`, exposing the three as `ctx.Layout`, `ctx.Event` and
  `ctx.Window`; go-gui then migrated to the one-event rule (v0.55.0), removed
  `Padding` self-flags and `SomeP` (v0.57.0), and shipped per-scope IDs and
  debug categories (v0.56.0). `go-glyph` follows to v1.20.0. Migration guides
  for the go-gui side live in go-gui's `docs/`.
- **Consume-class callbacks are handled by default.** `OnClick` and `OnChar` are
  marked handled by dispatch before the callback runs. The help and palette
  backdrops gained an explicit `ctx.Bubble()` on their window-edge guard: that
  path exists so a resize drag starting near the window edge is not mistaken for
  a click-outside-to-dismiss, and it has to keep passing the press through
  rather than swallowing it.
- `term`: `Fixtures`-class recording bytes now stream through the same
  frame-boundary batching as glyph uploads — go-glyph v1.18.3 fixed a
  one-frame-lag that uploaded the whole atlas page per draw call, turning any
  glyph-cold frame (scrolling into scrollback rows the screen never painted)
  into GB-scale main-thread texture uploads (measured 355 ms per frame for 1500
  fresh glyphs; frame-boundary batching costs 17 ms / 43 MB).

### Fixed

- `term`: mouse-wheel scrolling was far too slow on Windows and Linux, and
  mismatched Ghostty on retina displays. A wheel delta is now measured in lines
  and scaled by the cell height (and the retina sensitivity matched), so one
  reported line moves exactly one grid row and a notch travels three — the xterm
  / kitty / Windows Terminal convention.
- `term`: Super+Shift+V paste no longer types a trailing `V` on Linux (the synth
  char event duplicated the paste).
- `term`: Windows pty teardown is bounded, so a live child cannot hang `Close`.
- `term`: the bottom-row background only bleeds when the row is uniform.
- `term`: cell origins snap to the device pixel grid, eliminating half-pixel
  seams on scaled displays.
- `docs`: `config.md` listed only the `Cmd` chord for every `workspace.*`
  command, so a Windows user reading the table saw shortcuts that cannot fire
  there — Super is OS-reserved and the defaults are remapped. Both forms are now
  listed, matching the `term.*` table.

## [0.7.0] - 2026-08-04

### Added

- `term`: SGR 53 / 55 overline. The rule is drawn in the text color, since SGR
  58 defines an underline color only. `attrOverline` sits below `attrProtected`,
  so SGR 0 clears it and the `attrVisual` blank-cell fast paths count an
  overlined space as non-blank.

- `docs`: "Known Omissions" section in `docs/terminal-verification.md`,
  recording that xterm's `modifyOtherKeys` is deliberately unimplemented because
  the Kitty Keyboard Protocol supersedes it — what it costs, and what evidence
  would reverse the decision. No behavior change; the sequences were already
  discarded, and now a test pins that they stay inert rather than leaking into
  SGR.

- `term`: `BundledThemes()` returns the 602 color themes go-term now ships — 473
  dark, 129 light — generated from the Ghostty-format schemes in
  [mbadolato/iTerm2-Color-Schemes](https://github.com/mbadolato/iTerm2-Color-Schemes)
  (MIT) into an embedded table and decoded on first use. Regenerate with
  `go run ./term/genthemes`; the full name list is in `docs/themes.md`.

- `workspace`: full-window theme browser on `Cmd+Shift+T`, replacing the old
  floating picker. It takes over the pane area instead of dimming it behind a
  scrim — the scrim made a theme impossible to judge while choosing it — and
  brings its own preview: the theme's 16 ANSI colors and a block of sample
  terminal output rendered on that theme's own background. Type to filter (a
  leading `dark:` or `light:` narrows by character), arrows and PageUp/PageDown
  move, `Enter` applies, `Escape` clears the filter and then cancels.

  The preview is deliberately more than a color chart, because a chart cannot
  answer the questions people actually have about a theme: the 16 ANSI swatches
  are labelled with the indices applications name them by, a short
  syntax-highlighted Go file exercises the keyword/string/number/type/comment
  slots an editor or `bat` reaches for (with one selected range, since the
  selection tint is derived and so cannot be guessed from the swatches), and a
  paragraph of prose plus a row of bold/italic/underline/dim/reverse shows
  whether the theme is readable for an hour rather than for a glance. It is all
  drawn in the pane's own font at the pane's own size.

- `term`: `Theme.SelectionBG()` returns the highlight background a theme gives
  ordinary selected text, for an embedder drawing chrome that has to match what
  the pane paints. Shares its blend with the per-cell draw path, so the two
  cannot round differently. Cancelling restores the theme that was active when
  the browser opened, which the old picker could not do: it applied on every
  arrow press and Escape simply stopped.

- `term`: Kitty Graphics Protocol Unicode placeholder placement — `U=1` (#118).
  An image sent that way creates a _virtual_ placement: it consumes no cells,
  blanks nothing, and does not move the cursor. It appears wherever the
  application later prints U+10EEEE placeholder cells, whose foreground color
  names the image, underline color the placement, and combining diacritics the
  tile. That is the only mode that survives being drawn inside a scrolling or
  layout-managed widget, because the terminal follows the cells rather than an
  absolute rectangle — yazi, tmux passthrough and the TUI image libraries all
  rely on it. Placeholder cells copy as blanks and never render their own
  character. Also honors `c=`/`r=` on ordinary placements: the image is scaled
  into the requested cell rectangle, and giving only one of the two derives the
  other from the aspect ratio.

- `term`: OSC 133 shell integration now uses the exit status shells report in
  `OSC 133;D;<exit>` (#103). `term.jump-failure` (`Cmd+Shift+E`) scrolls to the
  most recent command that exited non-zero — repeated presses walk back through
  older failures and wrap — and each failure gets a red tick in the scrollbar
  track so one buried in a long build log is findable by eye.
  `term.select-output` (`Cmd+Shift+O`) selects exactly the output region of the
  command under the cursor and enters copy mode with that selection live, ready
  for `y` or `Cmd+C`; on a fresh prompt it selects the previous command's
  output. Both are no-ops on the alt screen, and a command whose shell reported
  no exit status never counts as a failure. See `docs/config.md`.

- User config file covering fonts, theme, terminal settings and Term-level
  keybindings (#94). The existing INI at `~/.config/go-term/config` gains
  `[font]` (`family`, `size`) and `[general]` (`theme`, `scrollback`, `bell`,
  `scrollbar`) sections, and `[keybindings]` entries are now namespaced
  `term.<action>` or `workspace.<command>` — a bare key still means
  `workspace.`, so existing files keep working. `none` unbinds an action so the
  key reaches the child process. Collisions are detected across both namespaces,
  because go-gui's global commands outrank the widget's key handling and would
  otherwise shadow a `term.*` binding silently. `Cmd+Shift+,`
  (`Workspace.ReloadConfig`) re-reads the file and applies it to every live
  pane; a setting removed from the file reverts to the embedder's default. Parse
  errors are logged per line and never wedge the app. See `docs/config.md`.
- `term`: live setters for settings that `Cfg` previously fixed at construction
  — `SetTextStyle`, `SetScrollbackRows`, `SetBellMode`, `SetScrollbarWidth` —
  plus `ParseAction` for resolving an action name from a config file.
  `SetTextStyle` clears the runtime font zoom (an absolute size that would
  otherwise outrank the new configured one); `SetScrollbackRows` trims stored
  history immediately when shrinking rather than waiting for eviction.

- OSC 1337 `File=` downloads and real argument parsing (#75). The iTerm2
  sequence now carries file transfers (`inline=0`, as sent by `imgcat -d` and
  `it2dl`) in addition to inline images. Transfers are opt-in: embedders set
  `Cfg.OnDownload` to handle the bytes themselves, or `Cfg.DownloadDir` to use
  the built-in writer, which saves with `0600` permissions, suffixes name
  collisions (`report (1).pdf`) instead of overwriting, and reports the saved
  path through the existing notification path. Both unset — the default — leaves
  downloads disabled, so untrusted terminal output cannot create files. `falcon`
  opts in with `~/Downloads`; `workspace.Cfg.DownloadDir` passes the choice
  through.

  The `File=` key list is now parsed rather than substring-matched, so `width`
  and `height` (`N` cells, `Npx`, `N%`, `auto`) and `preserveAspectRatio`
  finally affect inline image size — `imgcat -W 40` renders at 40 columns
  instead of the image's natural size. `name` is base64-decoded and sanitized to
  a bare filename; path separators, traversal names, and control bytes cannot
  escape the download directory.

- Session recording and replay (#74). `falcon --record <file.gtr>` records the
  starting pane, `Cmd+Shift+R` toggles recording on the focused pane (marked by
  a `● REC m:ss` pill), and embedders get `Cfg.RecordPath`,
  `Term.StartRecording`, `StopRecording`, and `Recording`. Recordings capture
  pty output with timing plus grid resizes; keystrokes only when
  `Cfg.RecordInput` is set.

  `falcon --replay <file.gtr>` plays one back through a real `Term` — the
  parser, renderer, scrollback, selection, and search are the production ones,
  so a recording reproduces a rendering bug rather than describing it. Space
  pauses, `+`/`-` change speed, `.` steps a frame, `0` restarts.

  The `.gtr` container (`internal/recfmt`) is a JSON header line followed by
  `kind + delta-µs + length + raw bytes` frames. Payloads are never transcoded,
  so malformed UTF-8 — the byte sequences most worth reporting — survives the
  round trip; asciicast v2, whose events are JSON strings, cannot carry it and
  is therefore an export target rather than the storage format. Recording costs
  no allocations per frame and one write syscall.

  New `gotermrec` tool: `info`, `cat` (raw bytes — the `GOTERM_CAPTURE`
  workflow), `play` (timed playback in any terminal, no GUI), `fixture` (a
  replay fixture via `CaptureFixture`), and `export -cast` (asciicast v2, with a
  per-frame warning wherever bytes had to be replaced).

- DECSCA character protection and the VT420 rectangular area operations (#71):
  DECSCA (`CSI Ps " q`), the selective erases DECSEL (`CSI ? Ps K`), DECSED
  (`CSI ? Ps J`) and DECSERA (`CSI … $ {`) that honor it, plus DECERA (`$ z`),
  DECFRA (`$ x`), DECCARA (`$ r`), DECRARA (`$ t`), DECCRA (`$ v`) and the
  DECSACE extent selector (`CSI Ps * x`). DECRQSS answers `"q` and `*x`.
  Protection follows the DEC rule: only the selective erases skip a protected
  cell — ED/EL/ECH, scrolling and ordinary writes do not. DA1 still reports
  VT100 level, so applications that gate rectangle support on a VT420 device
  attributes reply will not use these.

- ECH (`CSI Ps X`, erase characters) — previously parsed and dropped. TUIs that
  paint split-pane layouts use it to clear a bounded span without `EL` wiping
  the panes sharing the row.
- CHT (`CSI Ps I`) and CBT (`CSI Ps Z`) tab navigation.
- `COLORTERM=truecolor` in the child environment (Unix and Windows). The widget
  renders 24-bit color, but `TERM=xterm-256color` alone only promises the
  palette, so TUI toolkits were quantizing truecolor output.

### Changed

- `term`: `deriveOverlay` now enforces the contrast floors the overlays are
  meant to keep, rather than reaching them by blend fractions that had been
  tuned by eye against a handful of dark themes. Measured against the full
  corpus, 36 of 602 themes produced chrome that washed out — a scrollbar thumb
  or a failure tick indistinguishable from the background — because no fixed
  percentage survives a mid-gray or saturated background. The visual-bell wash
  also derives its peak alpha per theme now: on a saturated mid-luma background
  (Hot Dog Stand, C64) even a pure white wash at the old alpha could not
  register. 5 of 602 themes need that; the rest are unchanged.

- `workspace`: theme selection is keyed by name rather than by `term.Theme`
  value. The bundled corpus contains distinct themes sharing an identical
  palette, so a value match could resolve to the wrong entry — putting the
  browser's checkmark on the wrong row and saving a theme name the user never
  chose.

- `workspace`: a pane's `term.Cfg.Themes` now carries only the selected theme.
  `term` reads element 0 and nothing else, so handing each pane a copy of the
  whole list cost a 602-entry copy per pane for one lookup.

- `term`: the configured font size (`Cfg.TextStyle.Size`, `SetTextStyle`) is now
  clamped to the same 4–72 pt bounds the zoom path already enforced, so no
  caller has to re-derive the limits.

- The OSC 1337 payload cap rose from 4 MiB to 32 MiB of base64 (~24 MiB of file
  data) to leave room for real downloads (#75). A payload that exceeds it is now
  dropped outright instead of silently truncated, and the enlarged accumulator
  is released after each sequence rather than pinned for the parser's lifetime.

### Removed

- `term`: the 16 predefined theme variables other than `DefaultTheme`
  (`GruvboxTheme`, `NordTheme`, `SolarizedDarkTheme`, `DraculaTheme`,
  `CatppuccinMochaTheme`, `TokyoNightTheme`, `MonokaiTheme`, `OneDarkTheme`,
  `RosePineTheme`, `KanagawaTheme`, `AyuDarkTheme`, `EverforestTheme`,
  `GitHubDarkTheme`, `SolarizedLightTheme`, `GitHubLightTheme`,
  `CatppuccinLatteTheme`). Every one is superseded by a corpus entry, and
  keeping both meant two sources of truth for the same theme name.
  `DefaultTheme` stays: it seeds the 256-color table's legacy index fallback and
  is what a grid uses when `Cfg.Themes` is empty.

  **Existing configs keep working.** The old _names_ still resolve —
  `theme = Tokyo Night` finds `TokyoNight`, `Solarized Dark` finds
  `iTerm2 Solarized Dark`, and so on — for both the config file and saved
  workspaces.

- `term`: `ThemeMenuItems`. go-term has no right-click menu; this was a helper
  for an embedder to feed `gui.ContextMenu` and had no callers, and its only
  natural argument now would build a 602-item menu.

- `workspace`: `CycleTheme`. No keybinding, no command, no callers, and "advance
  to the next of 602 themes" is not a usable operation. The theme browser
  replaces it.

### Fixed

- `term`: OSC 133 marks, the selection, and graphics origins no longer drift off
  their text when a window resize re-wraps content (#103). All three were
  shifted by the flat scrollback-depth delta, which is wrong as soon as a
  logical line re-wraps into a different number of physical rows — everything
  below it moved by the accumulated difference. They now re-map through the
  re-wrap itself, reusing the same logical-line mapping the cursor already used.
  Visible as prompt jumping landing on the wrong row after resizing a window
  with wrapped output in scrollback.

- Windows: the tail of a session's output is no longer truncated when the shell
  exits. ConPTY's output pipe is fed by conhost from its own process,
  asynchronously, so bytes the child had already produced could still be in
  flight when its process object signalled — and the child-exit path closed the
  read end at exactly that moment, discarding them. The last command's output
  vanished roughly half the time. The console and input pipe still go down on
  child exit, but the output read end now stays open so the reader drains to a
  natural EOF, with a bounded grace period as a backstop.
- IL (`CSI Ps L`) and DL (`CSI Ps M`) no longer move the cursor to column 0.
  xterm, wezterm and tmux all preserve the column; homing it made every
  following write on the row land at the wrong offset. Together with the missing
  ECH and CBT above, this left stale text across the screen in cell-diffing TUIs
  (charmbracelet/crush).
- A synchronized-update frame that completed mid-chunk is now painted
  immediately when the application has already opened the next block but has not
  written into it — the common `ESU BSU` boundary a pty read lands on.
  Previously that frame waited for the next read or the 500 ms watchdog. A block
  that has started writing still suppresses the repaint, so no half-drawn frame
  is shown.

## [0.6.0] - 2026-07-19

### Added

- Expand XTGETTCAP capability table to the full xterm-256color subset, improving
  capability queries for `tput`, `vim`, and other terminal programs (#53).

### Changed

- Hyperlink hover recolor and pointing-hand cursor are now gated on Cmd being
  held, matching the activation model (#54).
- Reuse SetGeom backing store and arena-carve reflow rows to reduce allocations
  during resize and scrolling (#55, #56) (#57).
- Bump go-glyph to v1.17.3 and go-gui to v0.40.0 (#58).

## [0.5.0] - 2026-07-17

### Added

- Mode 2026 synchronized-update watchdog with a 500 ms timeout that force-ends a
  block whose end never arrives (#50).
- Dedicated PTY resize goroutine (`resizeLoop`) for responsive resize that
  doesn't stall the reader (#49).
- `GOTERM_CAPTURE` debug tee that records each PTY's raw output to
  `<prefix>-<seq>.bin` for offline replay and debugging (#49).
- `lockMouse`/`unlockMouse` helpers on `Term` (#42).
- Multi-tick SGR mouse wheel reports with `ScrollPrecise`-based
  wheel-vs-trackpad detection (#37).
- **Windows support** via ConPTY backend (#19): `ptyIO` interface with split
  Unix/Windows PTY implementations (#17), platform-aware shortcut modifiers
  (#20), and toast notifications (#23).
- `ExitWhenLastShellExits` workspace option (#14).
- `Cmd+=`/`Cmd+-` keyboard shortcuts to adjust font size by 0.25 pt (#13).
- Tab reordering via `Cmd+Alt+[` / `Cmd+Alt+]` (#12).

### Fixed

- Cancel drag on window resize; guard the help-dialog backdrop from edge clicks
  (#46).
- Mouse-selection off-by-one when the canvas is vertically offset by a tab bar
  (#34).
- `posToCell` row mapping when smooth-scrolled (ViewSubPx) (#29).
- Clear scrollback on CSI 3 J (#30).
- Mouse reporting-drag coordinate offset when canvas is offset (#42).
- Fall back to `$HOME` when the saved CWD directory no longer exists.
- Brahmic akshara cell width: virama fusion, Mc marks, and dangling virama are
  now sized correctly.
- Benchmark regression gate: `ns/op` is advisory-only; the hard gate checks only
  `allocs/B-op` (#7).

### Changed

- Help dialog: headings and key labels use the default text color; sections
  separated by thin dividers (#45).
- Inactive tab title text is dimmed to distinguish active from inactive tabs
  (#35).
- Scrollbar now has hover brightness, click/drag, and an edge inset (#33); the
  thumb is clamped to a minimum pixel height (#31).
- Mouse-wheel scroll sensitivity reduced from 15 to 5 rows (#32).
- Scroll momentum decay shortened (#36).
- Selection boundaries use half-open intervals (#30).
- Renamed `examples/demo` to `examples/falcon` (#16); consolidated the
  font-family constant (#26).
- Compressed ROADMAP from 606 to 135 lines.

## [0.4.0] - 2026-06-28

### Added

- Fuzz testing for parser input on PRs that touch parser files.
- Benchmark regression gates with a zero-allocation hard gate for the
  foreground-pass hot path.
- Conformance smoke tests for vttest-parity VT/xterm edge cases.
- Whole-app replay fixtures covering tmux, paste, graphics, BiDi, and mouse.
- `script2fixture` tool for capturing replay fixtures from `script(1)`
  typescripts.
- Emoji fill their reserved cell box at any DPI via go-glyph's `EmojiBoxWidth`
  hint (requires go-gui v0.29.0 / go-glyph v1.12.0).

### Fixed

- Grapheme clusters split across a PTY read boundary (e.g. a ZWJ emoji at the
  4096-byte edge) are no longer committed as broken pieces; the trailing,
  still-growing cluster is carried to the next read and flushed when the input
  burst drains.

## [0.2.0-rc.1] - 2026-05-30

### Added

- **256-color and 24-bit truecolor** (`CSI 38;2;r;g;b m` / `CSI 38;5;n m`).
- **Scrollback ring buffer** with mouse wheel, PgUp/PgDn, and pixel-perfect
  sub-row scrolling with two-phase momentum deceleration.
- **Text selection** with content-relative coordinates that survive scroll and
  resize; clipboard copy/paste (`Cmd+C`/`Cmd+V`); OSC 52 clipboard write
  (opt-in).
- **Alt screen** (DECSET 47 / 1047 / 1049); scrollback suppressed while active.
- **Scroll regions** (DECSTBM), IL/DL/ICH/DCH, and IND/RI.
- **OSC protocol**: window title (0/1/2), CWD (7), hyperlinks (8; Cmd+click
  opens browser), desktop notifications (9/777), dynamic colors (10/11/12),
  clipboard (52), semantic shell marks (133), iTerm2 inline images (1337).
- **Mouse reporting**: X10 (`?1000`), button-event (`?1002`), any-motion
  (`?1003`), SGR encoding (`?1006`), SGR-Pixels mode (`?1016`).
- **Cursor styles** (DECSCUSR): block, underline, bar; steady or blinking;
  `Cfg.CursorBlink` override.
- **Extended SGR**: italic, dim, strikethrough, extended underlines
  (double/curly/dotted/dashed with per-cell color via `CSI 58`).
- **East Asian Wide characters** and ZWJ combining marks via `uniseg`.
- **Logical line reflow** on window resize.
- **Kitty Keyboard Protocol** (`CSI u`) with key-release events and left/right
  modifier distinction.
- **Search in scrollback**: `Cmd+F` literal, `Ctrl+R` regex; match highlighting;
  `Enter`/`Shift+Enter` cycling.
- **Color themes**: `Theme` struct with 16 ANSI colors + default fg/bg; runtime
  switching; bundled Gruvbox, Nord, and Solarized Dark.
- **Sixel graphics**: 256-register color, RLE, up to 4096×4096 px.
- **Kitty Graphics Protocol**: chunked base64 transmission; PNG / raw RGBA / raw
  RGB; off-screen store.
- **Bidirectional text** (Unicode UAX#9) for RTL languages.
- **Scrollbar indicator** with auto-hide and fade.
- **Visual bell** flash on `BEL`.
- **Dirty-row tracking** and tessellation cache for low-CPU idle frames.
- **Semantic shell marks** (OSC 133): `Cmd+Up/Down` jumps between command
  boundaries.
- **Synchronized Updates** (DCS `?2026`).
- **DECRQSS** and **XTGETTCAP** reply dispatch.
- Test suite covering grid, parser, palette, widget, and PTY helpers.
- `MaxGridDim` and `MaxScrollbackCap` constants; dimension and param bounds
  against pathological input.

### Fixed

- Cursor disappearing at the right margin when `CursorC == Cols`.
- `EraseInLine` and `EraseInDisplay` now propagate current attributes.
- `Tab` no longer divides a negative `CursorC`.
- Truecolor and 256-color SGR parsing bounds-checked to parameter count.
- PTY writes log errors instead of silently dropping them.

### Changed

- `encodeRune` replaced by standard library `utf8.EncodeRune`.
- `Grid.Resize` and `NewGrid` clamp inputs through `clampDim`.

## [0.1.0] - 2026-05-01

### Added

- Initial public release.
- `term.Term` widget bound to a single PTY-backed shell.
- VT parser supporting C0 control bytes, CSI cursor moves, erase-in-line,
  erase-in-display, and SGR for the ANSI 16-color palette plus bold / underline
  / inverse.
- 16-color palette (VS Code Dark+ approximation) with default fg/bg.
- `examples/falcon` example window.
