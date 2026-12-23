package vector

import "testing"

// The vertices a flattening stores are bounded by a multiple of its budget, for
// culled chords too: a quad whose apex is in the box and whose arms run off a
// million pixels has a culled sibling at every one of the 24 levels on the way
// to the apex, and a path of them must not store 25 vertices a curve for free.
// The bound is written out here (the budget, four times it for free chords, and
// a few vertices a curve for the separators and the last curve's overshoot), so
// the test does not follow a constant it is meant to hold in check.
func TestFlattenInStoredVerticesAreBounded(t *testing.T) {
	const (
		maxPts = 1 << 10
		n      = 1000 // one leaf of the budget each: the budget alone does not stop them
		L      = 1e15
	)
	box := dashBox{0, 0, 64, 64}
	for _, exact := range []bool{false, true} {
		for _, cubic := range []bool{false, true} {
			p := &Path{}
			for i := 0; i < n; i++ {
				p.MoveTo(32-L, 32+L)
				if cubic {
					// Symmetric, so its t=1/2 point is (32, 32), inside the box:
					// y(1/2) = (2(32+L) + 6cy)/8 = 32 for cy = 32-L/3. The curve
					// reaches the box, and has culled siblings down to it.
					p.CubicTo(32-L/3, 32-L/3, 32+L/3, 32-L/3, 32+L, 32+L)
				} else {
					p.QuadTo(32, 32-L, 32+L, 32+L)
				}
			}
			cull := &flatCull{box: box, exact: exact, lenLeft: lenAllowance}
			got := p.flattenIn(flattenTol, cull, maxPts)
			total := 0
			for _, s := range got {
				total += len(s.pts)
			}
			if bound := 5*maxPts + 4*n; total > bound {
				t.Errorf("cubic=%v exact=%v: %d vertices stored, more than the bound %d", cubic, exact, total, bound)
			}
			if !cull.starved {
				t.Errorf("cubic=%v exact=%v: curves were cut short by the budget and it is not said", cubic, exact)
			}
		}
	}
}

// A curve that shows and is flattened coarser than asked because the budget ran
// out says so with Truncated even when no edge was built for it: a dash gap
// builds none, yet its curves spend the flatten budget.
func TestStrokeGapCurvesStarvingFlattenAreTruncated(t *testing.T) {
	// The gap ends a quarter of a curve into the last of the 2001 identical ones.
	arc := 0.0
	lenBudget := 1 << 20
	lengthCubic(2, 2, 44, 2, 44, 28, 2, 2, flattenTol, flattenMaxDepth, &lenBudget, &arc, new(bool))
	L := 2000.25 * arc
	p := (&Path{}).MoveTo(2, 2)
	for i := 0; i < 2000; i++ {
		p.CubicTo(44, 2, 44, 28, 2, 2)
	}
	p.CubicTo(44, 2, 44, 28, 2, 2)
	style := StrokeStyle{Width: 1, Dash: []float64{0, L, 1e9, 1}}
	var a, b Rasterizer
	b.SetEdgeBudget(1 << 22)
	got, gx, gy, gw, gh, ok := a.StrokeWith(p, style, 48, 32)
	want, wx, wy, ww, wh, ok2 := b.StrokeWith(p, style, 48, 32)
	if !ok2 || b.Truncated() {
		t.Fatalf("the large budget does not draw it (ok=%v Truncated=%v)", ok2, b.Truncated())
	}
	if a.Truncated() {
		return
	}
	if !ok {
		t.Fatalf("refused with Truncated=false; the large budget draws it")
	}
	if bad := diffPixels(got, gx, gy, gw, gh, want, wx, wy, ww, wh, 48, 32); bad != 0 {
		t.Errorf("%d px differ from the large-budget stroke, Truncated=false", bad)
	}
}
