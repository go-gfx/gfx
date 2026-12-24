package vector

import (
	"math"
	"slices"
)

// room makes s able to take one more element without append's growth, which
// past a few hundred elements is 1.25 times: a slice grown to n that way has
// allocated about 5n in all, and each array a dash run was cut in stays alive
// until the stroke ends. Doubling allocates 2n and keeps no more than that.
func room[S ~[]E, E any](s S) S {
	if len(s) == cap(s) {
		return slices.Grow(s, max(len(s), 64))
	}
	return s
}

// A LineCap says how the open end of a stroke is finished.
type LineCap int

// The three caps every drawing model has.
const (
	// ButtCap stops the stroke square at the end point.
	ButtCap LineCap = iota
	// RoundCap finishes it with a half disc.
	RoundCap
	// SquareCap carries it half a width past the end point.
	SquareCap
)

// A LineJoin says how two segments of a stroke meet.
type LineJoin int

// The three joins every drawing model has.
const (
	// MiterJoin carries the two outer edges to where they cross, unless that
	// point is further away than the miter limit allows, in which case the
	// join is bevelled instead.
	MiterJoin LineJoin = iota
	// RoundJoin fills the corner with a disc.
	RoundJoin
	// BevelJoin closes the corner with a straight line.
	BevelJoin
)

// defaultMiterLimit is the ratio every drawing model starts from: a corner
// sharper than about eleven degrees is bevelled rather than spiked.
const defaultMiterLimit = 10

// A StrokeStyle is everything about a stroke except where it goes.
//
// The zero value is butt caps and miter joins, which is what PostScript, PDF,
// SVG and Canvas all start from — set Width to something useful.
type StrokeStyle struct {
	Width      float64
	Cap        LineCap
	Join       LineJoin
	MiterLimit float64 // zero means the usual ten
	// Dash is the pattern of on and off lengths, beginning with an on length.
	// An odd pattern repeats to become even, so a single length means equal
	// dashes and gaps. An empty pattern draws a solid line.
	Dash      []float64
	DashPhase float64
}

// Stroke rasterises the path as a line of the given width into a per-pixel
// coverage grid (row-major, values 0..1) over the integer box [ox,oy,w,h]
// clamped to the [0,clampW) x [0,clampH) surface, with round caps and round
// joins. It is [Rasterizer.StrokeWith] with the style that needs no decisions.
//
// It returns ok=false — and an untouched grid — for a nil path, width <= 0, a
// path with no strokeable segment, or one whose bounds fall entirely off the
// clamp surface. The returned grid aliases the Rasterizer's scratch and is
// valid only until the next Fill or Stroke.
func (rz *Rasterizer) Stroke(pth *Path, width float64, clampW, clampH int) (cov []float64, ox, oy, w, h int, ok bool) {
	return rz.StrokeWith(pth, StrokeStyle{Width: width, Cap: RoundCap, Join: RoundJoin}, clampW, clampH)
}

// StrokeWith rasterises the path as a line drawn in the given style. A stroke
// is made of a piece per segment, a piece per corner and a piece per end; they
// all go into one edge list, wound the same way round, and the whole of it is
// filled once under the nonzero rule.
//
// Rasterising each piece on its own and keeping the greater coverage would
// look like the same thing and is not. Two pieces that meet along a shared
// edge each cover part of the pixel that edge cuts, and the greater of two
// halves is a half. A finely cut curve — the way every plotting program writes
// one — is nothing but such seams, and would come out at half its colour,
// combed through with lighter notches at every vertex.
func (rz *Rasterizer) StrokeWith(pth *Path, style StrokeStyle, clampW, clampH int) (cov []float64, ox, oy, w, h int, ok bool) {
	rz.filled = false
	if pth == nil || style.Width <= 0 {
		return nil, 0, 0, 0, 0, false
	}
	out := rz.strokeEdges(pth, style, clampW, clampH)
	if rz.sc.stopped || len(out.edges) == 0 {
		return nil, 0, 0, 0, 0, false
	}
	ox, oy, w, h, ok = clampBox(out.minX, out.minY, out.maxX, out.maxY, clampW, clampH)
	if !ok {
		return nil, 0, 0, 0, 0, false
	}
	cov = rz.covScratch(w * h)
	coverInto(cov, out.edges, NonZero, ox, oy, w, h, pathSS, &rz.sc)
	return cov, ox, oy, w, h, true
}

// polyline is one run of the stroke: a list of points and whether it closes
// back on itself.
type polyline struct {
	pts    []point
	closed bool
	over   []segOver // segments that stand for a longer arc; see [flatCull]
}

// A strokeOut collects what a stroke is made of: the edges of every piece, and
// the box the stroke truly covers. That box is not quite the box of those
// edges — a round end or corner is drawn as a polygon that falls a hair inside
// the circle it stands for, and the box has to be the circle's.
type strokeOut struct {
	edges                  []edge
	minX, minY, maxX, maxY float64
	limit                  int     // edges past which no further piece is begun
	truncated              bool    // a piece was refused for want of budget
	rows                   float64 // scanlines the first rowsAt edges cross, on the surface
	rowsAt                 int     // how many edges rows has counted
	clipH                  float64 // the surface's height, in rows
	rowLimit               float64 // rows past which no further piece is begun
}

// maxStrokeRows is how many (edge, scanline) crossings one stroke may ask of
// the sweep: its cost is that count (times a log), whatever the number of edges,
// and an edge as long as the surface is tall costs a row per scanline. The limit
// is a time budget, calibrated on a Ryzen 9 7950X at about 127 ns a counted row
// (BenchmarkStrokeZigzag: 8.66e6 rows in 1.10 s), so 2^25 rows. That figure is
// not a ceiling: a row costs more the more edges are active on it (the sweep
// sorts them per sub-scanline), and measured worst cases at the cap are 6.5 s
// (194 ns a row, the zigzag shape), 10.7 s to 17.3 s (300k one-segment
// full-height subpaths, 4096x4096 and 4032x64) and about 9 s (one cubic of width
// 1e17 with round joins on a 1x512 surface; 12 s on 386). Merge base: 8.2 s and
// 107 s on the 1x512 and 1x2000 surfaces. Charging rows by the active edges
// they cross is left to a follow-up, together with the coverage pass of fills.
// The cap does not depend on the surface: the
// edge budget already grows with the surface. A plot of several thousand
// full-height samples on a 4096 page is a few 1e7 rows at the most and fits; a
// stroke past it is refused further pieces like one past its edge budget.
const maxStrokeRows = 1 << 25

// DefaultStrokeEdgeBudget is how many edges one stroke may build unless
// [Rasterizer.SetEdgeBudget] says otherwise: 2^20 edges, 32 MiB of edges, and
// with the flattening, the dash runs and the sweep's own tables a measured peak
// heap of 205 MiB above the path's own (400000 quads whose apex shows on a
// 4096x4096 surface, their arms 1e15 off it: the flattening holds 7.57 million
// vertices, 115 MiB of capacity, sampled with the collector at 5%; the bytes
// allocated over a stroke are churn that grows with the input, and not a
// ceiling). The sweep also
// keeps 16 B for each edge it parks off the box, and the [Rasterizer] holds that
// capacity for its next stroke: 8.7 MiB after a zigzag of 1048004 edges left of a
// 4096x4096 surface (peak 131 MiB there, 126 MiB without parking), and about
// 17 MiB if all 2^20 are parked at once. A round cap
// or join is hundreds of edges and a dashed line is as many pieces as it
// likes, so the count of pieces alone does not bound the work; this does.
// Pieces are all-or-nothing, so a stroke can pass it by at most [maxPieceEdges].
const DefaultStrokeEdgeBudget = 1 << 20

// defaultBudgetFor is the budget a stroke gets when none was set: 256 edges per
// unit of the surface's half-perimeter (a piece past that is far below a pixel
// for any drawing a surface can show), at least 2^14 and at most
// [DefaultStrokeEdgeBudget]. It depends on the surface alone, so a small page
// is not charged for a large one's room. The sum is taken in float so a
// 32-bit int cannot overflow.
func defaultBudgetFor(w, h int) int {
	n := 256 * (float64(w) + float64(h))
	if !(n >= 1<<14) {
		return 1 << 14
	}
	if n > DefaultStrokeEdgeBudget {
		return DefaultStrokeEdgeBudget
	}
	return int(n)
}

// maxPieceEdges is the most edges one piece (a segment, a join, a cap) adds.
const maxPieceEdges = 1100

// pollEvery is how many pieces pass between two calls of the stop function.
const pollEvery = 64

// full reports whether the edge budget is spent.
func (o *strokeOut) full() bool {
	if len(o.edges) >= o.limit {
		return true
	}
	// Each uncounted edge adds at most clipH rows: when even that cannot reach
	// the limit, the exact count is not needed yet.
	if float64(len(o.edges)-o.rowsAt)*o.clipH+o.rows < o.rowLimit {
		return false
	}
	o.catchUp()
	return o.rows >= o.rowLimit
}

// reset empties the accumulator, keeping whatever room the last stroke needed.
func (o *strokeOut) reset(edges []edge) {
	o.edges = edges[:0]
	o.rows, o.rowsAt = 0, 0
	o.minX, o.minY = math.Inf(1), math.Inf(1)
	o.maxX, o.maxY = math.Inf(-1), math.Inf(-1)
}

// cover widens the box to take in one point.
func (o *strokeOut) cover(x, y float64) {
	o.minX, o.minY = math.Min(o.minX, x), math.Min(o.minY, y)
	o.maxX, o.maxY = math.Max(o.maxX, x), math.Max(o.maxY, y)
}

// poly adds a closed polygon, always wound the same way round. The nonzero
// rule counts which way an outline turns, so a piece wound against the others
// would cancel where the two overlap and cut a hole in the stroke.
func (o *strokeOut) poly(pts []point) {
	if signedArea(pts) < 0 {
		for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
			pts[i], pts[j] = pts[j], pts[i]
		}
	}
	if len(o.edges)+len(pts) > cap(o.edges) {
		o.edges = slices.Grow(o.edges, max(len(o.edges), len(pts), 64))
	}
	for i := range pts {
		j := (i + 1) % len(pts)
		o.edges = append(o.edges, edge{pts[i].x, pts[i].y, pts[j].x, pts[j].y})
		o.cover(pts[i].x, pts[i].y)
	}
}

// swept is the exact count of rows the stroke's edges cross.
func (o *strokeOut) swept() float64 {
	o.catchUp()
	return o.rows
}

// catchUp counts the rows of the edges built since the last count: the work
// is kept off the per-edge path and done only when the limit could be near.
// Plain comparisons, not min and max, which handle NaN; a NaN end adds nothing.
func (o *strokeOut) catchUp() {
	rows, clipH := 0.0, o.clipH
	for _, e := range o.edges[o.rowsAt:] {
		y0, y1 := e.y0, e.y1
		if y0 > y1 {
			y0, y1 = y1, y0
		}
		if y0 < 0 {
			y0 = 0
		}
		if y1 > clipH {
			y1 = clipH
		}
		if y1 > y0 {
			rows += y1 - y0
		}
	}
	o.rows += rows
	o.rowsAt = len(o.edges)
}

// segment adds the rectangle a straight run of the stroke covers. A segment
// that goes nowhere covers no rectangle; the cap or corner at that point is
// what shows.
func (o *strokeOut) segment(a, b point, hw float64) {
	dx, dy := b.x-a.x, b.y-a.y
	l := math.Hypot(dx, dy)
	if l == 0 {
		return
	}
	nx, ny := -dy/l*hw, dx/l*hw
	o.poly([]point{
		{a.x + nx, a.y + ny}, {b.x + nx, b.y + ny},
		{b.x - nx, b.y - ny}, {a.x - nx, a.y - ny},
	})
}

// maxReach caps how far past the surface the stroke box reaches. It is far
// beyond any width a path can carry (maxCoord), so it only keeps a miter limit
// of 1e300 from making the box infinite; it must not be near a width a drawing
// can ask for, or the box stops holding what the stroke can show.
const maxReach = 1e30

// strokeCullBox is the part of the plane a stroke can show in: the surface, widened
// by the farthest a join or cap reaches past its vertex: the miter limit times
// the half width for a miter join, and under twice the half width for a round
// or bevel join and either cap (a square cap reaches 1.42 of it). Only a miter
// join takes the limit into account, so a huge MiterLimit costs a bevel or round
// stroke no reach. A cull or a dash cut inside the box loses nothing.
func strokeCullBox(style StrokeStyle, w, h int) dashBox {
	f := 1.0
	if style.Join == MiterJoin {
		ml := style.MiterLimit
		if ml <= 0 {
			ml = defaultMiterLimit
		}
		f = math.Max(ml, 1)
	}
	m := math.Min(style.Width/2*(f+1)+1, maxReach)
	return dashBox{-m, -m, float64(w) + m, float64(h) + m}
}

// strokeEdges works out every piece a stroke is made of, over the rasteriser's
// own scratch so a stream of strokes allocates nothing.
func (rz *Rasterizer) strokeEdges(pth *Path, style StrokeStyle, clampW, clampH int) *strokeOut {
	hw := style.Width / 2
	o := &rz.so
	o.reset(o.edges)
	o.clipH = float64(clampH)
	o.rowLimit = rz.rowBudget
	if o.rowLimit <= 0 {
		o.rowLimit = maxStrokeRows
	}
	rz.sc.stopped = false
	o.limit = rz.edgeBudget
	if o.limit <= 0 {
		o.limit = defaultBudgetFor(clampW, clampH)
	}
	o.truncated = false
	// A width or limit that is not a plain number, or so large that the
	// arithmetic on it has no meaning, draws nothing.
	if !(style.Width <= maxCoord) || math.IsNaN(style.MiterLimit) || math.IsInf(style.MiterLimit, 0) {
		return o
	}
	box := strokeCullBox(style, clampW, clampH)
	// stopped polls the caller's stop function every pollEvery pieces and
	// reports whether the stroke is to end here, over budget or abandoned.
	n := 0
	stopped := func() bool {
		if o.full() {
			o.truncated = true
			return true
		}
		if n++; n%pollEvery == 0 && rz.sc.stop != nil && rz.sc.stop() {
			rz.sc.stopped = true
			return true
		}
		return false
	}
	// The runs cut count the edges they will build, four to a segment that has a
	// length (a zero-length dash builds none, so a line of them is never cut
	// short): past the budget the dashes alone have built more edges than it
	// holds, so what is cut after that is never drawn but is held in memory. The
	// stop function is asked every pollEvery pieces (made, dashes and gaps), so it
	// does not wait for the whole line to be cut either.
	gate := func(made int) bool {
		if rz.ds.edges > o.limit {
			o.truncated = true
			return true
		}
		if made%pollEvery == 0 && rz.sc.stop != nil && rz.sc.stop() {
			rz.sc.stopped = true
			return true
		}
		return false
	}
	defer rz.ds.release(o.limit)
	lines, _ := rz.ds.strokeLines(pth, style, box, max(o.limit, minFlattenPoints), gate)
	if rz.sc.stopped {
		return o // abandoned: nothing of it is wanted
	}
	// A curve that shows was flattened coarser than asked because the flatten
	// budget ran out or the depth cap stopped it short of flat, or a dash phase
	// was measured short because the counting allowance ran out, whether or not
	// any edge was built for it (one inside a dash gap builds none): that is a
	// truncation, and is reported as one.
	if rz.ds.cull.starved {
		o.truncated = true
	}
	for _, line := range lines {
		pts := line.pts
		for i := 0; i+1 < len(pts); i++ {
			if stopped() {
				return o
			}
			o.segment(pts[i], pts[i+1], hw)
		}
		for i := 1; i+1 < len(pts); i++ {
			if stopped() {
				return o
			}
			o.join(pts[i-1], pts[i], pts[i+1], style, hw)
		}
		if stopped() {
			return o
		}
		if line.closed && len(pts) > 2 {
			// The point where the run meets itself is a corner like any other.
			o.join(pts[len(pts)-2], pts[0], pts[1], style, hw)
			continue
		}
		o.cap(pts[1], pts[0], style, hw)
		o.cap(pts[len(pts)-2], pts[len(pts)-1], style, hw)
	}
	return o
}

// signedArea is twice the area a polygon encloses, negative when it is wound
// the other way round.
func signedArea(pts []point) float64 {
	sum := 0.0
	for i := range pts {
		j := (i + 1) % len(pts)
		sum += pts[i].x*pts[j].y - pts[j].x*pts[i].y
	}
	return sum
}

// wedge adds the pie slice at c between the rim points p1 and p2, going the
// way round that sweeps less than a full turn past them. Its rim is stepped as
// finely as a whole disc of the same size would be.
func (o *strokeOut) wedge(c, p1, p2 point, r float64) {
	a1 := math.Atan2(p1.y-c.y, p1.x-c.x)
	a2 := math.Atan2(p2.y-c.y, p2.x-c.x)
	sweep := math.Mod(a2-a1, 2*math.Pi)
	if sweep < 0 {
		sweep += 2 * math.Pi
	}
	if sweep > math.Pi {
		sweep -= 2 * math.Pi
	}
	// At least one flat, however slight the turn: a wedge of no width still
	// has to be a polygon rather than a division by nothing.
	step := 2 * math.Pi / float64(discSteps(r))
	n := 1 + int(math.Abs(sweep)/step) // a sweep is at most half a turn, step at least 2pi/512
	pts := make([]point, 0, n+2)
	pts = append(pts, c)
	for i := 0; i <= n; i++ {
		a := a1 + sweep*float64(i)/float64(n)
		pts = append(pts, point{c.x + r*math.Cos(a), c.y + r*math.Sin(a)})
	}
	o.poly(pts)
}

// disc adds a disc as a polygon fine enough that its rim cannot be told from a
// circle. The corners sit on the circle and the flats fall just inside it,
// never outside — so the pieces never spill past where the geometry says the
// stroke reaches, and the box is widened to the circle rather than to the
// polygon.
func (o *strokeOut) disc(cx, cy, r float64) {
	n := discSteps(r)
	pts := make([]point, n)
	for i := range pts {
		a := 2 * math.Pi * float64(i) / float64(n)
		pts[i] = point{cx + r*math.Cos(a), cy + r*math.Sin(a)}
	}
	o.poly(pts)
	o.cover(cx-r, cy-r)
	o.cover(cx+r, cy+r)
}

// discTolerance is how far inside the true rim a disc's outline may fall — a
// hundredth of a pixel, which is well under what a coverage value can show.
const discTolerance = 0.01

// discSteps is how many flats a disc of the given radius needs to stay within
// that. A large disc needs more of them; past a point more would say nothing a
// pixel could show, so there is a ceiling.
func discSteps(r float64) int {
	n := 8.0
	if c := 1 - discTolerance/r; c > -1 {
		n = math.Ceil(math.Pi / math.Acos(c)) // +Inf when c rounds to 1
	}
	switch {
	case !(n >= 8): // also NaN
		return 8
	case n > 512:
		return 512
	}
	return int(n)
}

// A dashScratch holds the runs one stroke is cut into, and is used again for the
// next: a page of finely dashed lines would otherwise leave a megabyte of
// garbage behind each. The points of every dash lie end to end in pts and each
// run is a window on them. When pts grows, the runs already cut keep the array
// they were cut in, which still holds what was written there.
//
// The gate a stroke is cut under ends the cutting at as many dashes and gaps as
// the stroke may build edges, but a path of many points or sub-paths fills the
// scratch without cutting any: release is what bounds the room kept.
type dashScratch struct {
	runs    []polyline
	pts     []point
	from    int // where in pts the run in progress begins; -1 when there is none
	pattern []float64
	flat    int // points the last stroke's flattening made: its work, for the tests
	edges   int // edges the runs cut so far will build at the least (see flush)
	cull    flatCull
}

// reset forgets the last stroke's runs, keeping the room they took. The runs are
// cleared, since one cut before pts grew would keep the old array alive.
func (ds *dashScratch) reset() {
	clear(ds.runs)
	ds.runs, ds.pts, ds.from, ds.edges = ds.runs[:0], ds.pts[:0], -1, 0
}

// release is reset at the end of a stroke that could build limit edges. It also
// lets go of an array larger than those edges: a run is the size of an edge and
// a point half of one.
func (ds *dashScratch) release(limit int) {
	ds.reset()
	if cap(ds.runs) > limit {
		ds.runs = nil
	}
	if cap(ds.pts)/2 > limit {
		ds.pts = nil
	}
}

// add puts a point at the end of the run in progress, beginning one if there is
// none.
func (ds *dashScratch) add(p point) {
	if ds.from < 0 {
		ds.from = len(ds.pts)
	}
	ds.pts = append(room(ds.pts), p)
}

// flush ends the run in progress. One of a single point draws nothing.
func (ds *dashScratch) flush() {
	if ds.from >= 0 && len(ds.pts)-ds.from > 1 {
		run := ds.pts[ds.from:len(ds.pts):len(ds.pts)]
		ds.runs = append(room(ds.runs), polyline{pts: run})
		// The four edges of each segment that has a length: what drawing the run
		// builds at the least, joins and caps aside.
		for i := 0; i+1 < len(run); i++ {
			if run[i] != run[i+1] {
				ds.edges += 4
			}
		}
	}
	ds.from = -1
}

// strokeLines flattens a path and applies the dash pattern, giving the runs
// that actually get drawn. A sub-path with no segment in it is not strokeable
// and contributes nothing. The runs are ds's, and good until it is reset.
//
// gate is called with the count of pieces cut so far, each time one more is, and
// ends the cutting when it says so: strokeLines then returns what it has and
// aborted. A nil gate never ends it.
//
// maxPts is how many vertices the path's curves may be flattened into, which
// bounds the memory of the flattening: 16 bytes each, so a stroke on a small
// surface cannot ask for the megabytes a large one is allowed.
func (ds *dashScratch) strokeLines(pth *Path, style StrokeStyle, box dashBox, maxPts int, gate func(made int) bool) (out []polyline, aborted bool) {
	ds.reset()
	budget := maxDashPieces
	made := 0
	// A piece of a curve outside the box is one chord. For a dashed path the
	// chord's arc is still measured (see flatCull), so every dash after it falls
	// where a full flattening puts it.
	ds.cull = flatCull{box: box, exact: dashed(style), over: ds.cull.over[:0], lenLeft: lenAllowance}
	subs := pth.flattenIn(flattenTol, &ds.cull, maxPts)
	ds.flat = 0
	for _, s := range subs {
		ds.flat += len(s.pts)
	}
	for _, s := range subs {
		if len(s.pts) < 2 {
			continue
		}
		pts := s.pts
		if s.closed && pts[len(pts)-1] != pts[0] {
			pts = append(append([]point{}, pts...), pts[0])
		}
		line := polyline{pts: pts, closed: s.closed, over: s.over}
		if !dashed(style) {
			ds.runs = append(ds.runs, line)
			continue
		}
		if ds.cut(line, style.Dash, style.DashPhase, box, &budget, &made, gate) {
			return ds.runs, true
		}
	}
	return ds.runs, false
}

// dashed reports whether a style asks for a broken line at all.
func dashed(style StrokeStyle) bool {
	if len(style.Dash) > maxDashPattern || math.IsNaN(style.DashPhase) || math.IsInf(style.DashPhase, 0) {
		return false
	}
	total := 0.0
	for _, d := range style.Dash {
		if d < 0 || math.IsNaN(d) || math.IsInf(d, 0) {
			return false // not a length, so not a pattern
		}
		total += d
	}
	return len(style.Dash) > 0 && total > 0 && !math.IsInf(total, 0)
}

// The ceilings a dash pattern is held to. A pattern is read from a file, and
// so is the line it is cut into: without them one stroke can ask for as many
// pieces as the line is long over the shortest dash.
const (
	// maxDashPieces is how many dashes and gaps one stroke may cut. Past it
	// the rest of the visible line is drawn solid, which is what a pattern too
	// fine to tell apart looks like anyway.
	maxDashPieces = 1 << 18
	// maxDashPattern is the longest dash array honoured; a longer one draws
	// solid. Real patterns are a handful of numbers.
	maxDashPattern = 64
)

// A dashBox is the part of the plane a stroke can show in. Dashing is done
// only inside it: the pattern is carried across the rest without cutting it.
type dashBox struct{ x0, y0, x1, y1 float64 }

// clip returns the parameters [t0, t1] of the part of the segment a-b inside
// the box (Liang-Barsky), or ok=false when none of it is.
func (bx dashBox) clip(a, b point) (t0, t1 float64, ok bool) {
	t0, t1 = 0, 1
	dx, dy := b.x-a.x, b.y-a.y
	for _, e := range [4][2]float64{{-dx, a.x - bx.x0}, {dx, bx.x1 - a.x}, {-dy, a.y - bx.y0}, {dy, bx.y1 - a.y}} {
		p, q := e[0], e[1]
		if p == 0 {
			if !(q >= 0) {
				return 0, 0, false
			}
			continue
		}
		r := q / p
		// An entry past an exit, or an exit before an entry, leaves t0 > t1,
		// which the last line refuses.
		if p < 0 {
			if r > t0 {
				t0 = r
			}
		} else if r < t1 {
			t1 = r
		}
	}
	return t0, t1, t0 <= t1
}

// cut adds to ds the pieces a dash pattern leaves of a run, inside box only.
// budget is how many more pieces the stroke may cut, shared by all its runs;
// once it is spent the visible rest of each run is drawn solid. The pieces cut
// are counted in *made and gate, unless it is nil, is asked after each; when it
// says stop, cut returns at once with aborted.
func (ds *dashScratch) cut(line polyline, dash []float64, phase float64, box dashBox, budget, made *int, gate func(int) bool) (aborted bool) {
	pattern := dash
	if len(pattern)%2 == 1 {
		// An odd pattern repeats to become even, so a single length means
		// equal dashes and gaps, which is what every drawing model does.
		ds.pattern = append(append(ds.pattern[:0], dash...), dash...)
		pattern = ds.pattern
	}
	index, on, left := dashStart(pattern, phase)

	ds.from = -1
	solid := false
	if on {
		ds.add(line.pts[0])
	}
	// toggle ends the run in progress or begins one, at a point the
	// pattern has just reached. A length of zero simply toggles twice in
	// the same place, which leaves nothing behind — as it should.
	toggle := func(p point) {
		ds.add(p)
		if on {
			ds.flush()
		}
		on = !on
		*budget--
		*made++
		if gate != nil && gate(*made) {
			aborted = true
		}
	}
	// skip carries the pattern over a stretch of d that is not cut, which the
	// pattern being cyclic (ISO 32000-1 8.4.3.6) makes a modulo.
	skip := func(d float64) {
		if d <= 0 {
			return // nothing crossed: the run in progress goes on
		}
		ds.flush()
		// (once solid the pattern state is no longer read, so moving it is harmless)
		pos := pattern[index] - left
		for i := 0; i < index; i++ {
			pos += pattern[i]
		}
		index, on, left = dashStart(pattern, pos+d)
	}
	k := 0 // the next of line.over, which is in segment order
	for i := 0; i+1 < len(line.pts); i++ {
		a, b := line.pts[i], line.pts[i+1]
		segLen := math.Hypot(b.x-a.x, b.y-a.y)
		stands := false // the segment is a chord left for an arc outside the box
		if k < len(line.over) && line.over[k].i == i {
			segLen, stands = line.over[k].l, true
			k++
		}
		if math.IsNaN(segLen) || math.IsInf(segLen, 0) {
			ds.flush()
			continue
		}
		t0, t1, vis := box.clip(a, b)
		if !vis || stands {
			skip(segLen)
			continue
		}
		at, end := t0*segLen, t1*segLen
		skip(at)
		pointAt := func(at float64) point {
			// (a zero-length segment has at == 0, so t is 0 and the point is a)
			t := at / math.Max(segLen, math.SmallestNonzeroFloat64)
			return point{a.x + (b.x-a.x)*t, a.y + (b.y-a.y)*t}
		}
		if (on || solid) && ds.from < 0 {
			ds.add(pointAt(at))
		}
		for !solid && !aborted && end-at > left {
			if *budget <= 0 {
				solid = true
				if ds.from < 0 {
					ds.add(pointAt(at))
				}
				break
			}
			at += left
			toggle(pointAt(at))
			index, left = nextDash(pattern, index)
		}
		if aborted {
			return true
		}
		if !solid {
			left -= end - at
		}
		if on || solid {
			if t1 < 1 {
				ds.add(pointAt(end))
			} else {
				ds.add(b)
			}
		}
		if t1 < 1 {
			skip(segLen - end)
		}
	}
	ds.flush()
	return false
}

// nextDash steps to the following length in the pattern.
func nextDash(pattern []float64, index int) (int, float64) {
	index = (index + 1) % len(pattern)
	return index, pattern[index]
}

// dashStart works out where in the pattern a stroke begins, given its phase.
func dashStart(pattern []float64, phase float64) (index int, on bool, left float64) {
	total := 0.0
	for _, d := range pattern {
		total += d
	}
	if phase < 0 {
		phase = 0
	}
	phase = math.Mod(phase, total)
	on = true
	for index = 0; index+1 < len(pattern); index++ {
		if phase < pattern[index] {
			return index, on, pattern[index] - phase
		}
		phase -= pattern[index]
		on = !on
	}
	// Whatever is left belongs to the last length: the phase was reduced
	// modulo the whole pattern, so it cannot run past the end.
	return index, on, pattern[index] - phase
}

// join fills the corner at b, where the run turns from a towards c. Only the
// outside of the turn is left open by the two segments meeting there — the
// inside of it they cover between them — so that wedge is all any join draws,
// whatever shape it is. On a curve cut into thousands of segments, where each
// turn is a fraction of a degree, that is a sliver rather than a disc, which is
// most of what makes such a curve quick to draw.
func (o *strokeOut) join(a, b, c point, style StrokeStyle, hw float64) {
	inx, iny, ok1 := unit(b.x-a.x, b.y-a.y)
	outx, outy, ok2 := unit(c.x-b.x, c.y-b.y)
	if !ok1 || !ok2 {
		return
	}
	// Which side the corner opens on decides which pair of offsets to join.
	cross := inx*outy - iny*outx
	if cross == 0 {
		// Straight on leaves no corner to fill. Doubling back leaves the whole
		// of the far side of the corner open, and only a round join has
		// anything to put there: a miter would run away and a bevel would join
		// a point to itself.
		if style.Join == RoundJoin && inx*outx+iny*outy < 0 {
			o.disc(b.x, b.y, hw)
		}
		return
	}
	sign := 1.0
	if cross > 0 {
		sign = -1
	}
	p1 := point{b.x + sign*-iny*hw, b.y + sign*inx*hw}
	p2 := point{b.x + sign*-outy*hw, b.y + sign*outx*hw}
	if style.Join == RoundJoin {
		o.wedge(b, p1, p2, hw)
		return
	}
	if style.Join == MiterJoin {
		if m, ok := miterPoint(b, p1, p2, inx, iny, outx, outy, hw, style.MiterLimit); ok {
			o.poly([]point{b, p1, m, p2})
			return
		}
	}
	o.poly([]point{b, p1, p2})
}

// miterPoint is where the two outer edges cross, when the corner is not so
// sharp that the spike would run away.
func miterPoint(b, p1, p2 point, inx, iny, outx, outy, hw, limit float64) (point, bool) {
	if limit <= 0 {
		limit = defaultMiterLimit
	}
	// The miter reaches 1/sin(theta/2) half-widths, where theta is the angle
	// between the two segments. Straight on, that is one; a hairpin sends it
	// to infinity, which is what the limit is for.
	cosTurn := inx*outx + iny*outy
	halfCos := math.Sqrt(math.Max(0, (1+cosTurn)/2))
	if halfCos <= 0 || 1/halfCos > limit {
		return point{}, false
	}
	// The crossing lies along the bisector of the two offset points.
	// halfCos above is greater than zero, so the two offsets are not
	// opposite and their sum has a direction.
	bx, by, _ := unit((p1.x-b.x)+(p2.x-b.x), (p1.y-b.y)+(p2.y-b.y))
	return point{b.x + bx*hw/halfCos, b.y + by*hw/halfCos}, true
}

// cap finishes the run at end, which the run reached from prev.
func (o *strokeOut) cap(prev, end point, style StrokeStyle, hw float64) {
	switch style.Cap {
	case RoundCap:
		dx, dy, ok := unit(end.x-prev.x, end.y-prev.y)
		if !ok {
			// A run that goes nowhere is a dot: the whole disc shows.
			o.disc(end.x, end.y, hw)
			return
		}
		// The half of the disc that lies past the end; the run itself covers
		// the other half. It is drawn as two quarters, because which way round
		// a half turn goes is not decided by its ends alone.
		far := point{end.x + dx*hw, end.y + dy*hw}
		o.wedge(end, point{end.x - dy*hw, end.y + dx*hw}, far, hw)
		o.wedge(end, far, point{end.x + dy*hw, end.y - dx*hw}, hw)
	case SquareCap:
		dx, dy, ok := unit(end.x-prev.x, end.y-prev.y)
		if !ok {
			// A run that goes nowhere still gets its square.
			dx, dy = 1, 0
		}
		o.segment(end, point{end.x + dx*hw, end.y + dy*hw}, hw)
	}
}

// unit is the direction of a vector, or false when it has none.
func unit(dx, dy float64) (x, y float64, ok bool) {
	l := math.Hypot(dx, dy)
	if l == 0 {
		return 0, 0, false
	}
	return dx / l, dy / l, true
}
