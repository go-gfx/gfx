//go:build !race

package vector

// raceEnabled is true when the tests run under the race detector.
const raceEnabled = false

// raceSlack scales an allocation ceiling: the race detector's runtime
// allocates about a third more for the same work (measured 1.29x), so the
// bound is doubled there and exact elsewhere.
func raceSlack() uint64 { return 1 }
