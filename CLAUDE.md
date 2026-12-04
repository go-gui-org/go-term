# CLAUDE.md

## Roadmap

There is no `ROADMAP.md`. The API froze at v0.9.0; the v1.0.0 tag (blocked on
go-gui v1.0) is tracked in issue #266, and backlog items are GitHub issues —
file new work there, not in a roadmap file. Shipped history is `CHANGELOG.md`.
Pre-1.0 phase history lives in `docs/history/ROADMAP-v0.md` and is not
maintained — do not edit it to add entries. The architecture diagram and version
policy live in `CONTRIBUTING.md`.

## Common commands

```bash
# Run the replay-style emulator checks only
go test ./term -run EmulatorReplay
```

### Debugging rendering bugs

Capture and replay procedures — `.gtr` session recording (`--record`/`--replay`,
`Cmd+Shift+R`), the `gotermrec` CLI, and the `GOTERM_CAPTURE` raw byte tee —
live in the `capture-terminal-bug` skill. Prefer a `.gtr` recording for anything
a user should be able to produce and send you.

There are automated tests for the grid, parser, PTY, widget helpers, and
replay-style emulator behavior. The widget itself is still partly GUI-bound, so
keep validating visually by running `examples/falcon` and trying `ls`, `cat`,
ANSI color output, window resize, selection/copy, and full-screen apps such as
`vim` or `less`.

## Local dev with sibling dependencies

`go.mod` references published versions of `go-gui` and `go-glyph`. For local
development against in-progress sibling changes, copy `go.work.example` to
`go.work` at the repo root. The workspace file wires sibling working trees at
`../go-gui` and `../go-glyph` into the module graph so `go build` picks up
uncommitted edits immediately.

Both sibling repos must be present at those paths. Remove or unset `GOWORK` to
switch back to the published versions.

## Architecture

Three layers; dependencies flow strictly downward — widget (`term/widget*.go`) →
parser (`term/parser*.go`) → grid (`term/grid*.go`, pure data). Each layer is
split across multiple files by concern; the layering invariant is what matters,
not the file count. `internal/recfmt` is a leaf package importing nothing from
the repo, so both `term` and `term/gotermrec` can sit on it.
`internal/atomicfile` is the same kind of leaf: the one stage-and-sync writer
that `term` (downloads) and `term/workspace` (saved layout) share. The saved
layout renames the staged file over its target. Downloads must not: they
hard-link the staged file to a free name so they never replace a file another
program saved, and use rename only on filesystems with no hard links.
`internal/opener` is a third: the platform default-handler command and child
reaping that `term` (OSC 8 links) and falcon (config file) share.

Don't let parser code reach into go-gui — it must stay grid-only.

Per-subsystem detail (render loop, parser scope, grapheme clusters, keyboard
input) lives in `term/CLAUDE.md`, loaded when working under `term/`.

### Concurrency model

- One PTY reader goroutine, started in `term.New`.
- `Grid.Mu` is the single lock. The reader goroutine takes it to feed the
  parser; `OnDraw` takes it to read cells. Never hold it across a go-gui call.
- After feeding bytes, the reader calls `t.queueCommand(...)` to schedule a
  redraw on the main thread. **Never touch `*gui.Window` state directly from the
  reader goroutine** — `Term.queueCommand` is the only thread-safe path.

## Conventions

- Comments wrap at ~90 columns.
- Before you change the `term/` public API, user settings or keyboard shortcuts,
  read the "API and configuration conventions" section of `term/CLAUDE.md`.
- Performance target: reduce heap allocations. The OnDraw hot path must not
  allocate per cell — keep `string(rune)` conversions and slice growth out of
  the inner loop if perf work begins.
- `Grid.Mu` is the single lock — don't add per-feature mutexes.
- `grid.Cells` is not row-major: screen row r is `g.row(r)`
  (`slots[rowMap[r]]`), and its slots may hold rows owned by scrollback. Never
  index `Cells[r*Cols+c]` or fill `Cells` flat; go through `g.row`.
- `grid.pal` (the effective 256-color table) is derived state. Never assign
  `grid.Theme` directly — call `grid.setTheme`, which rebuilds it. The merge
  happens there so the per-cell `resolveColor` stays a single indexed load (it
  must keep inlining into `fgOf`/`bgOf`; a wrapper that pushes it past the
  inline budget costs ~45% on the foreground pass).
- `Term.queueCommand` (which wraps `cmd.QueueCommand` with a closed-Term guard)
  is the only thread-safe path from reader goroutine to gui state. Title
  updates, clipboard writes, and notifications triggered by the parser must go
  through it. Never call `cmd.QueueCommand` directly.
- `dispatchCSI`, `dispatchOSC`, `dispatchDCS`, `dispatchAPC` are the single
  dispatch sites for their respective sequences — extend, don't add parallel
  dispatchers.
- When rendering visual dividers (horizontal or vertical lines in UI overlays),
  use `gui.Rectangle` with `FillFixed` (horizontal: fill width, fixed height) or
  `FixedFill` (vertical: fixed width, fill height). `Rectangle` has no padding,
  no axis, and no child layout — unlike `gui.Column`/`gui.Row` wrappers, it
  won't pick up theme container padding that indents the edges.
