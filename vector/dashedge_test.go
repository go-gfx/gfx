package vector

import (
	"math"
	"testing"
)

func finitePieces(t *testing.T, out []polyline) {
	t.Helper()
	for _, pl := range out {
		for _, p := range pl.pts {
			if math.IsNaN(p.x) || math.IsNaN(p.y) || math.IsInf(p.x, 0) || math.IsInf(p.y, 0) {
				t.Fatalf("a piece holds a non-finite point %v", p)
			}
		}
	}
}

func TestDashLineSkipsANonFiniteSegment(t *testing.T) {
	budget := 100
	line := polyline{pts: []point{{0, 0}, {5, 0}, {math.NaN(), 0}, {20, 0}, {30, 0}}}
	out := dashLine(line, []float64{1}, 0, wideBox, &budget)
	finitePieces(t, out)
	if len(out) == 0 {
		t.Fatal("the finite legs were not dashed")
	}
}

func TestDashLineZeroLengthSegment(t *testing.T) {
	budget := 100
	line := polyline{pts: []point{{5, 0}, {5, 0}, {10, 0}}}
	out := dashLine(line, []float64{100, 1}, 0, wideBox, &budget)
	finitePieces(t, out)
	if len(out) != 1 {
		t.Fatalf("%d pieces, want one", len(out))
	}
}

func TestDashLineBudgetSpentInAGapDrawsSolid(t *testing.T) {
	budget := 0
	out := dashLine(hline(0, 10, 0), []float64{1}, 1, wideBox, &budget)
	if len(out) != 1 || len(out[0].pts) != 2 || out[0].pts[0].x != 0 || out[0].pts[1].x != 10 {
		t.Fatalf("got %v, want one solid piece 0..10", out)
	}
}
