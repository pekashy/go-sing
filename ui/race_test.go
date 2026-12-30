//go:build race

package ui

// raceDetector says that the race detector slows the code down several times over, which a test that times
// something allows for.
const raceDetector = true
