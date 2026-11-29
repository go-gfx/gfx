package vector

import (
	"math/rand"
	"testing"
	"time"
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
			xs[i] = crossing{x: float64(rng.Intn(50)), dir: 1 - 2*rng.Intn(2)}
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
	for i := range xs {
		xs[i] = crossing{x: float64(len(xs) - i)}
	}
	if a := testing.AllocsPerRun(10, func() {
		for i := range xs {
			xs[i].x = float64(len(xs) - i)
		}
		sortCrossings(xs)
	}); a != 0 {
		t.Fatalf("sortCrossings allocated %v times", a)
	}
}

// One fill over many edges must not be quadratic in them. 16000 edges took
// tens of seconds when the crossing sort was an insertion sort; the bound is
// generous so load cannot trip it.
func TestFillManyEdgesIsNotQuadratic(t *testing.T) {
	var rz Rasterizer
	start := time.Now()
	if _, _, _, _, _, ok := rz.Fill(zigzagPath(16000), EvenOdd, 100, 100); !ok {
		t.Fatal("fill drew nothing")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("16000-edge fill took %v", d)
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
