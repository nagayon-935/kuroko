//go:build race

package logger

// raceEnabled reports whether the race detector is on; size- and timing-heavy
// tests use it to fall back to their small-configuration equivalents.
const raceEnabled = true
