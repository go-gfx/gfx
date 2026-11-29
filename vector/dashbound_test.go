package vector

import (
	"math"
	"runtime"
	"testing"
)

func allocated(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

func hline(x0, x1, y float64) polyline {
	return polyline{pts: []point{{x0, y}, {x1, y}}}
}

var wideBox = dashBox{-1e9, -1e9, 1e9, 1e9}

// A dash pattern fine enough to cut a long line into millions of pieces must
// cost a bounded amount, however long the line is.
func TestStrokeDashCostDoesNotFollowLineLength(t *testing.T) {
	for _, length := range []float64{1e3, 1e5, 1e7} {
		var rz Rasterizer
		p := NewPath().MoveTo(0, 50).LineTo(length, 50)
		bytes := allocated(func() {
			_, _, _, _, _, ok := rz.StrokeWith(p, StrokeStyle{Width: 1, Dash: []float64{0.01}}, 100, 100)
			if !ok {
				t.Fatal("nothing drawn")
			}
		})
		if bytes > 256<<20 {
			t.Fatalf("length %g: %d MB allocated", length, bytes>>20)
		}
	}
}

// Only the visible part is cut, and the pattern stays in phase across what is
// skipped: the pieces inside the box are the ones an unclipped run has.
func TestDashLineClippedKeepsPhase(t *testing.T) {
	dash := []float64{3, 2, 1, 2}
	budget := maxDashPieces
	full := dashLine(hline(0, 1000, 5), dash, 0.5, wideBox, &budget)
	budget = maxDashPieces
	clipped := dashLine(hline(0, 1000, 5), dash, 0.5, dashBox{300, 0, 400, 10}, &budget)
	var want, got [][2]float64
	for _, pl := range full {
		a, b := pl.pts[0].x, pl.pts[len(pl.pts)-1].x
		if a >= 300 && b <= 400 {
			want = append(want, [2]float64{a, b})
		}
	}
	for _, pl := range clipped {
		a, b := pl.pts[0].x, pl.pts[len(pl.pts)-1].x
		if a > 300 && b < 400 { // not the pieces cut by the box edge
			got = append(got, [2]float64{a, b})
		}
	}
	if len(want) < 10 {
		t.Fatalf("test is not testing: %d interior pieces", len(want))
	}
	// pieces cut at the edge of the box are in `full` too but not in `got`
	for _, w := range want {
		if w[0] == 300 || w[1] == 400 {
			continue
		}
		found := false
		for _, g := range got {
			if math.Abs(g[0]-w[0]) < 1e-9 && math.Abs(g[1]-w[1]) < 1e-9 {
				found = true
			}
		}
		if !found {
			t.Fatalf("piece %v missing from the clipped dashing %v", w, got)
		}
	}
	if len(got) > len(want)+1 {
		t.Fatalf("clipped dashing has %d pieces, unclipped has %d inside", len(got), len(want))
	}
}

// A stroke cuts at most maxDashPieces pieces, and what remains is drawn solid.
func TestDashLineBudgetEndsSolid(t *testing.T) {
	budget := 100
	out := dashLine(hline(0, 1e6, 0), []float64{1}, 0, wideBox, &budget)
	if len(out) > 100 {
		t.Fatalf("%d pieces from a budget of 100", len(out))
	}
	last := out[len(out)-1]
	if last.pts[len(last.pts)-1].x != 1e6 {
		t.Fatalf("the line stops at %v instead of being drawn solid to its end", last.pts[len(last.pts)-1].x)
	}
}

// A pattern whose lengths are too small to advance the position (a denormal)
// must still end.
func TestDashLineDenormalEnds(t *testing.T) {
	budget := 1000
	out := dashLine(hline(0, 1e6, 0), []float64{5e-324}, 0, wideBox, &budget)
	if len(out) > 1000 {
		t.Fatalf("%d pieces", len(out))
	}
}

func TestDashedRefusesWhatIsNotAPattern(t *testing.T) {
	long := make([]float64, maxDashPattern+1)
	for i := range long {
		long[i] = 1
	}
	for name, d := range map[string][]float64{
		"nan": {math.NaN(), 1}, "inf": {math.Inf(1)}, "overflow": {math.MaxFloat64, math.MaxFloat64},
		"zero": {0, 0}, "long": long,
	} {
		if dashed(StrokeStyle{Dash: d}) {
			t.Errorf("%s: treated as a dash pattern", name)
		}
	}
	if !dashed(StrokeStyle{Dash: []float64{3, 2}}) {
		t.Error("an ordinary pattern is not one")
	}
}

func TestDashBoxClipEdges(t *testing.T) {
	bx := dashBox{0, 0, 10, 10}
	for name, c := range map[string][2]point{
		"touches the right edge": {{10, 5}, {20, 5}},
		"touches the left edge":  {{-10, 5}, {0, 5}},
		"lies along the edge":    {{0, 0}, {10, 0}},
	} {
		if _, _, ok := bx.clip(c[0], c[1]); !ok {
			t.Errorf("%s: refused", name)
		}
	}
	for name, c := range map[string][2]point{
		"horizontal, above":      {{2, -5}, {8, -5}},
		"horizontal, below":      {{2, 50}, {8, 50}},
		"off to the left":        {{-20, 5}, {-10, 5}},
		"vertical, left":         {{-5, 2}, {-5, 8}},
		"vertical, right":        {{15, 2}, {15, 8}},
		"diagonal past a corner": {{11, 0}, {20, -9}},
	} {
		if _, _, ok := bx.clip(c[0], c[1]); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDashedRefusesNegativeAndKeepsZeroEntries(t *testing.T) {
	if dashed(StrokeStyle{Dash: []float64{-1, 3}}) {
		t.Error("a negative length is a pattern")
	}
	if !dashed(StrokeStyle{Dash: []float64{0, 3}}) {
		t.Error("a zero entry beside a positive one is a pattern")
	}
}

// A run that stays on through a corner is one piece, not two.
func TestDashLineRunContinuesThroughVertex(t *testing.T) {
	budget := maxDashPieces
	out := dashLine(polyline{pts: []point{{0, 0}, {5, 0}, {5, 5}}}, []float64{100, 1}, 0, wideBox, &budget)
	if len(out) != 1 || len(out[0].pts) != 3 {
		t.Fatalf("got %v", out)
	}
}

// Once the budget is spent a stroke stays solid across what is skipped.
func TestDashLineSolidSurvivesASkippedStretch(t *testing.T) {
	budget := 4
	box := dashBox{0, -10, 100, 10}
	line := polyline{pts: []point{{0, 0}, {50, 0}, {50, 1000}, {60, 1000}, {60, 0}}}
	out := dashLine(line, []float64{1}, 0, box, &budget)
	n := 0
	for _, pl := range out {
		if len(pl.pts) > 0 && pl.pts[0].x == 60 {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d pieces on the last leg, want one solid piece", n)
	}
}

func TestDashBoxClip(t *testing.T) {
	bx := dashBox{0, 0, 10, 10}
	if _, _, ok := bx.clip(point{20, 5}, point{30, 5}); ok {
		t.Error("a segment off to the right is inside")
	}
	t0, t1, ok := bx.clip(point{-10, 5}, point{20, 5})
	if !ok || math.Abs(t0-1.0/3) > 1e-12 || math.Abs(t1-2.0/3) > 1e-12 {
		t.Errorf("t0=%v t1=%v ok=%v", t0, t1, ok)
	}
	if _, _, ok := bx.clip(point{5, -5}, point{5, -1}); ok {
		t.Error("a vertical segment above the box is inside")
	}
	if _, _, ok := bx.clip(point{5, 20}, point{5, 30}); ok {
		t.Error("a vertical segment below the box is inside")
	}
}
