//go:build race

package vector

// raceEnabled is true when the tests run under the race detector, which makes
// a sweep of millions of rows some twenty times slower.
const raceEnabled = true

// raceSlack scales an allocation ceiling: the race detector's runtime
// allocates about a third more for the same work (measured 1.29x), so the
// bound is doubled there and exact elsewhere.
func raceSlack() uint64 { return 2 }
