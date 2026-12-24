//go:build race

package hooks

// The race detector makes the matcher about 20 times slower, and CI runners are slower still.
const raceSlowdown = 10
