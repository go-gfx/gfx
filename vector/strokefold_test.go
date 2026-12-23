package vector

import "testing"

// TestStrokeDashedManySmallOffscreenCurvesDoNotStarveVisibleOne: a dashed
// stroke builds no edge for a curve off the surface, so a long run of them must
// not use up what the flattening is given for the curve that shows. The stroke
// is the same as with a budget no run of them could reach, and is not marked
// truncated.
func TestStrokeDashedManySmallOffscreenCurvesDoNotStarveVisibleOne(t *testing.T) {
	const n = 40000 // more than the 32768 vertices a 64x64 surface flattens into
	for _, quad := range []bool{false, true} {
		testFoldedCurves(t, n, quad)
	}
}

func testFoldedCurves(t *testing.T, n int, quad bool) {
	mk := func() *Path {
		p := (&Path{}).MoveTo(-500, -500)
		for i := 0; i < n; i++ {
			if quad {
				p.QuadTo(-480, -520, -500, -500)
			} else {
				p.CubicTo(-480, -520, -460, -480, -500, -500)
			}
		}
		p.MoveTo(10, 10)
		if quad {
			return p.QuadTo(35, 70, 60, 10)
		}
		return p.CubicTo(10, 70, 60, 70, 60, 10)
	}
	for _, dash := range [][]float64{{1e30, 1}, {5, 5}} {
		style := StrokeStyle{Width: 2, Join: RoundJoin, Dash: dash}
		var a, b Rasterizer
		b.SetEdgeBudget(1 << 20)
		got, gx, gy, gw, gh, _ := a.StrokeWith(mk(), style, 64, 64)
		want, wx, wy, ww, wh, _ := b.StrokeWith(mk(), style, 64, 64)
		at := func(c []float64, ox, oy, w, h, x, y int) float64 {
			x, y = x-ox, y-oy
			if x < 0 || y < 0 || x >= w || y >= h {
				return 0
			}
			return c[y*w+x]
		}
		bad := 0
		for y := 0; y < 64; y++ {
			for x := 0; x < 64; x++ {
				if d := at(got, gx, gy, gw, gh, x, y) - at(want, wx, wy, ww, wh, x, y); d > 1e-6 || d < -1e-6 {
					bad++
				}
			}
		}
		if bad != 0 || a.Truncated() {
			t.Errorf("quad=%v dash %v: %d px differ from the large-budget stroke, Truncated=%v", quad, dash, bad, a.Truncated())
		}
	}
}
