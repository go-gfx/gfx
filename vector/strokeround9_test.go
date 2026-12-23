package vector

import (
	"math"
	"testing"
)

// A curve that shows and that the depth cap stops short of flat is drawn as a
// chord far from it, and says so with Truncated: X = 5e8 gives a parabola whose
// 24 halvings leave pieces about 60 px long and 8 px off the curve, on a surface
// 48 px wide. The reference is the same parabola drawn at +-60, which is small
// enough to flatten fully.
func TestStrokeDepthCapOnAVisibleCurveIsTruncated(t *testing.T) {
	for _, X := range []float64{5e8, 9e9} {
		Y := X * X / 100
		huge := (&Path{}).MoveTo(24-X, 4+Y).QuadTo(24, 4-Y, 24+X, 4+Y)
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
		t.Errorf("X=%g: Truncated=false with %d px more than 0.5 off the exact curve", X, bad)
	}
}
