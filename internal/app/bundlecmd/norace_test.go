//go:build !race

package bundlecmd_test

// raceEnabled reports a -race build, whose shadow memory distorts heap measurements.
const raceEnabled = false
