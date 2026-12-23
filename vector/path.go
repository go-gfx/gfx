// Copyright (c) 2026, the go-gfx/gfx authors
// All rights reserved.
//
// Use of this source code is governed by a BSD-3-Clause license that can be
// found in the LICENSE file at the root of this repository.

// Package vector is go-gfx's pure-Go 2-D vector rasterizer: it turns arbitrary
// outlines (move / line / quadratic / cubic / close) into per-pixel coverage,
// with an anti-aliased scanline accumulator and a round-join / round-cap stroker.
//
// It computes COVERAGE, not colour: a [Rasterizer] hands back a float64 grid of
// per-pixel coverage (0..1) over an integer box, which a consumer composites into
// its own pixel buffer however it likes (honouring its own clip, blend mode, and
// colour). Keeping the geometry and coverage here — decoupled from any particular
// surface — lets go-widgets/painter, go-webengine and any other renderer share
// one exact rasterizer rather than hand-rolling their own.
//
// Coordinates are float64 pixel units. Curves are flattened to line segments by
// an error tolerance at fill / stroke time, so a consumer never deals with
// beziers directly.
package vector

import "math"

// FillRule selects how a path's winding count decides which side of the outline
// is "inside" and therefore filled.
type FillRule int

const (
	// NonZero fills a point when the signed edge-crossing count around it is
	// non-zero. Overlapping sub-paths that wind the same way merge into a solid
	// region; this is the intuitive rule for most icon shapes.
	NonZero FillRule = iota

	// EvenOdd fills a point when the crossing count is odd. Overlapping regions
	// alternate filled/empty, so a shape drawn over itself punches a hole — the
	// rule that turns a self-overlapping star's centre into a cut-out.
	EvenOdd
)

// pathOp identifies one command recorded on a Path.
type pathOp uint8

const (
	opMove pathOp = iota
	opLine
	opQuad
	opCubic
	opClose
)

// pathSeg is one recorded command. Unused control fields stay zero.
type pathSeg struct {
	op       pathOp
	x, y     float64 // end / target point (move, line, quad, cubic)
	cx1, cy1 float64 // quad control, or cubic first control
	cx2, cy2 float64 // cubic second control
}

// Path is a mutable 2-D outline: a sequence of sub-paths built from move / line
// / quadratic / cubic / close commands. A Path carries no colour or width — it
// is handed to a [Rasterizer]'s Fill / Stroke together with a clamp box. The
// builder methods return the receiver so calls chain:
//
//	pth := vector.NewPath().MoveTo(0, 0).LineTo(10, 0).LineTo(5, 8).Close()
//
// Coordinates are float64 pixel units. Curves are flattened to line segments by
// an error tolerance at fill/stroke time, so a consumer never deals with beziers
// directly.
type Path struct {
	segs []pathSeg
}

// NewPath returns an empty Path ready to build.
func NewPath() *Path { return &Path{} }

// MoveTo starts a new sub-path at (x, y).
func (p *Path) MoveTo(x, y float64) *Path {
	p.segs = append(p.segs, pathSeg{op: opMove, x: x, y: y})
	return p
}

// LineTo adds a straight segment from the current point to (x, y).
func (p *Path) LineTo(x, y float64) *Path {
	p.segs = append(p.segs, pathSeg{op: opLine, x: x, y: y})
	return p
}

// QuadTo adds a quadratic bezier from the current point through control
// (cx, cy) to (x, y).
func (p *Path) QuadTo(cx, cy, x, y float64) *Path {
	p.segs = append(p.segs, pathSeg{op: opQuad, cx1: cx, cy1: cy, x: x, y: y})
	return p
}

// CubicTo adds a cubic bezier from the current point through controls
// (cx1, cy1) and (cx2, cy2) to (x, y).
func (p *Path) CubicTo(cx1, cy1, cx2, cy2, x, y float64) *Path {
	p.segs = append(p.segs, pathSeg{op: opCubic, cx1: cx1, cy1: cy1, cx2: cx2, cy2: cy2, x: x, y: y})
	return p
}

// Close marks the current sub-path closed — a straight segment joins its last
// point back to its start. A fill implicitly closes every sub-path regardless;
// Close matters to Stroke, where it turns end caps into a join.
func (p *Path) Close() *Path {
	p.segs = append(p.segs, pathSeg{op: opClose})
	return p
}

// A PathOp is one command of a [Path], as [Path.Each] reports it.
type PathOp uint8

// The commands a Path records. They are exactly the builder methods, so a
// path read back and rebuilt command by command is the path that was read.
const (
	// OpMove starts a new sub-path at the point.
	OpMove PathOp = iota
	// OpLine draws a straight segment to the point.
	OpLine
	// OpQuad draws a quadratic bezier through one control to the point.
	OpQuad
	// OpCubic draws a cubic bezier through two controls to the point.
	OpCubic
	// OpClose closes the current sub-path. It carries no points.
	OpClose
)

// Each calls fn for every command of the path, in the order they were added.
//
// The points are the command's own, in the order the matching builder method
// takes them: nothing for [OpClose], the target for [OpMove] and [OpLine],
// control-then-target for [OpQuad], and both controls then the target for
// [OpCubic].
//
// ⛔ THIS EXISTS BECAUSE A PATH THAT CANNOT BE READ BACK CANNOT BE EXPORTED.
// A Path is built to be rasterised, and for that nothing needs to read it —
// the rasteriser owns the only consumer and reaches the fields directly. But a
// consumer that writes a VECTOR format (PDF, SVG, PostScript) needs the curves
// themselves, and flattening to line segments, which is what [Path.flatten]
// does for the scan converter, throws away exactly what makes those formats
// worth writing to.
func (p *Path) Each(fn func(op PathOp, pts ...[2]float64)) {
	for _, s := range p.segs {
		switch s.op {
		case opMove:
			fn(OpMove, [2]float64{s.x, s.y})
		case opLine:
			fn(OpLine, [2]float64{s.x, s.y})
		case opQuad:
			fn(OpQuad, [2]float64{s.cx1, s.cy1}, [2]float64{s.x, s.y})
		case opCubic:
			fn(OpCubic, [2]float64{s.cx1, s.cy1}, [2]float64{s.cx2, s.cy2}, [2]float64{s.x, s.y})
		default:
			fn(OpClose)
		}
	}
}

// Len is how many commands the path records.
func (p *Path) Len() int { return len(p.segs) }

// flattenTol is the maximum distance, in pixel units, a flattened line segment
// may deviate from the true curve. Smaller = smoother + more segments.
const flattenTol = 0.2

// flattenMaxDepth caps bezier subdivision recursion so a pathological control
// polygon cannot recurse without bound.
const flattenMaxDepth = 24

// The depth cap alone still lets one curve with far-off control points become
// 2^24 vertices (a quarter of a gigabyte), and a path is made of as many
// curves as its file says. These bound the vertices a curve, and a path, may
// be flattened into. A curve that runs out of its share is finished with
// straight chords, coarse but bounded; no ordinary curve comes near either
// number (a curve a hundred thousand pixels across needs under a thousand).
const (
	flattenMaxCurvePoints = 1 << 16
	flattenMaxPathPoints  = 1 << 20
	// minFlattenPoints is the least a stroke's flattening is given, however
	// small an edge budget it was set: a path of a few curves must still show.
	minFlattenPoints = 1 << 10
)

// point is a flattened vertex in pixel units.
type point struct{ x, y float64 }

// subpath is one flattened contour: its vertices plus whether it is closed.
type subpath struct {
	pts    []point
	closed bool
	over   []segOver // culled chords' true lengths, by segment; see [flatCull]
}

// takeOver moves what the curve just flattened recorded in cull into over.
func takeOver(over []segOver, cull *flatCull) []segOver {
	if cull == nil || len(cull.over) == 0 {
		return over
	}
	over = append(over, cull.over...)
	cull.over = cull.over[:0]
	return over
}

// maxCoord is the largest coordinate magnitude a path may carry. Past it a
// float64 loses whole pixels, and sums and products of coordinates head for
// infinity, so the arithmetic downstream (edge crossings, box clamping) has no
// meaning. A path with a coordinate that is NaN, infinite or past it draws
// nothing.
const maxCoord = 1e18

// finite reports whether every coordinate of the path is usable.
func (p *Path) finite() bool {
	ok := func(v float64) bool { return v >= -maxCoord && v <= maxCoord } // false for NaN
	for _, s := range p.segs {
		if !ok(s.x) || !ok(s.y) || !ok(s.cx1) || !ok(s.cy1) || !ok(s.cx2) || !ok(s.cy2) {
			return false
		}
	}
	return true
}

// flatten converts the recorded commands into flattened contours, subdividing
// beziers until each segment is within tol of the true curve. A drawing command
// issued before any MoveTo implicitly starts a sub-path at the current point
// (initially the origin); a Close before any point is a no-op.
func (p *Path) flatten(tol float64) []subpath {
	return p.flattenIn(tol, nil, flattenMaxPathPoints)
}

// A flatCull is the cull a flattening is done under. Pieces of a curve that
// stay wholly outside box are left as one chord each instead of being
// subdivided to the tolerance, so the work follows what can touch the box and
// not how far off it the curve's control points are.
//
// A chord is shorter than the arc it stands for, which would move every dash
// after it. With exact set, the arc is therefore still walked, subdivision for
// subdivision as a full flattening would, against an allowance of its own (lenLeft), but
// only to add up its length: nothing is stored, and the chord's true length is
// recorded in over. The dash phase comes out as the full flattening's, in O(1)
// memory and in time bounded by that allowance.
type flatCull struct {
	box   dashBox
	exact bool
	over  []segOver // chords of the curve in progress whose length is not their own
	// lenLeft is how many vertices all the counting passes of one flattening may
	// still spend: a budget of their own, so measuring what is off the box never
	// takes from the budget that flattens what is on it.
	lenLeft int
	// chordCap is how many culled chords, all curves together, cost the budget
	// nothing (zero: no cap, for a caller that flattens a single curve). Past it a
	// culled chord is charged to the budget like any leaf, so the vertices stored
	// are at most the budget plus chordCap, plus one for each curve and the
	// separators the path itself holds. chords counts the free ones so far.
	chordCap, chords int
	// starved is set when what is drawn is coarser than asked, or a dash phase is
	// short: a curve that shows was cut short by the budget or the depth cap while
	// not flat, or a counting pass ran out of lenLeft on a non-flat piece. A
	// stroke says so with Truncated. It is not set for a culled chord that merely
	// costs budget past the allowance: that chord is exact for what is drawn, and
	// a visible piece the spent budget then cuts short flags itself.
	starved bool
}

// cullChordFactor is how many times a flattening's budget its free culled chords
// may number: a curve with the box near it has a few of them for every piece
// that reaches the box, and a path of curves off the surface one each.
const cullChordFactor = 4

// chargeChord accounts for one culled chord: free while the allowance lasts,
// after that a leaf of the budget. It does not flag starved itself: the chord
// is right for a piece that misses the box, and any visible piece the spent
// budget cuts short flags itself in flattenQuad and flattenCubic.
func (c *flatCull) chargeChord(budget *int) {
	if c.chordCap == 0 || c.chords < c.chordCap {
		c.chords++
		return
	}
	*budget--
}

// A segOver says that segment i of a subpath (from pts[i] to pts[i+1]) stands
// for an arc of length l.
type segOver struct {
	i int
	l float64
}

// flattenIn is flatten with a cull (see [flatCull]); a nil cull flattens every
// curve in full. maxPts is how many vertices all the curves of the path may be
// flattened into, at most [flattenMaxPathPoints]; a curve past its share is
// finished with straight chords, and a vertex is 16 bytes, so this is also the
// memory the flattening may take. A stroke passes the budget of its surface
// (at least [minFlattenPoints]), for a dashed path as for a plain one: a piece
// that misses the box costs the budget nothing (see [flatCull.keepQuad]), and a
// dashed path's pieces are measured, not stored (see [flatCull]). Culled chords
// are free only up to [cullChordFactor] times the budget; past that they are
// charged to it. The vertices stored are then at most (1+cullChordFactor) times
// the budget, plus one for each curve of the path and one curve's worth past the
// budget, 16 bytes each; edges are 32 bytes up to their budget and one piece
// past it, and a dash piece 96. The counting passes of a dashed path have their
// own allowance, [lenAllowance]; a curve past it is measured by its chord, which
// shifts the dashes after it, and is flagged (starved, so Truncated). With maxPts
// zero the chord allowance is zero too: no cap.
func (p *Path) flattenIn(tol float64, cull *flatCull, maxPts int) []subpath {
	if !p.finite() {
		return nil
	}
	var out []subpath
	var cur *subpath
	var cx, cy float64 // current point
	var sx, sy float64 // current sub-path start
	pathLeft := min(maxPts, flattenMaxPathPoints)
	if cull != nil {
		cull.chordCap = cullChordFactor * pathLeft
		cull.chords = 0
	}

	startSub := func(x, y float64) {
		out = append(out, subpath{pts: []point{{x, y}}})
		cur = &out[len(out)-1]
		cx, cy, sx, sy = x, y, x, y
	}
	ensure := func() {
		if cur == nil {
			startSub(cx, cy)
		}
	}

	for _, s := range p.segs {
		switch s.op {
		case opMove:
			startSub(s.x, s.y)
		case opLine:
			ensure()
			cur.pts = append(cur.pts, point{s.x, s.y})
			cx, cy = s.x, s.y
		case opQuad:
			ensure()
			budget := min(flattenMaxCurvePoints, pathLeft)
			was := budget
			cur.pts = flattenQuad(cur.pts, cx, cy, s.cx1, s.cy1, s.x, s.y, tol, flattenMaxDepth, &budget, cull)
			cur.over = takeOver(cur.over, cull)
			pathLeft -= was - budget
			cx, cy = s.x, s.y
		case opCubic:
			ensure()
			budget := min(flattenMaxCurvePoints, pathLeft)
			was := budget
			cur.pts = flattenCubic(cur.pts, cx, cy, s.cx1, s.cy1, s.cx2, s.cy2, s.x, s.y, tol, flattenMaxDepth, &budget, cull)
			cur.over = takeOver(cur.over, cull)
			pathLeft -= was - budget
			cx, cy = s.x, s.y
		default: // opClose
			if cur != nil {
				cur.closed = true
				cx, cy = sx, sy
				cur = nil
			}
		}
	}
	return out
}

// flattenQuad appends the flattened vertices of the quadratic bezier
// P0(x0,y0)-control(cx,cy)-P1(x1,y1) to out, EXCLUDING the start point P0 (the
// caller already holds it). It subdivides at the midpoint until the control lies
// within tol of the P0->P1 chord, or the depth budget runs out.
//
// A piece whose control hull lies wholly outside cull is finished with one
// chord, for the curve never enters the box there. A nil cull culls nothing.
func flattenQuad(out []point, x0, y0, cx, cy, x1, y1, tol float64, depth int, budget *int, cull *flatCull) []point {
	if cull != nil && cull.misses3(x0, y0, cx, cy, x1, y1) {
		// Culled before the flatness test, and free: see [flatCull.keepQuad].
		if cull.exact && distToLine(cx, cy, x0, y0, x1, y1) > tol {
			cull.keepQuad(len(out), x0, y0, cx, cy, x1, y1, tol, depth)
		}
		cull.chargeChord(budget)
		return append(out, point{x1, y1})
	}
	if depth <= 0 || *budget <= 1 || distToLine(cx, cy, x0, y0, x1, y1) <= tol {
		// Not flat, and stopped by the depth or the budget: a visible piece
		// drawn coarser than asked.
		if cull != nil && distToLine(cx, cy, x0, y0, x1, y1) > tol {
			cull.starved = true
		}
		*budget--
		return append(out, point{x1, y1})
	}
	x01, y01 := (x0+cx)/2, (y0+cy)/2
	x12, y12 := (cx+x1)/2, (cy+y1)/2
	xm, ym := (x01+x12)/2, (y01+y12)/2
	out = flattenQuad(out, x0, y0, x01, y01, xm, ym, tol, depth-1, budget, cull)
	out = flattenQuad(out, xm, ym, x12, y12, x1, y1, tol, depth-1, budget, cull)
	return out
}

// A piece that misses the box is one chord and costs the flattening budget
// nothing, flat or not, dashed or not: the budget is for what shows, and a path
// of curves off the surface, however many, cannot leave the ones on it to be
// drawn as chords, up to the allowance below. It is tested before the piece's
// flatness, for a flat piece off the surface is no cheaper to the curves that
// show. What it costs is the vertex of its chord. A culled piece is never
// subdivided, and only a piece that reaches the box is, up to the budget. A
// curve has at most flattenMaxDepth culled pieces for each piece it flattens, so
// the free chords have an allowance of their own, flatCull.chordCap, four times
// the path's vertex allowance: past it a culled chord is a leaf of the budget
// (the top-level chords of curves off the surface included), so a path of
// enough such curves does take budget from the curves that show after them. A
// curve that shows and is flattened coarser than asked for that reason, or
// because it is cut by the depth, sets flatCull.starved, and the stroke
// reports Truncated: the loss is flagged, never silent.
//
// keepQuad and keepCubic record, for an exact cull, the true length of the arc
// a chord stands for; n is len(out) before the chord is appended. The counting
// pass spends c.lenLeft, which bounds its time (see [lenAllowance]).
func (c *flatCull) keepQuad(n int, x0, y0, cx, cy, x1, y1, tol float64, depth int) {
	l := 0.0
	lengthQuad(x0, y0, cx, cy, x1, y1, tol, depth, &c.lenLeft, &l, &c.starved)
	c.over = append(c.over, segOver{n - 1, l})
}

func (c *flatCull) keepCubic(n int, x0, y0, c1x, c1y, c2x, c2y, x1, y1, tol float64, depth int) {
	l := 0.0
	lengthCubic(x0, y0, c1x, c1y, c2x, c2y, x1, y1, tol, depth, &c.lenLeft, &l, &c.starved)
	c.over = append(c.over, segOver{n - 1, l})
}

// lenAllowance is how many vertices the counting passes of one stroke's
// flattening may spend in all, wherever the curves are: as many as a path may be
// flattened into, so a hostile path costs them at most that much time. Past it a
// curve off the box is measured by its chord, which moves the dashes after it,
// and the stroke reports Truncated.
const lenAllowance = flattenMaxPathPoints

// misses3 and misses4 ask the cull's box; the cull is never nil where they are
// called.
func (c *flatCull) misses3(x0, y0, x1, y1, x2, y2 float64) bool {
	return c.box.misses3(x0, y0, x1, y1, x2, y2)
}

func (c *flatCull) misses4(x0, y0, x1, y1, x2, y2, x3, y3 float64) bool {
	return c.box.misses4(x0, y0, x1, y1, x2, y2, x3, y3)
}

// misses3 reports whether the box of three points lies wholly outside bx.
func (b *dashBox) misses3(x0, y0, x1, y1, x2, y2 float64) bool {
	return max(x0, x1, x2) < b.x0 || min(x0, x1, x2) > b.x1 ||
		max(y0, y1, y2) < b.y0 || min(y0, y1, y2) > b.y1
}

// misses4 reports whether the box of four points lies wholly outside b.
func (b *dashBox) misses4(x0, y0, x1, y1, x2, y2, x3, y3 float64) bool {
	return max(x0, x1, x2, x3) < b.x0 || min(x0, x1, x2, x3) > b.x1 ||
		max(y0, y1, y2, y3) < b.y0 || min(y0, y1, y2, y3) > b.y1
}

// flattenCubic appends the flattened vertices of the cubic bezier
// P0-c1-c2-P1 to out, EXCLUDING the start point P0. It subdivides at the
// midpoint until both controls lie within tol of the P0->P1 chord, or the depth
// budget runs out.
// A cull box ends a piece wholly outside it with one chord, as in [flattenQuad].
func flattenCubic(out []point, x0, y0, c1x, c1y, c2x, c2y, x1, y1, tol float64, depth int, budget *int, cull *flatCull) []point {
	if cull != nil && cull.misses4(x0, y0, c1x, c1y, c2x, c2y, x1, y1) {
		if cull.exact && (distToLine(c1x, c1y, x0, y0, x1, y1) > tol || distToLine(c2x, c2y, x0, y0, x1, y1) > tol) {
			cull.keepCubic(len(out), x0, y0, c1x, c1y, c2x, c2y, x1, y1, tol, depth)
		}
		cull.chargeChord(budget)
		return append(out, point{x1, y1})
	}
	if depth <= 0 || *budget <= 1 || (distToLine(c1x, c1y, x0, y0, x1, y1) <= tol && distToLine(c2x, c2y, x0, y0, x1, y1) <= tol) {
		if cull != nil && (distToLine(c1x, c1y, x0, y0, x1, y1) > tol || distToLine(c2x, c2y, x0, y0, x1, y1) > tol) {
			cull.starved = true
		}
		*budget--
		return append(out, point{x1, y1})
	}
	x01, y01 := (x0+c1x)/2, (y0+c1y)/2
	x12, y12 := (c1x+c2x)/2, (c1y+c2y)/2
	x23, y23 := (c2x+x1)/2, (c2y+y1)/2
	x012, y012 := (x01+x12)/2, (y01+y12)/2
	x123, y123 := (x12+x23)/2, (y12+y23)/2
	xm, ym := (x012+x123)/2, (y012+y123)/2
	out = flattenCubic(out, x0, y0, x01, y01, x012, y012, xm, ym, tol, depth-1, budget, cull)
	out = flattenCubic(out, xm, ym, x123, y123, x23, y23, x1, y1, tol, depth-1, budget, cull)
	return out
}

// lengthQuad adds to *acc the length of the polyline flattenQuad would make of
// the same curve, spending *budget as it would, and stores nothing.
//
// A piece the allowance stops short of flat (budget spent, depth left) is
// measured by its chord, which is shorter than its arc: short is set, and the
// caller flags it.
func lengthQuad(x0, y0, cx, cy, x1, y1, tol float64, depth int, budget *int, acc *float64, short *bool) {
	if depth <= 0 || *budget <= 1 || distToLine(cx, cy, x0, y0, x1, y1) <= tol {
		if *budget <= 1 && depth > 0 && distToLine(cx, cy, x0, y0, x1, y1) > tol {
			*short = true
		}
		*budget--
		*acc += math.Hypot(x1-x0, y1-y0)
		return
	}
	x01, y01 := (x0+cx)/2, (y0+cy)/2
	x12, y12 := (cx+x1)/2, (cy+y1)/2
	xm, ym := (x01+x12)/2, (y01+y12)/2
	lengthQuad(x0, y0, x01, y01, xm, ym, tol, depth-1, budget, acc, short)
	lengthQuad(xm, ym, x12, y12, x1, y1, tol, depth-1, budget, acc, short)
}

// lengthCubic is [lengthQuad] for a cubic.
func lengthCubic(x0, y0, c1x, c1y, c2x, c2y, x1, y1, tol float64, depth int, budget *int, acc *float64, short *bool) {
	if depth <= 0 || *budget <= 1 || (distToLine(c1x, c1y, x0, y0, x1, y1) <= tol && distToLine(c2x, c2y, x0, y0, x1, y1) <= tol) {
		if *budget <= 1 && depth > 0 && (distToLine(c1x, c1y, x0, y0, x1, y1) > tol || distToLine(c2x, c2y, x0, y0, x1, y1) > tol) {
			*short = true
		}
		*budget--
		*acc += math.Hypot(x1-x0, y1-y0)
		return
	}
	x01, y01 := (x0+c1x)/2, (y0+c1y)/2
	x12, y12 := (c1x+c2x)/2, (c1y+c2y)/2
	x23, y23 := (c2x+x1)/2, (c2y+y1)/2
	x012, y012 := (x01+x12)/2, (y01+y12)/2
	x123, y123 := (x12+x23)/2, (y12+y23)/2
	xm, ym := (x012+x123)/2, (y012+y123)/2
	lengthCubic(x0, y0, x01, y01, x012, y012, xm, ym, tol, depth-1, budget, acc, short)
	lengthCubic(xm, ym, x123, y123, x23, y23, x1, y1, tol, depth-1, budget, acc, short)
}

// distToLine returns the perpendicular distance from (px, py) to the infinite
// line through (ax, ay) and (bx, by). When the two anchors coincide it degrades
// to the point-to-point distance.
func distToLine(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	return math.Abs((px-ax)*dy-(py-ay)*dx) / math.Sqrt(l2)
}
