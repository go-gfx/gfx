// Copyright (c) 2026, the go-gfx/gfx authors
// All rights reserved.
//
// Use of this source code is governed by a BSD-3-Clause license that can be
// found in the LICENSE file at the root of this repository.

package vector

import (
	"math"
	"slices"
)

// pathSS is the number of vertical sub-scanlines sampled per pixel row. The
// horizontal coverage within a row is computed analytically (exact span overlap),
// so this only sets the vertical anti-aliasing resolution. 4 gives 4 alpha
// levels vertically — enough for crisp icon edges without a heavy inner loop.
const pathSS = 4

// edge is one flattened line segment of a contour, in pixel units.
type edge struct{ x0, y0, x1, y1 float64 }

// crossing is where an edge cuts a scanline: the x coordinate and the winding
// direction (+1 for a downward edge, -1 for an upward one).
type crossing struct {
	x   float64
	dir int32
	id  int32 // the edge that made it: what a sweep reorders its active list by
}

// satInt converts a float to an int, saturating at +-2^30 and mapping NaN to 0.
// A float outside the int range converts to an unspecified value in Go, and the
// surfaces are far smaller than the limit (and fit a 32-bit int), so clamping
// first changes no answer that matters.
func satInt(f float64) int {
	const lim = 1 << 30
	switch {
	case f != f:
		return 0
	case f > lim:
		return lim
	case f < -lim:
		return -lim
	}
	return int(f)
}

// clampBox turns a float bounding box into an integer sub-box clamped to the
// [0,clampW) x [0,clampH) surface, returning ok=false when nothing of it is
// on-screen.
func clampBox(minX, minY, maxX, maxY float64, clampW, clampH int) (ox, oy, w, h int, ok bool) {
	if math.IsNaN(minX) || math.IsNaN(minY) || math.IsNaN(maxX) || math.IsNaN(maxY) {
		return 0, 0, 0, 0, false
	}
	ox = satInt(math.Floor(minX))
	oy = satInt(math.Floor(minY))
	x1 := satInt(math.Ceil(maxX))
	y1 := satInt(math.Ceil(maxY))
	if ox < 0 {
		ox = 0
	}
	if oy < 0 {
		oy = 0
	}
	if x1 > clampW {
		x1 = clampW
	}
	if y1 > clampH {
		y1 = clampH
	}
	w, h = x1-ox, y1-oy
	if w <= 0 || h <= 0 {
		return 0, 0, 0, 0, false
	}
	return ox, oy, w, h, true
}

// fillEdges builds the fill edge list from flattened contours: consecutive
// vertices plus an implicit closing edge per sub-path. Sub-paths with fewer than
// two points enclose no area and are dropped.
func fillEdges(subs []subpath) []edge {
	var e []edge
	for _, s := range subs {
		n := len(s.pts)
		if n < 2 {
			continue
		}
		for i := 0; i+1 < n; i++ {
			e = append(e, edge{s.pts[i].x, s.pts[i].y, s.pts[i+1].x, s.pts[i+1].y})
		}
		if last, first := s.pts[n-1], s.pts[0]; last != first {
			e = append(e, edge{last.x, last.y, first.x, first.y})
		}
	}
	return e
}

// coverGrid returns per-pixel coverage (0..1) of the region enclosed by edges
// under rule, over the integer box [ox,oy,w,h], sampling ss vertical
// sub-scanlines per row with analytic horizontal coverage. It allocates the
// grid; the hot render paths call coverInto with a reusable scratch instead.
func coverGrid(edges []edge, rule FillRule, ox, oy, w, h, ss int) []float64 {
	cov := make([]float64, w*h)
	coverInto(cov, edges, rule, ox, oy, w, h, ss, nil)
	return cov
}

// A sweep is the working set of one coverage scan: the crossings of the
// sub-scanline being looked at, and the index that says which edges can cross
// it at all. A path of any size is walked once rather than once per scanline,
// which is what keeps a finely cut curve — tens of thousands of edges over a
// tall box — from taking the product of the two. It is kept on the
// [Rasterizer] so a stream of draws allocates nothing.
type sweep struct {
	xs     []crossing
	ymin   []float64 // per edge, the scanline it starts to matter on
	ymax   []float64 // per edge, the one it stops mattering on
	order  []int32   // edges by ascending ymin
	active []int32   // the ones the scan is inside, in no particular order
	next   int       // how far into order the scan has reached

	lo, hi   float64  // the box, in x, that parkable edges are judged against
	parked   []parked // edges wholly outside the box, a min-heap on ymax
	leftWind int      // winding of the parked edges left of the box
	rightN   int      // how many parked edges lie right of it

	stop    func() bool // polled before each pixel row; true abandons the scan
	stopped bool        // the last scan was abandoned
}

// start indexes the edges for a scan that will ask for ascending scanlines.
// Horizontal edges cross no scanline at all and are left out entirely.
func (sc *sweep) start(edges []edge) {
	sc.ymin = grow(sc.ymin, len(edges))
	sc.ymax = grow(sc.ymax, len(edges))
	sc.order = sc.order[:0]
	sc.active = sc.active[:0]
	sc.next = 0
	sc.parked = sc.parked[:0]
	sc.leftWind, sc.rightN = 0, 0
	for i, e := range edges {
		if e.y0 == e.y1 {
			continue
		}
		lo, hi := e.y0, e.y1
		if lo > hi {
			lo, hi = hi, lo
		}
		sc.ymin[i], sc.ymax[i] = lo, hi
		sc.order = append(sc.order, int32(i))
	}
	slices.SortFunc(sc.order, func(a, b int32) int {
		switch {
		case sc.ymin[a] < sc.ymin[b]:
			return -1
		case sc.ymin[a] > sc.ymin[b]:
			return 1
		}
		return 0
	})
}

// grow returns s resized to n, reusing its backing array when it is big enough.
func grow(s []float64, n int) []float64 {
	if cap(s) < n {
		return make([]float64, n)
	}
	return s[:n]
}

// crossings is where the edges cut the line y=sy. Successive calls must ask
// for ascending sy: the scan takes up each edge as it reaches it and drops it
// once past, so no edge is looked at on a scanline it cannot reach.
//
// An edge that lies wholly outside the box (parkable) and still has a long way
// to go (more than parkLife) is not kept in the active list: it cannot put ink
// on any pixel, and only its winding and its existence matter, to the spans
// that run out to it. Those are folded into leftWind and rightN, and the edge
// is retired from a heap on ymax. The crossings returned are those of the
// active list alone.
func (sc *sweep) crossings(edges []edge, sy float64) []crossing {
	for len(sc.parked) > 0 && sc.parked[0].ymax <= sy {
		sc.unpark()
	}
	// Admission stays in this loop: as a function of its own, the call cost a
	// fifth more on a path whose edges each live about one sub-scanline.
	for sc.next < len(sc.order) && sc.ymin[sc.order[sc.next]] <= sy {
		i := sc.order[sc.next]
		sc.next++
		// Only an edge that starts beyond the box can be parkable, which
		// [sweep.parkable] then decides: an edge inside costs two comparisons.
		if x := edges[i].x0; (x < sc.lo || x > sc.hi) && sc.ymax[i]-sy > parkLife {
			if left, ok := sc.parkable(edges[i]); ok {
				sc.park(edges[i], sc.ymax[i], left)
				continue
			}
		}
		sc.active = append(sc.active, i)
	}
	keep := sc.active[:0]
	for _, i := range sc.active {
		if sc.ymax[i] > sy {
			keep = append(keep, i)
		}
	}
	sc.active = keep
	sc.xs = sc.xs[:0]
	for _, i := range sc.active {
		// Every active edge has been reached and not yet passed, under the
		// half-open [ymin, ymax) convention that counts a vertex shared by two
		// edges exactly once.
		e := edges[i]
		dir := int32(1)
		if e.y0 > e.y1 {
			dir = -1
		}
		t := (sy - e.y0) / (e.y1 - e.y0)
		sc.xs = append(sc.xs, crossing{x: e.x0 + t*(e.x1-e.x0), dir: dir, id: i})
	}
	return sc.xs
}

// A parked is an edge kept out of the active list because it is wholly left or
// right of the box, until the scan passes ymax.
type parked struct {
	ymax float64
	dir  int32
	left bool
}

// parkMargin is how far outside the box an edge must lie, in pixels, to be
// parked: a crossing computed by interpolation may stray a rounding error past
// the edge's own x range, and the margin keeps that from reaching the box.
const parkMargin = 1

// parkLife is how much further down, in pixels, an edge must reach to be worth
// parking. Parking costs a heap push and a pop, whatever the edge's length, and
// pays back only the crossings it saves: an edge that ends within a few
// sub-scanlines is cheaper left in the active list.
const parkLife = 2

// parkLimit bounds the coordinates of a parkable edge, so the interpolation of
// a crossing cannot overflow; NaN and infinite edges are never parked.
const parkLimit = 1e15

// parkable reports whether e lies wholly left (left) or right of the box
// [sc.lo, sc.hi], by more than parkMargin, with coordinates that are finite
// and not extreme.
func (sc *sweep) parkable(e edge) (left, ok bool) {
	switch {
	case e.x0 < sc.lo-parkMargin && e.x1 < sc.lo-parkMargin:
		left = true
	case e.x0 > sc.hi+parkMargin && e.x1 > sc.hi+parkMargin:
	default:
		return false, false
	}
	// The comparisons above are false for NaN; the bound below keeps out the
	// infinite and the extreme.
	in := func(v float64) bool { return v > -parkLimit && v < parkLimit }
	if !in(e.x0) || !in(e.x1) || !in(e.y0) || !in(e.y1) {
		return false, false
	}
	return left, true
}

// park takes e out of the scan until ymax.
func (sc *sweep) park(e edge, ymax float64, left bool) {
	dir := int32(1)
	if e.y0 > e.y1 {
		dir = -1
	}
	if left {
		sc.leftWind += int(dir)
	} else {
		sc.rightN++
	}
	sc.parked = append(sc.parked, parked{ymax, dir, left})
	for k := len(sc.parked) - 1; k > 0; {
		p := (k - 1) / 2
		if sc.parked[p].ymax <= sc.parked[k].ymax {
			break
		}
		sc.parked[p], sc.parked[k] = sc.parked[k], sc.parked[p]
		k = p
	}
}

// unpark retires the parked edge that ends first.
func (sc *sweep) unpark() {
	top := sc.parked[0]
	if top.left {
		sc.leftWind -= int(top.dir)
	} else {
		sc.rightN--
	}
	n := len(sc.parked) - 1
	sc.parked[0] = sc.parked[n]
	sc.parked = sc.parked[:n]
	for k := 0; 2*k+1 < n; {
		c := 2*k + 1 // the earlier-ending child; k grows every pass, so this ends
		if c+1 < n && sc.parked[c+1].ymax < sc.parked[c].ymax {
			c++
		}
		if sc.parked[k].ymax <= sc.parked[c].ymax {
			return
		}
		sc.parked[k], sc.parked[c] = sc.parked[c], sc.parked[k]
		k = c
	}
}

// sortScan orders the crossings [sweep.crossings] returned, by ascending x. A
// short list goes to [sortCrossings]. A long one is the same edges as the
// sub-scanline before, a quarter of a pixel higher, so its order has hardly
// changed: the active list is kept in the order the last sort left, the
// crossings are built in it, and an insertion sort, which costs the list plus
// its inversions, finishes the job. That the active edges stay nearly x-sorted
// from one scanline to the next is what Skia's SkScan_Path.cpp walk_edges relies
// on, rippling an edge back when its x passes its neighbour's. Past
// scanSortSlack places a crossing, on average, the list is not near sorted (the
// first scanline, or an edge set that swaps wholesale), and the long sort takes
// over. The order of ties differs from sortCrossings's, which bounds only a
// zero-width span, so the coverage is the same for finite crossings. A NaN
// crossing would not be: the comparison is false for it, so its place would
// depend on the sub-scanline before. None reaches here: the paths the Rasterizer
// builds are refused past maxCoord, NaN included (path.go), so every edge is
// finite. The active list is rewritten in the sorted order; it must hold at
// least len(xs) edges, which only a direct caller can get wrong.
func (sc *sweep) sortScan(xs []crossing) {
	if insertionFits(len(xs)) {
		sortCrossings(xs)
		return
	}
	limit := scanSortSlack * len(xs)
	moves := 0
	for i := 1; i < len(xs); i++ {
		c := xs[i]
		j := i - 1
		for j >= 0 && xs[j].x > c.x {
			xs[j+1] = xs[j]
			j--
		}
		moves += i - 1 - j
		xs[j+1] = c
		if moves > limit {
			sortLongFn(xs, cmpCrossing)
			break
		}
	}
	for k := range xs {
		sc.active[k] = xs[k].id
	}
}

// scanSortSlack is how many places, on average, a crossing may move in the
// insertion sort of [sweep.sortScan] before the long sort is used instead.
const scanSortSlack = 4

// spansBesideParked is the sub-scanline of [coverInto] when parked edges bear on
// it. They stand beyond the two ends of the box: the left ones' winding is
// already in force where the box begins, and any right one closes the last span
// at the box's far side.
func (sc *sweep) spansBesideParked(row []float64, xs []crossing, rule FillRule, ox float64, w int, weight float64) {
	sc.sortScan(xs)
	wind := sc.leftWind
	if len(xs) > 0 && insideRule(wind, rule) {
		addSpan(row, ox, xs[0].x, ox, w, weight)
	}
	for i := 0; i < len(xs)-1; i++ {
		wind += int(xs[i].dir)
		if insideRule(wind, rule) {
			addSpan(row, xs[i].x, xs[i+1].x, ox, w, weight)
		}
	}
	if sc.rightN > 0 {
		from := ox
		if n := len(xs); n > 0 {
			wind += int(xs[n-1].dir)
			from = xs[n-1].x
		}
		if insideRule(wind, rule) {
			addSpan(row, from, ox+float64(w), ox, w, weight)
		}
	}
}

// coverInto accumulates per-pixel coverage (0..1) of the region enclosed by
// edges under rule INTO cov (row-major w*h, caller-zeroed) over the integer box
// [ox,oy,w,h], sampling ss vertical sub-scanlines per row with analytic
// horizontal coverage. sc is a scratch working set a caller reuses across many
// calls so nothing is allocated per call; nil asks for a throwaway one.
func coverInto(cov []float64, edges []edge, rule FillRule, ox, oy, w, h, ss int, sc *sweep) {
	if sc == nil {
		sc = &sweep{}
	}
	sc.lo, sc.hi = float64(ox), float64(ox+w)
	sc.start(edges)
	sc.stopped = false
	inv := 1.0 / float64(ss)
	oxf := float64(ox)
	for py := 0; py < h; py++ {
		if sc.stop != nil && sc.stop() {
			sc.stopped = true
			return
		}
		row := cov[py*w : py*w+w]
		for s := 0; s < ss; s++ {
			sy := float64(oy+py) + (float64(s)+0.5)*inv
			xs := sc.crossings(edges, sy)
			if sc.leftWind != 0 || sc.rightN != 0 {
				sc.spansBesideParked(row, xs, rule, oxf, w, inv)
				continue
			}
			if len(xs) < 2 {
				continue // one crossing or none bounds no span
			}
			if insertionFits(len(xs)) {
				sortCrossings(xs)
			} else {
				sc.sortScan(xs)
			}
			wind := 0
			for i := 0; i < len(xs)-1; i++ {
				wind += int(xs[i].dir)
				if insideRule(wind, rule) {
					addSpan(row, xs[i].x, xs[i+1].x, oxf, w, inv)
				}
			}
		}
	}
}

// insertionSortMax is the longest list sorted by insertion. The list is
// usually short (a handful of edges cross any one scanline), and there
// insertion sort beats everything else; past this a file can make it long, and
// the quadratic cost is the file's to choose.
const insertionSortMax = 24

// insertionFits reports whether a list of n crossings is short enough to sort
// by insertion.
func insertionFits(n int) bool { return n <= insertionSortMax }

// cmpCrossing orders crossings by ascending x.
func cmpCrossing(a, b crossing) int {
	switch {
	case a.x < b.x:
		return -1
	case a.x > b.x:
		return 1
	}
	return 0
}

// sortLong sorts a long crossing list in O(n log n), in place and without
// allocating (slices.SortFunc is a generic pattern-defeating quicksort: no
// reflection, no escaping closure).
func sortLong(xs []crossing, cmp func(a, b crossing) int) {
	slices.SortFunc(xs, cmp)
}

// sortLongFn is sortLong behind a name a test can wrap, to see that a fill
// reaches it: the two sorts give the same answer, so only a count of calls can
// tell that a long list took the fast one.
var sortLongFn = sortLong

// sortCrossings orders a scanline's crossings by ascending x, in place and
// without allocating. Ties in x bound only a zero-width span, so the sort need
// not be stable for the coverage to stay byte-identical.
func sortCrossings(xs []crossing) {
	if !insertionFits(len(xs)) {
		sortLongFn(xs, cmpCrossing)
		return
	}
	for i := 1; i < len(xs); i++ {
		c := xs[i]
		j := i - 1
		for j >= 0 && xs[j].x > c.x {
			xs[j+1] = xs[j]
			j--
		}
		xs[j+1] = c
	}
}

// insideRule reports whether a winding count means "inside" under rule.
func insideRule(wind int, rule FillRule) bool {
	if rule == EvenOdd {
		return wind&1 != 0
	}
	return wind != 0
}

// addSpan adds the horizontal coverage of the inside interval [xa, xb] to row,
// scaled by weight. row[i] maps to pixel column ox+i; a pixel gets the length of
// its overlap with [xa, xb] (0..1), giving analytic horizontal anti-aliasing.
func addSpan(row []float64, xa, xb, ox float64, w int, weight float64) {
	if xa < ox {
		xa = ox
	}
	if hi := ox + float64(w); xb > hi {
		xb = hi
	}
	if !(xb > xa) { // also false for NaN, which would index with garbage
		return
	}
	first := int(math.Floor(xa - ox))
	last := int(math.Ceil(xb-ox)) - 1
	if first == last {
		// The span begins and ends inside one pixel, so that pixel's overlap
		// with it is the span itself.
		row[first] += (xb - xa) * weight
		return
	}
	// Only the two end pixels are partly covered. Every pixel between them is
	// covered from edge to edge, and its overlap is exactly one — the pixel
	// boundaries either side of it are whole numbers, which add to a
	// coordinate exactly, so their difference is exactly 1.0 and not merely
	// close to it. Working that out per pixel, through two comparisons and a
	// subtraction whose answer is always the same, was 42% of the time spent
	// drawing a page: a clip path covers a large area, and a large area is
	// almost entirely middle.
	//
	// The arithmetic at the ends is written the way the general form
	// evaluated it, right-to-left, so that the rounding is the same one and
	// the coverage comes out bit for bit as it did.
	row[first] += ((ox + float64(first+1)) - xa) * weight
	addConst(row[first+1:last], weight)
	row[last] += (xb - (ox + float64(last))) * weight
}

// edgeBounds returns the bounding box of an edge list (len >= 1 assumed).
func edgeBounds(edges []edge) (minX, minY, maxX, maxY float64) {
	minX, minY = math.Inf(1), math.Inf(1)
	maxX, maxY = math.Inf(-1), math.Inf(-1)
	for _, e := range edges {
		minX = math.Min(minX, math.Min(e.x0, e.x1))
		minY = math.Min(minY, math.Min(e.y0, e.y1))
		maxX = math.Max(maxX, math.Max(e.x0, e.x1))
		maxY = math.Max(maxY, math.Max(e.y0, e.y1))
	}
	return
}

// addConst adds w to every element of row.
//
// It is the middle of a span, and on the page this was measured against it is
// ONE LINE holding 170ms of the 440ms spent drawing -- 38.6%, more than any
// other line in the renderer. A clip path covers a large area and a large area
// is almost entirely middle.
//
// Four at a time rather than one is worth 25-30% of it at the lengths a page
// produces (a 596-wide run: 168.6ns to 118.1ns, 28GB/s to 40GB/s). Nothing
// about the arithmetic changes: each element depends on itself alone, so the
// answer is the same bit for bit whatever order or grouping the additions are
// written in. That is what makes this loop safe to unroll and would make it
// safe to vectorise -- a sum would not be.
func addConst(row []float64, w float64) {
	i := 0
	for ; i+4 <= len(row); i += 4 {
		row[i] += w
		row[i+1] += w
		row[i+2] += w
		row[i+3] += w
	}
	for ; i < len(row); i++ {
		row[i] += w
	}
}
