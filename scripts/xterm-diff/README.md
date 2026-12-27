# xterm-diff container

This directory builds the reference xterm that the differential tests in
`term/xtermdiff_harness_test.go` compare against. The container runs Xvfb and
one xterm per session, and it forwards each session's pty over TCP so a test on
the host can act as the application.

## Build and run

```bash
docker build -t xterm-diff scripts/xterm-diff
docker run -d --name xterm-diff -p 127.0.0.1:7777:7777 xterm-diff
```

The service has no authentication, so the port is published on loopback only.
Publish it on another interface only as an explicit choice, on a network you
trust.

The service answers on port 7777 with a JSON-lines protocol: `ping`, `new`
(spawn a session), `send` (write bytes, read replies), `kill`. See `ptyd.py` for
the exact commands. `bridge.py` runs as each xterm's child and relays the pty
stdio to the service.

## Run the differential tests

```bash
XTERM_DIFF_ADDR=127.0.0.1:7777 go test ./term -run TestXtermDiff -v -timeout=0
```

The default run is 10,000 cases and takes 15 to 25 minutes, so the test timeout
is disabled. For a short run, set a limit again and lower the case count, for
example `-timeout=10m` with `XTERM_DIFF_N=500`.

The tests skip when `XTERM_DIFF_ADDR` is not set, so CI and a plain
`go test ./...` never need the container.

Environment variables for the main run, `TestXtermDiffDifferential`:

| Variable           | Effect                                          |
| ------------------ | ----------------------------------------------- |
| `XTERM_DIFF_N`     | Cases to run. Default 10000.                    |
| `XTERM_DIFF_START` | First case index. Default 0.                    |
| `XTERM_DIFF_SEED`  | Generator seed. Default 42.                     |
| `XTERM_DIFF_OUT`   | Report directory. Default `$TMPDIR/xterm-diff`. |

`TestXtermDiffProbe` is the go/no-go gate. It proves that the readback channels
work and that the Go-side models match what xterm reports. Run it first. If it
fails, no differential result can be trusted.

## How the comparison works

Each case feeds the same bytes to xterm and to the in-process parser and grid,
then compares:

- Cursor position: CPR (`CSI 6 n`) on both sides.
- Cell characters: DECRQCRA (`CSI Pid;0;t;l;b;r * y`) against a Go digest of the
  grid. The xterm session runs with the resource `checksumExtension: 23`, under
  which its checksum is a plain 16-bit sum of raw character codes.
- Cell attributes: XTREPORTSGR (`CSI t;l;b;r # |`) on sampled cells against a Go
  translation of the grid cells.

Failing cases are shrunk to a minimal input and grouped into families. The
report JSON lists every raw failure and one minimal reproducer per family.

## Verify the harness itself

Break one CSI handler on purpose, for example make `CSI Ps A` move one row too
far. Run the differential tests again with a small count. The harness must
report the new cursor mismatches and shrink them to the broken sequence. Revert
the change before you commit anything.

## Notes

- The xterm in the container is Debian's build, patch 398, on arm64. It stores
  cells in a 16-bit `IChar` because it was built without `--enable-wider-ichar`.
  The harness digest masks character values to 16 bits to match; a build with
  wider chars would differ.
- esctest2 (ThomasDickey) also runs against this container as a reference:
  `--expected-terminal=xterm --xterm-checksum=334`, with the same
  `checksumExtension: 23` resource on the xterm.
