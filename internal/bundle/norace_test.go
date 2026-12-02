//go:build !race

package bundle

// raceEnabled reports a -race build, which slows the regex redactor about 30 times.
const raceEnabled = false
