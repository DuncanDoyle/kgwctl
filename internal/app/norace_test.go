//go:build !race

package app_test

// raceEnabled reports a -race build, whose shadow memory distorts heap measurements.
const raceEnabled = false
