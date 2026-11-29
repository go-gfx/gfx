package vector

import (
	"math"
	"runtime"
	"testing"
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
	f.Fuzz(func(t *testing.T, data []byte) {
		const W, H = 48, 32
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
		var rz Rasterizer
		budget := strokeBound(W, H)
		rz.SetEdgeBudget(budget)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		cov, _, _, w, h, ok := rz.StrokeWith(p, style, W, H)
		if ok && (len(cov) != w*h || w*h > W*H) {
			t.Fatalf("stroke grid %dx%d over a %dx%d surface", w, h, W, H)
		}
		if n := rz.EdgeCount(); n > budget+maxPieceEdges {
			t.Fatalf("stroke built %d edges, bound %d", n, budget+maxPieceEdges)
		}
		for _, rule := range []FillRule{NonZero, EvenOdd} {
			cov, _, _, w, h, ok = rz.Fill(p, rule, W, H)
			if ok && (len(cov) != w*h || w*h > W*H) {
				t.Fatalf("fill grid %dx%d over a %dx%d surface", w, h, W, H)
			}
		}
		runtime.ReadMemStats(&after)
		if got := after.TotalAlloc - before.TotalAlloc; got > fuzzAllocCeiling {
			t.Fatalf("allocated %d MB for a %dx%d surface", got>>20, W, H)
		}
	})
}

// strokeBound is the edge budget the fuzz target grants a stroke on a w x h
// surface: a function of the surface alone.
func strokeBound(w, h int) int { return 256 * (w + h) }

// fuzzAllocCeiling is what one fuzz iteration may allocate in all: the flatten
// ceiling (2^20 points) dominates it, and it does not depend on input values.
const fuzzAllocCeiling = 512 << 20
