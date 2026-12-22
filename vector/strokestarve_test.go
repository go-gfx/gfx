package vector

import (
	"testing"
)

// circleIn adds a circle of cubics to p, as a sub-path of its own.
func circleIn(p *Path, cx, cy, r float64) {
	const k = 0.5522847498307936
	o := r * k
	p.MoveTo(cx+r, cy).
		CubicTo(cx+r, cy+o, cx+o, cy+r, cx, cy+r).
		CubicTo(cx-o, cy+r, cx-r, cy+o, cx-r, cy).
		CubicTo(cx-r, cy-o, cx-o, cy-r, cx, cy-r).
		CubicTo(cx+o, cy-r, cx+r, cy-o, cx+r, cy).
		Close()
}

// Measuring a dashed curve that is off the surface must not use up what the
// curves that are on it are flattened with: the budget is the surface's own,
// small on a small page, and a visible curve flattened after the budget is spent
// would be drawn as straight chords. A dash of 1e30 is the whole path, so the
// stroke must equal the plain one, with the default budget on a small surface.
func TestStrokeDashedOffscreenCurvesDoNotStarveVisibleOnes(t *testing.T) {
	visible := func(p *Path) *Path {
		return p.LineTo(10, 10).CubicTo(10, 70, 60, 70, 60, 10)
	}
	for _, c := range []struct {
		name string
		w, h int
		p    func() *Path
	}{
		{"one huge cubic", 64, 64, func() *Path {
			return visible((&Path{}).MoveTo(-1e9, -1e9).CubicTo(1e9, -1e9, -1e9, 1e9, 1e9, 1e9))
		}},
		{"sixteen huge circles", 200, 200, func() *Path {
			p := &Path{}
			for i := 0; i < 16; i++ {
				circleIn(p, 5e6, 5e6+float64(i)*1e3, 1e6)
			}
			return p.MoveTo(20, 20).CubicTo(20, 220, 180, 220, 180, 20)
		}},
	} {
		style := StrokeStyle{Width: 2, Join: RoundJoin, Dash: []float64{1e30, 1}}
		var a, b Rasterizer
		b.edgeBudget = 1 << 20 // the reference has room for everything
		got, gx, gy, gw, gh, ok := a.StrokeWith(c.p(), style, c.w, c.h)
		style.Dash = nil
		want, wx, wy, ww, wh, ok2 := b.StrokeWith(c.p(), style, c.w, c.h)
		if !ok || !ok2 {
			t.Fatalf("%s: ok %v, reference %v", c.name, ok, ok2)
		}
		bad, worst := 0, 0.0
		for y := 0; y < c.h; y++ {
			for x := 0; x < c.w; x++ {
				d := coverAt(got, gx, gy, gw, gh, x, y) - coverAt(want, wx, wy, ww, wh, x, y)
				if d < 0 {
					d = -d
				}
				if d > 1e-6 {
					bad++
					worst = max(worst, d)
				}
			}
		}
		if bad != 0 {
			t.Errorf("%s: %d pixels differ from the plain stroke, worst %v", c.name, bad, worst)
		}
	}
}

// A culled curve is charged n to the counting allowance and one vertex (its
// chord) to the flattening budget, never n+1 to either: the counting pass does
// not touch the flattening budget, and the chord is the only thing that does.
func TestCulledCurveCostsItsCountingPassOnly(t *testing.T) {
	box := dashBox{0, 0, 64, 64}
	const n = 1 << 14
	cull := &flatCull{box: box, exact: true, lenLeft: n}
	budget := 1000
	// Whole curve far off the box: one chord, however many pieces measuring it takes.
	flattenCubic(nil, 1e6, 1e6, 3e6, -3e6, 2e6, 3e6, 2e6, 2e6, flattenTol, flattenMaxDepth, &budget, cull)
	if budget != 999 {
		t.Errorf("flattening budget %d after one culled curve, want 999", budget)
	}
	spent := n - cull.lenLeft
	ref := n
	var l float64
	lengthCubic(1e6, 1e6, 3e6, -3e6, 2e6, 3e6, 2e6, 2e6, flattenTol, flattenMaxDepth, &ref, &l)
	if want := n - ref; spent != want || spent <= 1 {
		t.Errorf("counting allowance spent %d, a counting pass costs %d", spent, want)
	}
}

// The gate counts edges, not the toggles of the pattern: zero-length dashes
// build no edge at all, so a line of them is not past any budget however many
// there are.
func TestDashGateCountsEdgesNotToggles(t *testing.T) {
	var rz Rasterizer
	rz.edgeBudget = 100
	p := (&Path{}).MoveTo(0, 10).LineTo(64, 10)
	rz.StrokeWith(p, StrokeStyle{Width: 1, Dash: []float64{0, 1}}, 64, 32)
	if rz.Truncated() {
		t.Errorf("a line of zero-length dashes, which build no edge, was truncated")
	}
	// Past the budget in real edges it is still cut: 64 dashes of 4 edges each.
	rz.StrokeWith(p, StrokeStyle{Width: 1, Dash: []float64{1, 1}}, 64, 32)
	if !rz.Truncated() {
		t.Errorf("a line of 32 dashes (128 edges) was not truncated at 100 edges")
	}
}

// A round cap at the end of a short dash is a quarter turn cut into a whole
// number of steps, so a rounding error of 1e-14 in where the dash ends can tip
// it one flat either way. That moves the coverage by no more than the tolerance
// of the disc itself, and this asserts the bound.
func TestStrokeRoundCapPhaseWithinDiscTolerance(t *testing.T) {
	p := (&Path{}).MoveTo(10, 20).CubicTo(-4000, 3000, -4000, -3000, 10, 30).LineTo(60, 30)
	style := StrokeStyle{Width: 3, Dash: []float64{7, 3, 1}, DashPhase: 5.5, Cap: RoundCap, Join: RoundJoin}
	sameStroke(t, "7-3-1", p, style, 64, 48, discTolerance)
}
