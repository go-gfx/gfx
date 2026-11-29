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
	rz.SetEdgeBudget(1 << 15) // a small ceiling keeps the test light on slow targets
	p := (&Path{}).MoveTo(0, 50).LineTo(2000, 50)
	style := StrokeStyle{Width: 200, Cap: RoundCap, Join: RoundJoin, Dash: []float64{0, 1}}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rz.StrokeWith(p, style, 100, 100)
	runtime.ReadMemStats(&after)
	if n := rz.EdgeCount(); n > 1<<15+maxPieceEdges {
		t.Fatalf("stroke built %d edges, budget %d", n, 1<<15)
	}
	if !rz.Truncated() {
		t.Errorf("a stroke past its budget must say so")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 400<<20 {
		t.Errorf("allocated %d MB", got>>20)
	}
}

// The content stream `1 J [0.05] 0 d 200 w 0 50 m 1 5000 l S` on a small page,
// with the default budget: the allocation depends on the surface, not the line.
func TestStrokeRoundDotsDefaultBudgetAlloc(t *testing.T) {
	var rz Rasterizer
	p := (&Path{}).MoveTo(0, 50).LineTo(1, 5000)
	style := StrokeStyle{Width: 200, Cap: RoundCap, Dash: []float64{0.05}}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rz.StrokeWith(p, style, 100, 100)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 24<<20 {
		t.Errorf("allocated %d MB", got>>20)
	}
	if n := rz.EdgeCount(); n > defaultBudgetFor(100, 100)+maxPieceEdges {
		t.Errorf("edges %d", n)
	}
}

func TestDefaultBudgetFor(t *testing.T) {
	for _, c := range []struct{ w, h, want int }{
		{0, 0, 1 << 14}, {-5, -5, 1 << 14}, {100, 100, 51200}, {1 << 20, 1 << 20, DefaultStrokeEdgeBudget},
	} {
		if got := defaultBudgetFor(c.w, c.h); got != c.want {
			t.Errorf("defaultBudgetFor(%d,%d) = %d, want %d", c.w, c.h, got, c.want)
		}
	}
}

func TestStrokeEdgeBudgetBoundsJoins(t *testing.T) {
	var rz Rasterizer
	rz.SetEdgeBudget(1 << 15)
	p := (&Path{}).MoveTo(0, 50)
	for i := 0; i < 2000; i++ {
		p.LineTo(float64(100*((i+1)%2)), 50+float64(i)*0.001)
	}
	rz.StrokeWith(p, StrokeStyle{Width: 2000, Join: RoundJoin}, 100, 100)
	if n := rz.EdgeCount(); n > 1<<15+maxPieceEdges {
		t.Fatalf("stroke built %d edges", n)
	}
	if !rz.Truncated() {
		t.Error("not truncated")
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

func TestAddSpanNonFiniteLeavesRowAlone(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	for _, c := range [][2]float64{{nan, 5}, {1, nan}, {nan, nan}, {inf, -inf}, {5, 1}} {
		row := make([]float64, 10)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("addSpan(%v, %v) panicked: %v", c[0], c[1], r)
				}
			}()
			addSpan(row, c[0], c[1], 0, 10, 1)
		}()
		for i, v := range row {
			if v != 0 {
				t.Errorf("addSpan(%v, %v) wrote row[%d]=%v", c[0], c[1], i, v)
			}
		}
	}
}

func TestRectWholeNonFinite(t *testing.T) {
	nan := math.NaN()
	for _, r := range []Rect{{nan, 0, 10, 10}, {0, nan, 10, 10}, {0, 0, nan, 10}, {0, 0, 10, nan}} {
		if _, _, _, _, ok := r.Whole(20, 20); ok {
			t.Errorf("%+v: a NaN rectangle has whole pixels", r)
		}
	}
	if ox, oy, w, h, ok := (Rect{math.Inf(-1), math.Inf(-1), math.Inf(1), math.Inf(1)}).Whole(20, 20); !ok || ox != 0 || oy != 0 || w != 20 || h != 20 {
		t.Errorf("infinite rect: %d %d %d %d %v", ox, oy, w, h, ok)
	}
}

func TestStrokeStyleNotANumberDrawsNothing(t *testing.T) {
	line := (&Path{}).MoveTo(10, 10).LineTo(60, 60).LineTo(10, 90)
	for _, st := range []StrokeStyle{
		{Width: math.Inf(1)}, {Width: 1e19}, {Width: 4, MiterLimit: math.NaN()},
		{Width: 4, MiterLimit: math.Inf(1)}, {Width: 4, MiterLimit: math.Inf(-1)},
	} {
		var rz Rasterizer
		if _, _, _, _, _, ok := rz.StrokeWith(line, st, 100, 100); ok {
			t.Errorf("style %+v drew", st)
		}
	}
	var rz Rasterizer
	if _, _, _, _, _, ok := rz.StrokeWith(line, StrokeStyle{Width: 4, MiterLimit: 4}, 100, 100); !ok {
		t.Error("an ordinary style drew nothing")
	}
}

// The budget is also checked before the caps, so a stroke already at its
// ceiling adds none.
func TestStrokeBudgetSpentSkipsCaps(t *testing.T) {
	var rz Rasterizer
	rz.SetEdgeBudget(1)
	rz.StrokeWith((&Path{}).MoveTo(10, 10).LineTo(60, 10), StrokeStyle{Width: 8, Cap: RoundCap}, 100, 100)
	if n := rz.EdgeCount(); n != 4 {
		t.Errorf("edges = %d, want the segment's 4 and no cap", n)
	}
}

func TestSatInt(t *testing.T) {
	for _, c := range []struct {
		in   float64
		want int
	}{
		{math.NaN(), 0}, {math.Inf(1), 1 << 30}, {math.Inf(-1), -(1 << 30)}, {1e300, 1 << 30}, {-1e300, -(1 << 30)}, {12.9, 12}, {-12.9, -12},
	} {
		if got := satInt(c.in); got != c.want {
			t.Errorf("satInt(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestQuarterTurns(t *testing.T) {
	for _, c := range []struct {
		in   float64
		want int
	}{
		{math.NaN(), 0}, {math.Inf(1), 0}, {0, 0}, {0.1, 1}, {math.Pi / 2, 1}, {math.Pi, 2}, {-2 * math.Pi, 4}, {1e300, 0},
	} {
		if got := quarterTurns(c.in); got != c.want {
			t.Errorf("quarterTurns(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestArcNonFiniteGivesNothing(t *testing.T) {
	nan := math.NaN()
	for _, segs := range [][][6]float64{
		arcToCubics(0, 0, 10, 10, 0, false, true, nan, 5),
		arcToCubics(0, 0, math.Inf(1), 10, 0, false, true, 5, 5),
	} {
		for _, s := range segs {
			for _, v := range s {
				if math.IsNaN(v) {
					t.Errorf("arc produced NaN: %v", s)
				}
			}
		}
	}
}
