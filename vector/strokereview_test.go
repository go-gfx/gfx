package vector

import (
	"math"
	"math/rand/v2"
	"runtime"
	"testing"
	"time"
)

// flatCopy is c with every curve flattened in full, so a stroke of it is the
// reference for a stroke of c.
func flatCopy(c *Path) *Path {
	full := &Path{}
	for _, s := range c.flatten(flattenTol) {
		for j, p := range s.pts {
			if j == 0 {
				full.MoveTo(p.x, p.y)
			} else {
				full.LineTo(p.x, p.y)
			}
		}
		if s.closed {
			full.Close()
		}
	}
	return full
}

// sameStroke fails the test when the stroke of c differs from the stroke of its
// full flattening by more than tol at any pixel of a w x h surface.
func sameStroke(t *testing.T, name string, c *Path, style StrokeStyle, w, h int, tol float64) {
	t.Helper()
	var a, b Rasterizer
	// Room for a curve flattened at a huge scale, so neither is cut short.
	a.edgeBudget, b.edgeBudget = 1<<20, 1<<20
	got, gx, gy, gw, gh, ok := a.StrokeWith(c, style, w, h)
	want, wx, wy, ww, wh, ok2 := b.StrokeWith(flatCopy(c), style, w, h)
	if ok != ok2 {
		t.Fatalf("%s: ok %v, in full %v", name, ok, ok2)
	}
	if !ok {
		return
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			g, f := coverAt(got, gx, gy, gw, gh, x, y), coverAt(want, wx, wy, ww, wh, x, y)
			if d := g - f; d > tol || d < -tol {
				t.Fatalf("%s: pixel %d,%d coverage %v, in full %v", name, x, y, g, f)
			}
		}
	}
}

// A dash pattern is measured along the whole curve, including the stretch that
// leaves the surface, so a stretch ended in a chord would move every dash after
// it. Dashed strokes equal the stroke of the full flattening.
func TestStrokeCullKeepsDashPhase(t *testing.T) {
	const W, H = 64, 48
	excursion := (&Path{}).MoveTo(10, 20).CubicTo(-4000, 3000, -4000, -3000, 10, 30).LineTo(60, 30)
	quad := (&Path{}).MoveTo(5, 5).QuadTo(9000, -9000, 60, 30).LineTo(5, 40)
	for _, c := range []struct {
		name string
		p    *Path
		dash []float64
	}{
		{"cubic", excursion, []float64{7, 5}},
		{"quad", quad, []float64{4, 3, 2}},
		{"closed", (&Path{}).MoveTo(10, 20).CubicTo(-4000, 3000, -4000, -3000, 10, 30).LineTo(60, 30).Close(), []float64{9, 2}},
	} {
		style := StrokeStyle{Width: 3, Dash: c.dash, DashPhase: 1.5}
		sameStroke(t, c.name, c.p, style, W, H, 1e-6)
		style.Cap, style.Join = RoundCap, RoundJoin
		// A round cap is a quarter turn cut into 1+int(sweep/step) flats, and
		// a quarter turn is an exact number of steps: a rounding error of
		// 1e-13 in the dash end (the culled and full flattenings sum their
		// lengths in a different order) tips int() to one flat more or less.
		// Both polygons stay within discTolerance of the circle, but
		// coverage is sampled on 4 sub-scanlines (cover.go:14), so a rim
		// move of 0.01 px can swing a pixel by far more than tol*sqrt2.
		// The bound is the measured one, roundCapCoverBound, found by
		// TestStrokeRoundCapPhaseRandom over random strokes.
		sameStroke(t, c.name+"-round", c.p, style, W, H, roundCapCoverBound)
	}
}

// The box the cull keeps is the real reach of the stroke: a stroke wider than
// the surface by tens of millions of pixels still shows where its centre line
// is.
func TestStrokeCullReachIsNotCapped(t *testing.T) {
	const W, H = 64, 48
	for _, c := range []struct {
		name  string
		p     *Path
		width float64
		join  LineJoin
	}{
		{"bevel", (&Path{}).MoveTo(-2e7, -1e6).QuadTo(-1.05e7, 500, -2e7, 1e6), 4e7, BevelJoin},
		{"miter", (&Path{}).MoveTo(-2e7, -1e7).LineTo(-1e7, 0).LineTo(-2e7, 1e7), 3e7, MiterJoin},
	} {
		style := StrokeStyle{Width: c.width, Join: c.join}
		sameStroke(t, c.name, c.p, style, W, H, 1e-6)
		var rz Rasterizer
		rz.edgeBudget = 1 << 20
		cov, ox, oy, w, h, ok := rz.StrokeWith(c.p, style, W, H)
		if !ok || rz.Truncated() {
			t.Fatalf("%s: ok %v, truncated %v", c.name, ok, rz.Truncated())
		}
		if got := coverAt(cov, ox, oy, w, h, W/2, H/2); math.Abs(got-1) > 1e-9 {
			t.Fatalf("%s: centre coverage %v, want 1", c.name, got)
		}
	}
}

// A plot of a few thousand samples that swings the whole height of a tall
// surface is ordinary content: it is drawn whole, not cut short.
func TestStrokeDensePlotNotTruncated(t *testing.T) {
	// Skipped under the race detector only (5 minutes there, which timed out
	// the package), never under -short: the arch (amd64) and arch (arm64)
	// lanes of ci.yml run it with plain `go test ./...`.
	if raceEnabled {
		t.Skip("a dense plot is minutes of sweep under the race detector")
	}
	var rz Rasterizer
	// 3200 samples are some 1.4e7 counted rows: past the 1.26e7 an earlier limit
	// allowed a 4096 page, and about 2 s of sweep.
	p := fullHeightPlot(3200)
	if _, _, _, _, _, ok := rz.StrokeWith(p, StrokeStyle{Width: 1, Join: BevelJoin}, 256, 4096); !ok {
		t.Fatal("nothing drawn")
	}
	if rz.Truncated() {
		t.Errorf("a 3200-sample full-height plot was truncated")
	}
}

// Far off the box a cubic is ended in chords: culling yields fewer points than
// flattening to tolerance, and the same points when the curve crosses the box.
func TestFlattenCubicCullsWhatMissesTheBox(t *testing.T) {
	box := &flatCull{box: dashBox{x0: 0, y0: 0, x1: 16, y1: 16}}
	count := func(o, c1x, c1y, c2x, c2y float64, cull *flatCull) int {
		budget := flattenMaxCurvePoints
		return len(flattenCubic(nil, o, o, c1x, c1y, c2x, c2y, o+4, o+4, flattenTol, flattenMaxDepth, &budget, cull))
	}
	if far, full := count(1000, 1e6, 1e6, 1e6, -1e6, box), count(1000, 1e6, 1e6, 1e6, -1e6, nil); far*8 >= full {
		t.Fatalf("a cubic far off the box kept %d points, unculled %d", far, full)
	}
	if near, full := count(1, 4, 12, 12, 4, box), count(1, 4, 12, 12, 4, nil); near != full {
		t.Fatalf("a cubic inside the box kept %d points, unculled %d", near, full)
	}
}

// The work of a stroke of far-off geometry is counted, not timed: the points
// flattened and the edges built stay a small number however far off the controls
// are.
func TestStrokeExtremeGeometryWorkCounted(t *testing.T) {
	const W, H = 48, 32
	for _, p := range []*Path{
		extremeCurve(),
		(&Path{}).MoveTo(1, 1).QuadTo(1e9, -1e9, 5, 5),
		(&Path{}).MoveTo(-1e9, 1).CubicTo(-1e9, 1e9, 1e9, -1e9, 1e9, 1),
	} {
		style := StrokeStyle{Width: 1}
		cull := &flatCull{box: strokeCullBox(style, W, H)}
		points := 0
		for _, s := range p.flattenIn(flattenTol, cull, flattenMaxPathPoints) {
			points += len(s.pts)
		}
		if points > 512 {
			t.Errorf("flattening far-off geometry kept %d points", points)
		}
		var rz Rasterizer
		rz.StrokeWith(p, style, W, H)
		if n := rz.EdgeCount(); n > 4096 {
			t.Errorf("stroke of far-off geometry built %d edges", n)
		}
	}
}

// fullHeightPlot is a plot of n samples that swings the whole height of a tall
// surface.
func fullHeightPlot(n int) *Path {
	p := (&Path{}).MoveTo(0, 0)
	for i := 0; i < n; i++ {
		p.LineTo(float64(1+i%200), float64(4095*((i+1)%2)))
	}
	return p
}

// TestRowsCountedLazily pins the point of the lazy count: a stroke far from the
// row limit never counts its rows while it is built, and the count asked for
// afterwards is the exact one, counted once.
func TestRowsCountedLazily(t *testing.T) {
	var rz Rasterizer
	rz.StrokeWith(fullHeightPlot(8), StrokeStyle{Width: 1, Join: BevelJoin}, 256, 4096)
	if rz.so.rowsAt != 0 || rz.so.rows != 0 {
		t.Fatalf("rows counted while building: %v rows over %d edges", rz.so.rows, rz.so.rowsAt)
	}
	n := len(rz.so.edges)
	if got := rz.so.swept(); got < 7*4095 || got > float64(n)*4096 || rz.so.rowsAt != n {
		t.Errorf("swept %v rows over %d of %d edges", got, rz.so.rowsAt, n)
	}
	if again := rz.so.swept(); again != rz.so.rows {
		t.Errorf("second count %v, first %v", again, rz.so.rows)
	}
}

// TestFullLazyGuardIsTight pins the coefficient of the lazy guard in full: an
// edge not yet counted may add a whole surface height of rows, so full-height
// edges must make full report true exactly when the exact count reaches the row
// limit, and never false once it has. A guard that assumed less per edge would
// answer false here and let the stroke run past the limit.
func TestFullLazyGuardIsTight(t *testing.T) {
	const H = 64
	for _, split := range []int{0, 1, 3} { // edges counted before the test's own
		for k := split + 1; k <= 24; k++ {
			o := strokeOut{limit: 1 << 30, clipH: H, rowLimit: float64(k * H)}
			o.reset(nil)
			for i := 0; i < split; i++ {
				o.edges = append(o.edges, edge{5, 0, 5, H})
			}
			if split > 0 {
				o.catchUp()
			}
			for i := split; i < k-1; i++ {
				o.edges = append(o.edges, edge{5, -H, 5, 2 * H}) // past both sides, H rows
			}
			if o.full() {
				t.Fatalf("split %d, k %d: full with %d edges of %d", split, k, k-1, k)
			}
			o.edges = append(o.edges, edge{5, H, 5, 0}) // wound the other way
			if !o.full() {
				t.Fatalf("split %d, k %d: not full at %v rows of %v", split, k, o.swept(), o.rowLimit)
			}
			if o.rows != o.rowLimit {
				t.Fatalf("split %d, k %d: counted %v rows, want %v", split, k, o.rows, o.rowLimit)
			}
		}
	}
}

// BenchmarkStrokeZigzag is the cost per counted row: it reports the rows the
// stroke swept, so ns/row is the time budget the row limit stands for.
func BenchmarkStrokeZigzag(b *testing.B) {
	p := fullHeightPlot(2000)
	var rz Rasterizer
	style := StrokeStyle{Width: 1, Join: BevelJoin}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rz.StrokeWith(p, style, 256, 4096)
	}
	b.ReportMetric(rz.so.swept(), "rows/op")
}

// A dashed path is flattened in full, so its dashes keep their phase; its work
// is still bounded by the points a curve and a path may have, the pieces a dash
// may be cut into and the edge budget, however far off the curves are.
func TestStrokeDashedExtremeGeometryBounded(t *testing.T) {
	const W, H = 64, 48
	p := &Path{}
	for i := 0; i < 24; i++ {
		f := float64(i + 1)
		p.MoveTo(f, f).CubicTo(-1e9*f, 1e9, 1e9, -1e9*f, 5+f, 5)
	}
	style := StrokeStyle{Width: 3, Dash: []float64{7, 5}, DashPhase: 1.5}
	var rz Rasterizer
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	rz.StrokeWith(p, style, W, H)
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	t.Logf("took %v, %d points, %d edges, %d MiB", took, rz.ds.flat, rz.EdgeCount(), (after.TotalAlloc-before.TotalAlloc)>>20)
	// The points are tied to the surface's edge budget, as an undashed stroke's
	// are: met a curve at a time, so one curve's points over it. 16 bytes each.
	if limit := max(defaultBudgetFor(W, H), minFlattenPoints); rz.ds.flat > limit+flattenMaxCurvePoints {
		t.Errorf("flattened %d points, limit %d", rz.ds.flat, limit)
	}
	if n, limit := rz.EdgeCount(), defaultBudgetFor(W, H)+maxPieceEdges; n > limit {
		t.Errorf("built %d edges, limit %d", n, limit)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > raceSlack()*4<<20 {
		t.Errorf("allocated %d MiB", got>>20)
	}
}

// hostileCubics is n cubics with every point up to 1e7 from the surface, from a
// fixed seed.
func hostileCubics(n int) *Path {
	r := rand.New(rand.NewPCG(1, 2))
	c := func() float64 { return (r.Float64()*2 - 1) * 1e7 }
	p := &Path{}
	for i := 0; i < n; i++ {
		p.MoveTo(c(), c()).CubicTo(c(), c(), c(), c(), c(), c())
	}
	return p
}

// What one stroke may hold is tied to the surface it is drawn on: its edges are
// at most the budget (and one piece), the points its curves were flattened into
// at most that many again (16 bytes each, 32 for the edges), and the dash runs
// at most one per two pieces. Whatever the width, the miter limit or the dash
// pattern, a small surface is not charged for the room a large one has.
func TestStrokeMemoryTiedToSurface(t *testing.T) {
	const W, H = 9, 7
	limit := defaultBudgetFor(W, H)
	p := hostileCubics(256)
	for _, style := range []StrokeStyle{
		{Width: 2, MiterLimit: 1e7},                  // a miter reach of 1e7 half widths
		{Width: 2e6},                                 // a stroke wider than the cubics are far
		{Width: 2e6, MiterLimit: 1e7},                // both
		{Width: 2, MiterLimit: 1e7, Join: RoundJoin}, // a limit no join reads
		{Width: 2, MiterLimit: 1e7, Join: BevelJoin},
		{Width: 2, MiterLimit: 1e7, Dash: []float64{3, 2}}, // dashes measured along the same curves
		{Width: 2e6, Dash: []float64{0.25}},
	} {
		var rz Rasterizer
		n := allocated(func() { rz.StrokeWith(p, style, W, H) })
		if e := rz.EdgeCount(); e > limit+maxPieceEdges {
			t.Errorf("%+v: built %d edges, limit %d", style, e, limit)
		}
		if f := rz.ds.flat; f > max(limit, minFlattenPoints)+flattenMaxCurvePoints {
			t.Errorf("%+v: flattened %d points, limit %d", style, f, limit)
		}
		// 32 bytes an edge, 16 a point, doubling growth, and the sweep.
		if ceiling := raceSlack() * uint64(8*limit) * 32; n > ceiling {
			t.Errorf("%+v: allocated %d KiB, ceiling %d KiB", style, n>>10, ceiling>>10)
		}
	}
}

// A dash too fine for its line, on a stroke wide enough that every piece
// shows, is held to the budget: a piece is at least four edges, so dashes and
// gaps past half the budget are cut for nothing and kept in memory.
func TestStrokeDashPiecesTiedToBudget(t *testing.T) {
	for _, s := range []struct{ w, h int }{{1, 4096}, {64, 48}} {
		limit := defaultBudgetFor(s.w, s.h)
		for _, length := range []float64{1e5, 1e8} {
			p := (&Path{}).MoveTo(0.5, -length).LineTo(0.5, length)
			style := StrokeStyle{Width: 8000, Dash: []float64{0.25}}
			var rz Rasterizer
			n := allocated(func() { rz.StrokeWith(p, style, s.w, s.h) })
			if e := rz.EdgeCount(); e > limit+maxPieceEdges {
				t.Errorf("%dx%d, line %g: %d edges, limit %d", s.w, s.h, length, e, limit)
			}
			// The edges, the runs and their points at 32, 64 and 32 bytes per
			// four edges, each grown by doubling, and the sweep over the edges.
			if ceiling := raceSlack() * uint64(112*limit); n > ceiling+4<<20 {
				t.Errorf("%dx%d, line %g: allocated %d MiB, ceiling %d MiB", s.w, s.h, length, n>>20, ceiling>>20)
			}
		}
	}
}

// takeOver with no cull, or with nothing recorded, hands back what it was
// given; it never reaches into a nil cull. The recover turns a nil dereference
// into an assertion, so the guard is held by a failed check and not by a crash.
func TestTakeOverWithoutCullChangesNothing(t *testing.T) {
	over := []segOver{{i: 1, l: 2}}
	check := func(name string, cull *flatCull) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s: takeOver panicked: %v", name, r)
			}
		}()
		if got := takeOver(over, cull); len(got) != 1 || got[0] != over[0] {
			t.Errorf("%s: takeOver = %v, want %v", name, got, over)
		}
	}
	check("nil cull", nil)
	check("empty cull", &flatCull{})
	c := &flatCull{over: []segOver{{i: 3, l: 4}}}
	if got := takeOver(over, c); len(got) != 2 || got[1].i != 3 || len(c.over) != 0 {
		t.Errorf("takeOver = %v, cull left %v", got, c.over)
	}
}
