package vector

import (
	"fmt"
	"math"
	"runtime"
	"testing"
	"time"
)

// fuzzReader decodes fuzz bytes into the numbers of a drawing: ordinary
// coordinates, huge ones, and the values arithmetic goes wrong on.
type fuzzReader struct {
	b []byte
	i int
}

func (r *fuzzReader) byte() byte {
	if r.i >= len(r.b) {
		return 0
	}
	c := r.b[r.i]
	r.i++
	return c
}

func (r *fuzzReader) done() bool { return r.i >= len(r.b) }

func (r *fuzzReader) float() float64 {
	tag := r.byte()
	switch tag % 16 {
	case 0:
		return math.NaN()
	case 1:
		return math.Inf(1)
	case 2:
		return math.Inf(-1)
	case 3:
		return 1e300
	case 4:
		return -1e300
	case 5, 6:
		return float64(int16(uint16(r.byte())<<8|uint16(r.byte()))) * math.Pow(10, float64(r.byte()%14))
	case 7:
		return 0
	}
	return float64(int16(uint16(r.byte())<<8|uint16(r.byte()))) / 16
}

// FuzzRasterBounded draws arbitrary paths, strokes and dashes on a small
// surface. It asserts that nothing panics and that the work is bounded by the
// SURFACE, not by the input values: a stroke builds at most
// strokeBound(w, h) + maxPieceEdges edges, a coverage grid is at most w*h, and
// a call allocates at most fuzzAllocCeiling bytes.
func FuzzRasterBounded(f *testing.F) {
	f.Add([]byte{0, 8, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	f.Add([]byte{1, 40, 0, 0, 0, 0, 1, 255, 0, 3, 3, 3, 3, 3, 3, 2, 2, 2})
	f.Add([]byte{255, 255, 255, 255, 1, 1, 1, 1, 0, 0, 0, 0, 2, 2, 2, 2, 3, 3, 3})
	// A cubic whose controls are a billion pixels off, stroked a billion wide,
	// on a surface of a few thousand pixels: the work follows the surface.
	f.Add(farOffCubicSeed)
	f.Fuzz(func(t *testing.T, data []byte) {
		if v := rasterBoundedViolation(data, func(n int) int { return n }); v != "" {
			t.Fatalf("%s (input %x)", v, data)
		}
	})
}

// farOffCubicSeed is a cubic whose controls are far off the surface, stroked a
// billion wide.
var farOffCubicSeed = []byte{
	5, 0, 1, 9, // Width 1e9
	0, 0, // Cap, Join
	7, 7, 0, // MiterLimit 0, DashPhase 0, no dash
	0, 8, 0, 16, 8, 0, 16, // MoveTo 1,1
	4, 5, 255, 255, 9, 5, 0, 1, 9, 7, 7, 5, 255, 255, 9, 8, 0, 80, 8, 0, 80, // CubicTo
	5, // Close
}

// The seed's work is counted, not timed: a few points flattened and a few
// hundred edges, where the same curve unculled is tens of thousands of points.
// With the cull off the count says so at once, however fast the host.
func TestFarOffCubicSeedWorkCounted(t *testing.T) {
	p, style := decodeFuzzStroke(farOffCubicSeed)
	var rz Rasterizer
	rz.SetEdgeBudget(strokeBound(48, 32))
	rz.StrokeWith(p, style, 48, 32)
	if rz.ds.flat > 512 {
		t.Errorf("flattened %d points of a far-off cubic, want at most 512", rz.ds.flat)
	}
	if n := rz.EdgeCount(); n > 4096 {
		t.Errorf("built %d edges, want at most 4096", n)
	}
	if rz.so.swept() > 1<<16 {
		t.Errorf("swept %v rows, want at most %d", rz.so.rows, 1<<16)
	}
}

// rasterBoundedViolation draws what data describes and returns the first bound
// it broke, or "". grant maps the oracle's edge budget to the one the
// rasteriser is really given: the identity in the fuzz target, a loosening in
// the self-test that proves the oracle can fail.
func rasterBoundedViolation(data []byte, grant func(int) int) string {
	// The surface is part of the input: the last byte picks a height from 32 to
	// 256 rows, so that the edge budget, a function of the surface, varies.
	// Taller surfaces are left out on purpose: at 4096 rows an input reaches
	// the row cap (2^25), and the cap is a documented time budget of about 4 s
	// idle on this machine and 12 s under the load of 8 fuzz workers (a 48x4096
	// stroke of width 1.2e10 with a 0.0625 dash, found by the fuzzer), which no
	// fixed wall-clock ceiling can judge. The cap is held by
	// TestStrokeRowLimitIsReachedAndHeld, which counts rows and not seconds.
	h := 32
	if len(data) > 0 {
		h = 32 << (data[len(data)-1] % 4)
	}
	p, style := decodeFuzzStroke(data)
	return boundedViolation(p, style, 48, h, grant, maxStrokeRows)
}

// boundedViolation draws p stroked on a w x h surface and returns the first
// bound it broke, or "". rowBound is the most rows the stroke may sweep (the
// oracle's own, apart from the rasteriser's) before the pieces one past it.
func boundedViolation(p *Path, style StrokeStyle, W, H int, grant func(int) int, rowBound float64) string {
	{
		var rz Rasterizer
		budget := strokeBound(W, H)
		rz.SetEdgeBudget(grant(budget))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		cov, _, _, w, h, ok := rz.StrokeWith(p, style, W, H)
		if d := time.Since(start); d > fuzzTimeCeiling {
			return fmt.Sprintf("stroke took %v on a %dx%d surface", d, W, H)
		}
		if ok && (len(cov) != w*h || w*h > W*H) {
			return fmt.Sprintf("stroke grid %dx%d over a %dx%d surface", w, h, W, H)
		}
		if n := rz.EdgeCount(); n > budget+maxPieceEdges {
			return fmt.Sprintf("stroke built %d edges, bound %d", n, budget+maxPieceEdges)
		}
		if !(rz.so.swept() <= rowBound+maxPieceEdges*float64(H)) { // false for NaN too
			return fmt.Sprintf("stroke swept %v rows, bound %v", rz.so.rows, rowBound)
		}
		for _, rule := range []FillRule{NonZero, EvenOdd} {
			cov, _, _, w, h, ok = rz.Fill(p, rule, W, H)
			if ok && (len(cov) != w*h || w*h > W*H) {
				return fmt.Sprintf("fill grid %dx%d over a %dx%d surface", w, h, W, H)
			}
		}
		runtime.ReadMemStats(&after)
		if got := after.TotalAlloc - before.TotalAlloc; got > fuzzAllocCeiling {
			return fmt.Sprintf("allocated %d MB for a %dx%d surface", got>>20, W, H)
		}
	}
	return ""
}

// decodeFuzzStroke reads the path and the style a fuzz input describes.
func decodeFuzzStroke(data []byte) (*Path, StrokeStyle) {
	{
		r := &fuzzReader{b: data}
		style := StrokeStyle{
			Width:      math.Abs(r.float()),
			Cap:        LineCap(r.byte() % 3),
			Join:       LineJoin(r.byte() % 3),
			MiterLimit: r.float(),
			DashPhase:  r.float(),
		}
		for n := int(r.byte() % 6); n > 0; n-- {
			style.Dash = append(style.Dash, math.Abs(r.float()))
		}
		p := &Path{}
		for steps := 0; !r.done() && steps < 400; steps++ {
			switch r.byte() % 6 {
			case 0:
				p.MoveTo(r.float(), r.float())
			case 1, 2:
				p.LineTo(r.float(), r.float())
			case 3:
				p.QuadTo(r.float(), r.float(), r.float(), r.float())
			case 4:
				p.CubicTo(r.float(), r.float(), r.float(), r.float(), r.float(), r.float())
			case 5:
				p.Close()
			}
		}
		return p, style
	}
}

// The oracle can fail: with the edge budget loosened past what the surface
// grants, a long dashed round-capped line breaks the bound, and the oracle says
// so. With the budget as granted the same input passes.
func TestRasterBoundedOracleFailsWithoutBudget(t *testing.T) {
	// width 8, round caps, dash {1}: many pieces of hundreds of edges each.
	// Encoded by fuzzReader: float tag 8+ reads int16/16.
	data := []byte{
		8, 4, 0, // Width = 1024/16 = 64
		1, 1, // Cap, Join: index 1
		8, 0, 160, // MiterLimit 10
		7,       // DashPhase 0
		1,       // one dash value
		8, 0, 1, // dash 1/16
		0, 7, 7, // MoveTo 0,0
		1, 8, 0x3E, 0x80, 7, // LineTo (1000, 0)
	}
	p, style := decodeFuzzStroke(data)
	if v := boundedViolation(p, style, 48, 32, func(n int) int { return n }, maxStrokeRows); v != "" {
		t.Fatalf("budget as granted still violated: %s", v)
	}
	if v := boundedViolation(p, style, 48, 32, func(int) int { return 1 << 30 }, maxStrokeRows); v == "" {
		t.Fatal("oracle did not fail with the edge budget disabled")
	}
}

// swingPath is a line that swings the whole height of a w x h surface n times.
func swingPath(n, w, h int) *Path {
	p := (&Path{}).MoveTo(0, 0)
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			p.LineTo(float64(w), float64(h))
		} else {
			p.LineTo(0, 0)
		}
	}
	return p
}

// The row bound of the oracle can fire: a stroke that sweeps more rows than the
// bound it is given is reported, and one within it is not.
func TestRasterBoundedOracleRowBoundFires(t *testing.T) {
	const W, H = 48, 32
	// 2000 swings sweep 64k rows, more than the 1000 plus the slack of one piece
	// (maxPieceEdges*H, 35k) the oracle allows.
	p := swingPath(2000, W, H)
	style := StrokeStyle{Width: 1}
	id := func(n int) int { return n }
	if v := boundedViolation(p, style, W, H, id, maxStrokeRows); v != "" {
		t.Fatalf("within the bound: %s", v)
	}
	if v := boundedViolation(p, style, W, H, id, 1000); v == "" {
		t.Fatal("oracle did not report 64 full-height swings against a bound of 1000 rows")
	}
}

// A stroke that would sweep more than 2^25 rows is cut at that count: it is
// marked truncated, and overshoots by at most one piece. This is the real limit,
// reached, so the oracle's bound (checked against it above) is not vacuous.
func TestStrokeRowLimitIsReachedAndHeld(t *testing.T) {
	if raceEnabled || testing.Short() {
		t.Skip("some 2^25 rows of sweep: seconds, minutes under the race detector")
	}
	const W, H = 48, 4096
	var rz Rasterizer
	rz.SetEdgeBudget(strokeBound(W, H))
	rz.StrokeWith(swingPath(12000, W, H), StrokeStyle{Width: 1}, W, H)
	if !rz.Truncated() {
		t.Errorf("a stroke of 12000 full-height swings was not truncated")
	}
	if rz.so.swept() < maxStrokeRows || rz.so.rows > maxStrokeRows+maxPieceEdges*H {
		t.Errorf("swept %v rows, want from %d to %d", rz.so.rows, maxStrokeRows, maxStrokeRows+maxPieceEdges*H)
	}
}

// strokeBound is the edge budget the fuzz target grants a stroke on a w x h
// surface: a function of the surface alone.
func strokeBound(w, h int) int { return 256 * (w + h) }

// fuzzAllocCeiling is what one fuzz iteration may allocate in all: the flatten
// ceiling (2^20 points) dominates it, and it does not depend on input values.
const fuzzAllocCeiling = 512 << 20

// fuzzTimeCeiling is how long one stroke may take on the fuzz surface; the
// bound is generous, a loaded runner must not trip it, a hang must.
const fuzzTimeCeiling = 10 * time.Second
