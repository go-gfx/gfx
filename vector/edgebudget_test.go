package vector

import (
	"math"
	"runtime"
	"testing"
)

// A dashed line of round-capped dots costs hundreds of edges a piece; the
// total a stroke may build is bounded whatever the dash count.
func TestStrokeEdgeBudgetBoundsDots(t *testing.T) {
	var rz Rasterizer
	p := (&Path{}).MoveTo(0, 50).LineTo(1e6, 50)
	style := StrokeStyle{Width: 200, Cap: RoundCap, Join: RoundJoin, Dash: []float64{0, 0.05}}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rz.StrokeWith(p, style, 100, 100)
	runtime.ReadMemStats(&after)
	if n := rz.EdgeCount(); n > DefaultStrokeEdgeBudget+maxPieceEdges {
		t.Fatalf("stroke built %d edges, budget %d", n, DefaultStrokeEdgeBudget)
	}
	if !rz.Truncated() {
		t.Errorf("a stroke past its budget must say so")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 400<<20 {
		t.Errorf("allocated %d MB", got>>20)
	}
}

func TestStrokeEdgeBudgetBoundsJoins(t *testing.T) {
	var rz Rasterizer
	p := (&Path{}).MoveTo(0, 50)
	for i := 0; i < 20000; i++ {
		p.LineTo(float64(100*((i+1)%2)), 50+float64(i)*0.001)
	}
	rz.StrokeWith(p, StrokeStyle{Width: 2000, Join: RoundJoin}, 100, 100)
	if n := rz.EdgeCount(); n > DefaultStrokeEdgeBudget+maxPieceEdges {
		t.Fatalf("stroke built %d edges", n)
	}
}

func TestSetEdgeBudget(t *testing.T) {
	var rz Rasterizer
	rz.SetEdgeBudget(100)
	p := (&Path{}).MoveTo(0, 0)
	for i := 1; i < 200; i++ {
		p.LineTo(float64(i%50), float64(i%7))
	}
	rz.Stroke(p, 2, 100, 100)
	if n := rz.EdgeCount(); n > 100+maxPieceEdges {
		t.Fatalf("edges %d", n)
	}
	if !rz.Truncated() {
		t.Fatal("not truncated")
	}
	rz.SetEdgeBudget(0) // back to the default
	rz.Stroke((&Path{}).MoveTo(0, 0).LineTo(10, 10), 2, 100, 100)
	if rz.Truncated() {
		t.Fatal("small stroke truncated")
	}
}

func TestStrokePollsStop(t *testing.T) {
	var rz Rasterizer
	calls := 0
	rz.SetStop(func() bool { calls++; return true })
	p := (&Path{}).MoveTo(0, 0)
	for i := 1; i < 5000; i++ {
		p.LineTo(float64(i%90), float64(i%80))
	}
	_, _, _, _, _, ok := rz.Stroke(p, 2, 100, 100)
	if ok || !rz.Stopped() || calls == 0 {
		t.Fatalf("ok=%v stopped=%v calls=%d", ok, rz.Stopped(), calls)
	}
	if rz.EdgeCount() > 256*16 {
		t.Fatalf("kept building after stop: %d edges", rz.EdgeCount())
	}
}

func TestNonFiniteGeometryRefused(t *testing.T) {
	for _, bad := range []float64{math.Inf(-1), math.Inf(1), math.NaN(), 1e300, -1e300} {
		var rz Rasterizer
		paths := []*Path{
			(&Path{}).MoveTo(0, 0).LineTo(10, 100).LineTo(bad, 50).Close(),
			(&Path{}).MoveTo(0, 0).LineTo(10, 100).LineTo(50, bad).Close(),
			(&Path{}).MoveTo(bad, 0).QuadTo(10, 10, 50, 50).Close(),
			(&Path{}).MoveTo(0, 0).CubicTo(bad, 10, 20, 20, 50, 50).Close(),
		}
		for _, p := range paths {
			if _, _, _, _, _, ok := rz.Fill(p, NonZero, 100, 100); ok {
				t.Errorf("fill with %v drew", bad)
			}
			if _, _, _, _, _, ok := rz.StrokeWith(p, StrokeStyle{Width: 4, Dash: []float64{3, 2}}, 100, 100); ok {
				t.Errorf("stroke with %v drew", bad)
			}
		}
		for _, st := range []StrokeStyle{
			{Width: bad}, {Width: 2, MiterLimit: bad}, {Width: 2, Dash: []float64{3, 2}, DashPhase: bad},
		} {
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("panic style %+v: %v", st, r)
					}
				}()
				rz.StrokeWith((&Path{}).MoveTo(0, 0).LineTo(50, 50), st, 100, 100)
			}()
		}
	}
}

func TestAddSpanNonFinite(t *testing.T) {
	row := make([]float64, 10)
	nan, inf := math.NaN(), math.Inf(1)
	for _, c := range [][2]float64{{nan, 5}, {1, nan}, {nan, nan}, {-inf, nan}, {inf, -inf}, {inf, inf}, {5, 1}} {
		addSpan(row, c[0], c[1], 0, 10, 1)
	}
}

func TestClampBoxNonFinite(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	if _, _, _, _, ok := clampBox(nan, 0, 5, 5, 10, 10); ok {
		t.Error("NaN box accepted")
	}
	if _, _, _, _, ok := clampBox(-inf, -inf, inf, inf, 10, 10); !ok {
		t.Error("infinite span should clamp to the surface")
	}
}
