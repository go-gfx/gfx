package vector

import (
	"math"
	"math/rand/v2"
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

// A culled curve is charged its counting pass to the counting allowance and
// nothing to the flattening budget: the budget is for what shows.
func TestCulledCurveCostsItsCountingPassOnly(t *testing.T) {
	box := dashBox{0, 0, 64, 64}
	const n = 1 << 14
	cull := &flatCull{box: box, exact: true, lenLeft: n}
	budget := 1000
	// Whole curve far off the box: one chord, however many pieces measuring it takes.
	flattenCubic(nil, 1e6, 1e6, 3e6, -3e6, 2e6, 3e6, 2e6, 2e6, flattenTol, flattenMaxDepth, &budget, cull)
	if budget != 1000 {
		t.Errorf("flattening budget %d after one culled curve, want 1000", budget)
	}
	spent := n - cull.lenLeft
	ref := n
	var l float64
	lengthCubic(1e6, 1e6, 3e6, -3e6, 2e6, 3e6, 2e6, 2e6, flattenTol, flattenMaxDepth, &ref, &l, new(bool))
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

// roundCapCoverBound is the most a pixel's coverage may differ between a dashed
// round-capped stroke whose curves are culled and the stroke of the same path
// flattened in full. A round cap is a quarter turn cut into a whole number of
// steps, so a rounding error of 1e-13 in where a dash ends (the two
// flattenings add the lengths in a different order) can tip it one flat either
// way. The rim moves by at most discTolerance (0.01), but coverage is sampled on
// 4 sub-scanlines (cover.go), so a rim that moves 0.01 px can flip a sample
// row's span by far more than 0.01 of a pixel: the difference is quantised, not
// proportional. Measured: 0.0130 over the 200 seeded strokes below, and 0.0305
// (culled against full flattening) and 0.0433 (against the unmodified main)
// over 60 other random strokes in review. 0.05 is set above the largest of them.
//
// This is a MEASURED margin, not a derived bound: with 4 sub-scanlines one flipped
// sample row changes a pixel's coverage by up to 0.25, so a pixel the flip
// reaches could differ by that much. What the test checks is only that none of
// the sampled strokes does.
const roundCapCoverBound = 0.05

// TestStrokeRoundCapPhaseRandom measures that difference over 200 seeded random
// dashed round-capped strokes of ordinary size (curves that stay within a few
// hundred pixels of a 64x48 surface, so the cull and the full flattening both
// do real work), and holds it under [roundCapCoverBound].
func TestStrokeRoundCapPhaseRandom(t *testing.T) {
	const W, H = 64, 48
	rng := rand.New(rand.NewPCG(7, 11))
	coord := func(span float64) float64 { return (rng.Float64()*2 - 0.5) * span }
	worst := 0.0
	for i := 0; i < 200; i++ {
		p := (&Path{}).MoveTo(coord(W), coord(H))
		for k := 1 + rng.IntN(3); k > 0; k-- {
			if rng.IntN(2) == 0 {
				p.CubicTo(coord(600), coord(600), coord(600), coord(600), coord(W), coord(H))
			} else {
				p.QuadTo(coord(600), coord(600), coord(W), coord(H))
			}
		}
		var dash []float64
		for n := 1 + rng.IntN(4); n > 0; n-- {
			dash = append(dash, 0.5+rng.Float64()*9)
		}
		style := StrokeStyle{Width: 1 + rng.Float64()*5, Dash: dash, DashPhase: rng.Float64() * 10, Cap: RoundCap, Join: RoundJoin}
		var a, b Rasterizer
		a.edgeBudget, b.edgeBudget = 1<<20, 1<<20
		got, gx, gy, gw, gh, ok := a.StrokeWith(p, style, W, H)
		want, wx, wy, ww, wh, ok2 := b.StrokeWith(flatCopy(p), style, W, H)
		if ok != ok2 {
			t.Fatalf("stroke %d: ok %v, in full %v", i, ok, ok2)
		}
		if !ok {
			continue
		}
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				d := math.Abs(coverAt(got, gx, gy, gw, gh, x, y) - coverAt(want, wx, wy, ww, wh, x, y))
				worst = max(worst, d)
				if d > roundCapCoverBound {
					t.Fatalf("stroke %d: pixel %d,%d differs by %v (bound %v)", i, x, y, d, roundCapCoverBound)
				}
			}
		}
	}
	t.Logf("largest coverage difference over 200 random strokes: %.4f (bound %v)", worst, roundCapCoverBound)
}

func TestStrokeRoundCapPhaseWithinMeasuredBound(t *testing.T) {
	p := (&Path{}).MoveTo(10, 20).CubicTo(-4000, 3000, -4000, -3000, 10, 30).LineTo(60, 30)
	style := StrokeStyle{Width: 3, Dash: []float64{7, 3, 1}, DashPhase: 5.5, Cap: RoundCap, Join: RoundJoin}
	sameStroke(t, "7-3-1", p, style, 64, 48, roundCapCoverBound)
}
