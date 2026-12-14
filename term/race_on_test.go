//go:build race

package term

// raceEnabled reports a -race build. The race detector makes sync.Pool drop a random
// share of what is put back, so allocation counts that rely on a pool are not stable.
const raceEnabled = true
