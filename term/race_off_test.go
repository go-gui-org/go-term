//go:build !race

package term

// raceEnabled reports a -race build. See race_on_test.go.
const raceEnabled = false
