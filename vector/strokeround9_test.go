package vector

import (
	"math"
	"testing"
)

// elevate returns the controls of the cubic that traces the quadratic
// P0-C-P1 exactly.
func elevate(x0, y0, cx, cy, x1, y1 float64) (c1x, c1y, c2x, c2y float64) {
	return x0 + 2*(cx-x0)/3, y0 + 2*(cy-y0)/3, x1 + 2*(cx-x1)/3, y1 + 2*(cy-y1)/3
}

// A curve that shows and that the depth cap stops short of flat is drawn as a
// chord far from it, and says so with Truncated: X = 5e8 gives a parabola whose
// 24 halvings leave pieces about 60 px long and 8 px off the curve, on a surface
// 48 px wide. The reference is the same parabola drawn at +-60, which is small
// enough to flatten fully. The parabola is drawn as a quad and as the cubic that
// traces it, so each depth guard is held.
func TestStrokeDepthCapOnAVisibleCurveIsTruncated(t *testing.T) {
	for _, X := range []float64{5e8, 9e9} {
		for _, cubic := range []bool{false, true} {
			Y := X * X / 100
			x0, y0, cx, cy, x1, y1 := 24-X, 4+Y, 24.0, 4-Y, 24+X, 4+Y
			huge := (&Path{}).MoveTo(x0, y0)
			if cubic {
				c1x, c1y, c2x, c2y := elevate(x0, y0, cx, cy, x1, y1)
				huge.CubicTo(c1x, c1y, c2x, c2y, x1, y1)
			} else {
				huge.QuadTo(cx, cy, x1, y1)
			}
			ref := (&Path{}).MoveTo(24-60, 4+36).QuadTo(24, 4-36, 24+60, 4+36)
			style := StrokeStyle{Width: 1, Join: RoundJoin}
			var a, b Rasterizer
			got, gx, gy, gw, gh, ok := a.StrokeWith(huge, style, 48, 32)
			want, wx, wy, ww, wh, ok2 := b.StrokeWith(ref, style, 48, 32)
			if !ok2 || b.Truncated() {
				t.Fatalf("X=%g: the reference is not drawn in full (ok=%v Truncated=%v)", X, ok2, b.Truncated())
			}
			if a.Truncated() {
				continue
			}
			bad := 0
			if ok {
				for y := 0; y < 32; y++ {
					for x := 0; x < 48; x++ {
						if d := coverAt(got, gx, gy, gw, gh, x, y) - coverAt(want, wx, wy, ww, wh, x, y); math.Abs(d) > 0.5 {
							bad++
						}
					}
				}
			}
			t.Errorf("X=%g cubic=%v: Truncated=false with %d px more than 0.5 off the exact curve", X, cubic, bad)
		}
	}
}

// A dashed curve off the surface, long enough to spend the counting allowance,
// is measured by its chord and the dashes after it are out of phase: that is
// reported with Truncated. Arcs the allowance covers are not flagged.
func TestStrokeDashAllowanceSpentIsTruncated(t *testing.T) {
	style := StrokeStyle{Width: 2, Dash: []float64{6, 6}}
	for _, cubic := range []bool{false, true} {
		for _, tc := range []struct {
			L    float64
			want bool
		}{{1e9, false}, {1e11, false}, {1e12, true}, {1e13, true}} {
			x0, y0, cx, cy, x1, y1 := -tc.L, -100.0, -tc.L/2, -tc.L, 24.0, -100.0
			p := (&Path{}).MoveTo(x0, y0)
			if cubic {
				c1x, c1y, c2x, c2y := elevate(x0, y0, cx, cy, x1, y1)
				p.CubicTo(c1x, c1y, c2x, c2y, x1, y1)
			} else {
				p.QuadTo(cx, cy, x1, y1)
			}
			p.LineTo(24, 40)
			var a Rasterizer
			a.StrokeWith(p, style, 48, 32)
			if got := a.Truncated(); got != tc.want {
				t.Errorf("cubic=%v L=%g: Truncated=%v, want %v", cubic, tc.L, got, tc.want)
			}
		}
	}
}

// A chord that costs budget past the allowance is exact for a piece that
// misses the surface: a path of many such pieces followed by a curve that
// shows draws that curve in full and is not reported as truncated.
func TestStrokeSpentChordAllowanceIsNotTruncatedWhenExact(t *testing.T) {
	junk := (&Path{}).MoveTo(-100, -100)
	for i := 0; i < 70000; i++ {
		junk.QuadTo(-50, -200, -100, -100)
	}
	junk.MoveTo(2, 2).QuadTo(8, 14, 14, 2)
	alone := (&Path{}).MoveTo(2, 2).QuadTo(8, 14, 14, 2)
	style := StrokeStyle{Width: 1}
	var a, b Rasterizer
	got, gx, gy, gw, gh, _ := a.StrokeWith(junk, style, 16, 16)
	want, wx, wy, ww, wh, _ := b.StrokeWith(alone, style, 16, 16)
	if a.Truncated() {
		t.Error("Truncated=true on a render identical to the visible curve alone")
	}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			if d := coverAt(got, gx, gy, gw, gh, x, y) - coverAt(want, wx, wy, ww, wh, x, y); math.Abs(d) > 1e-9 {
				t.Fatalf("pixel (%d,%d) differs by %g from the visible curve alone", x, y, d)
			}
		}
	}
}
