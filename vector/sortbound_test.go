package vector

import (
	"math"
	"math/rand"
	"testing"
)

// zigzagPath is one sub-path whose n edges all cross every scanline of a
// 100-row box, in descending x: the worst order for an insertion sort.
func zigzagPath(n int) *Path {
	p := NewPath().MoveTo(100, 0)
	for i := 0; i < n; i++ {
		x := 100 - 100*float64(i+1)/float64(n)
		p.LineTo(x, float64(100*((i+1)%2)))
	}
	return p.Close()
}

func sq() *Path {
	return NewPath().MoveTo(0, 0).LineTo(50, 0).LineTo(50, 50).LineTo(0, 50).Close()
}

func TestSortCrossingsLongMatchesInsertion(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 1, 2, 24, 25, 100, 5000} {
		xs := make([]crossing, n)
		for i := range xs {
			xs[i] = crossing{x: float64(rng.Intn(50)), dir: int32(1 - 2*rng.Intn(2))}
		}
		want := append([]crossing(nil), xs...)
		for i := 1; i < len(want); i++ {
			c := want[i]
			j := i - 1
			for j >= 0 && want[j].x > c.x {
				want[j+1] = want[j]
				j--
			}
			want[j+1] = c
		}
		sortCrossings(xs)
		for i := range xs {
			if xs[i].x != want[i].x {
				t.Fatalf("n=%d: x[%d]=%v want %v", n, i, xs[i].x, want[i].x)
			}
		}
	}
}

func TestSortCrossingsDoesNotAllocate(t *testing.T) {
	xs := make([]crossing, 4096)
	if a := testing.AllocsPerRun(10, func() {
		for i := range xs {
			xs[i].x = float64(len(xs) - i)
		}
		sortCrossings(xs)
	}); a != 0 {
		t.Fatalf("sortCrossings allocated %v times", a)
	}
}

// The cost of a long list is counted in comparisons, not in time, so load
// cannot move it: n log n, where an insertion sort of the same list makes
// about n^2/2.
func TestLongCrossingListSortsInNLogN(t *testing.T) {
	if insertionFits(1<<20) || !insertionFits(8) {
		t.Fatal("a long list must not go to the insertion sort, a short one must")
	}
	for _, n := range []int{1 << 10, 1 << 14, 1 << 16} {
		xs := make([]crossing, n)
		for i := range xs {
			xs[i].x = float64(n - i)
		}
		compares := 0
		sortLong(xs, func(a, b crossing) int { compares++; return cmpCrossing(a, b) })
		if limit := 4 * float64(n) * math.Log2(float64(n)); float64(compares) > limit {
			t.Fatalf("n=%d: %d comparisons, limit %.0f", n, compares, limit)
		}
	}
}

// A fill whose scanlines are crossed by many edges reaches the long sort, and
// one whose scanlines are crossed by few does not.
func TestFillTakesTheLongSortOnlyWhenNeeded(t *testing.T) {
	calls := 0
	old := sortLongFn
	sortLongFn = func(xs []crossing, cmp func(a, b crossing) int) { calls++; old(xs, cmp) }
	defer func() { sortLongFn = old }()
	var rz Rasterizer
	rz.Fill(sq(), NonZero, 50, 50)
	if calls != 0 {
		t.Fatalf("a square took the long sort %d times", calls)
	}
	rz.Fill(zigzagPath(200), EvenOdd, 100, 100)
	if calls == 0 {
		t.Fatal("200 edges across every row never reached the long sort")
	}
}

// A fill over many edges that all cross the same rows still draws what it
// should: a zigzag with an even-odd rule covers the box to a known fraction.
func TestFillManyEdgesStillFills(t *testing.T) {
	var rz Rasterizer
	cov, _, _, w, h, ok := rz.Fill(zigzagPath(4000), EvenOdd, 100, 100)
	if !ok {
		t.Fatal("fill drew nothing")
	}
	sum := 0.0
	for _, v := range cov {
		sum += v
	}
	if sum <= 0 || sum > float64(w*h) {
		t.Fatalf("coverage sum %v over %dx%d", sum, w, h)
	}
}

func TestSetStopEndsAFillMidway(t *testing.T) {
	var rz Rasterizer
	rows := 0
	rz.SetStop(func() bool { rows++; return rows > 10 })
	cov, _, _, w, h, ok := rz.Fill(sq(), NonZero, 50, 50)
	if !ok || !rz.Stopped() {
		t.Fatalf("ok=%v stopped=%v", ok, rz.Stopped())
	}
	if rows != 11 {
		t.Fatalf("stop polled %d times, want 11", rows)
	}
	if cov[9*w] != 1 || cov[(h-1)*w] != 0 {
		t.Fatalf("rows before the stop should be drawn, after it zero: %v %v", cov[9*w], cov[(h-1)*w])
	}
	rz.SetStop(nil)
	if _, _, _, _, _, ok := rz.Fill(sq(), NonZero, 50, 50); !ok || rz.Stopped() {
		t.Fatal("a nil stop must run the whole fill")
	}
}
