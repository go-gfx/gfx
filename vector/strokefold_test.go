package vector

import "testing"

// A run of pieces off the surface, flat or not, dashed or not, must not use up
// what the flattening is given for the curve that shows: the stroke is the same
// as with a budget no run of them could reach (and, for flat runs, as the
// stroke of the path flattened in full, which is what the code before the cull
// drew), and is not marked truncated. 40000 pieces are more than the 32768
// vertices a 64x64 surface flattens into.
func TestStrokeManyOffscreenPiecesDoNotStarveVisibleCurve(t *testing.T) {
	const n = 40000
	for _, kind := range []string{"quad", "cubic", "flat quad", "flat cubic"} {
		for _, dash := range [][]float64{nil, {1e30, 1}, {5, 5}} {
			for _, visibleQuad := range []bool{false, true} {
				// A separator between the pieces must not make each one cost again.
				for _, sep := range []string{"", "line", "move", "close"} {
					testOffscreenRun(t, n, kind, sep, visibleQuad, dash)
				}
			}
		}
	}
}

// offscreenRun is n pieces of the given kind off the surface, then a visible
// curve. The flat pieces go back and forth along a line, so a chord is the
// whole piece.
func offscreenRun(n int, kind, sep string, visibleQuad bool) *Path {
	p := (&Path{}).MoveTo(-500, -500)
	for i := 0; i < n; i++ {
		switch sep {
		case "line":
			p.LineTo(-500, -500)
		case "move":
			p.MoveTo(-500, -500)
		case "close":
			p.Close().MoveTo(-500, -500)
		}
		switch kind {
		case "quad":
			p.QuadTo(-480, -520, -500, -500)
		case "cubic":
			p.CubicTo(-480, -520, -460, -480, -500, -500)
		case "flat quad":
			if i%2 == 0 {
				p.QuadTo(-495, -500, -490, -500)
			} else {
				p.QuadTo(-495, -500, -500, -500)
			}
		default: // flat cubic
			if i%2 == 0 {
				p.CubicTo(-497, -500, -493, -500, -490, -500)
			} else {
				p.CubicTo(-493, -500, -497, -500, -500, -500)
			}
		}
	}
	p.MoveTo(10, 10)
	if visibleQuad {
		return p.QuadTo(35, 70, 60, 10)
	}
	return p.CubicTo(10, 70, 60, 70, 60, 10)
}

// diffPixels counts the pixels of a w x h surface where two coverages differ.
func diffPixels(got []float64, gx, gy, gw, gh int, want []float64, wx, wy, ww, wh, w, h int) int {
	bad := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if d := coverAt(got, gx, gy, gw, gh, x, y) - coverAt(want, wx, wy, ww, wh, x, y); d > 1e-6 || d < -1e-6 {
				bad++
			}
		}
	}
	return bad
}

func testOffscreenRun(t *testing.T, n int, kind, sep string, visibleQuad bool, dash []float64) {
	t.Helper()
	style := StrokeStyle{Width: 2, Join: RoundJoin, Dash: dash}
	p := offscreenRun(n, kind, sep, visibleQuad)
	var a, b Rasterizer
	b.SetEdgeBudget(1 << 20)
	got, gx, gy, gw, gh, ok := a.StrokeWith(p, style, 64, 64)
	want, wx, wy, ww, wh, ok2 := b.StrokeWith(p, style, 64, 64)
	if !ok2 || b.Truncated() {
		// Even the large budget cannot build the edges of the run (an undashed
		// stroke builds a join at every one of them): then the stroke must say so,
		// never draw something else without a word.
		if ok && !a.Truncated() {
			t.Errorf("%s dash %v: the large budget is truncated, the default stroke is drawn whole", kind, dash)
		}
		return
	}
	if a.Truncated() && dash == nil {
		// An undashed stroke builds the edges of every piece, off the surface or
		// not, so a run of 40000 can be past the edge budget of a 64x64 surface:
		// a stated truncation, which is the honest answer.
		return
	}
	if !ok {
		t.Errorf("%s visibleQuad=%v dash %v sep %q: refused (Truncated=%v), the large budget draws it", kind, visibleQuad, dash, sep, a.Truncated())
		return
	}
	if bad := diffPixels(got, gx, gy, gw, gh, want, wx, wy, ww, wh, 64, 64); bad != 0 || a.Truncated() {
		t.Errorf("%s visibleQuad=%v dash %v: %d px differ from the large-budget stroke, Truncated=%v", kind, visibleQuad, dash, bad, a.Truncated())
	}
	// Flat runs flatten to one vertex a piece, so the path flattened in full
	// is small: it is what the code before the cull drew.
	if kind == "flat quad" || kind == "flat cubic" {
		var c Rasterizer
		c.SetEdgeBudget(1 << 20)
		full, fx, fy, fw, fh, ok3 := c.StrokeWith(flatCopy(p), style, 64, 64)
		if !ok3 {
			t.Fatalf("%s dash %v: full flattening refused", kind, dash)
		}
		if bad := diffPixels(got, gx, gy, gw, gh, full, fx, fy, fw, fh, 64, 64); bad != 0 {
			t.Errorf("%s visibleQuad=%v dash %v: %d px differ from the stroke of the full flattening", kind, visibleQuad, dash, bad)
		}
	}
}

// The pieces that miss the box cost the flattening budget nothing, so the
// visible curve is flattened exactly as if it were alone with the same budget;
// an exact cull records the true length of a non-flat culled piece only.
func TestFlattenInCulledPiecesAreFree(t *testing.T) {
	box := dashBox{0, 0, 64, 64}
	const maxPts = 1 << 10
	visible := func(p *Path) *Path {
		return p.MoveTo(10, 10).CubicTo(10, 70, 60, 70, 60, 10)
	}
	alone := visible(&Path{}).flattenIn(flattenTol, &flatCull{box: box, lenLeft: lenAllowance}, maxPts)
	for _, kind := range []string{"quad", "cubic", "flat quad", "flat cubic"} {
		for _, exact := range []bool{false, true} {
			p := offscreenRun(3000, kind, "", false)
			cull := &flatCull{box: box, exact: exact, lenLeft: lenAllowance}
			got := p.flattenIn(flattenTol, cull, maxPts)
			last := got[len(got)-1]
			if len(last.pts) != len(alone[0].pts) {
				t.Errorf("%s exact=%v: the visible curve has %d vertices, alone %d", kind, exact, len(last.pts), len(alone[0].pts))
				continue
			}
			for i := range last.pts {
				if last.pts[i] != alone[0].pts[i] {
					t.Errorf("%s exact=%v: vertex %d is %v, alone %v", kind, exact, i, last.pts[i], alone[0].pts[i])
					break
				}
			}
			recorded := 0
			for _, s := range got {
				recorded += len(s.over)
			}
			want := 0
			if exact && (kind == "quad" || kind == "cubic") {
				want = 3000
			}
			if recorded != want {
				t.Errorf("%s exact=%v: %d lengths recorded, want %d", kind, exact, recorded, want)
			}
		}
	}
}
