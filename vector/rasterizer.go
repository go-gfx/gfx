// Copyright (c) 2026, the go-gfx/gfx authors
// All rights reserved.
//
// Use of this source code is governed by a BSD-3-Clause license that can be
// found in the LICENSE file at the root of this repository.

package vector

// Rasterizer turns paths into per-pixel coverage grids. It owns reusable scratch
// buffers (the coverage accumulator, a per-stroke-segment temporary, and a
// scanline crossings list), grown on demand and reused across Fill / Stroke
// calls so a steady stream of vector draws amortises to ~zero allocation. The
// scratch carries no state between calls — each use re-zeroes / resets the region
// it touches — but a returned coverage slice aliases the accumulator, so a caller
// must consume it before the next Fill / Stroke.
//
// The zero Rasterizer is ready to use; it is not safe for concurrent use.
type Rasterizer struct {
	cov []float64   // coverage accumulator
	ds  dashScratch // the runs one stroke is cut into
	so  strokeOut   // the pieces one stroke is made of
	sc  sweep       // the working set of one coverage scan

	edgeBudget int     // stroke edge ceiling; zero means defaultBudgetFor the surface
	rowBudget  float64 // stroke scanline-crossing ceiling; zero means maxStrokeRows

	filled    bool // the last call was a Fill, and EdgeCount reads fillEdgeN
	fillEdgeN int  // the edges the last Fill built
}

// SetEdgeBudget sets how many edges one Stroke may build before it stops
// adding pieces (zero restores the default, which grows with the surface up to
// [DefaultStrokeEdgeBudget]). A stroke that hit
// the ceiling is drawn without its remaining pieces and [Rasterizer.Truncated]
// reports true. Memory and time of a stroke are bounded by this number and the
// surface, never by the values in the path or the dash pattern.
func (rz *Rasterizer) SetEdgeBudget(n int) { rz.edgeBudget = n }

// EdgeCount is how many edges the last Fill or Stroke built: the cost a caller
// with a work budget charges for it. A Fill counts the edges of the flattened
// path, which a path of many curves or subpaths makes as many as it likes.
func (rz *Rasterizer) EdgeCount() int {
	if rz.filled {
		return rz.fillEdgeN
	}
	return len(rz.so.edges)
}

// Truncated reports whether the last Stroke ran out of its edge budget and so
// omits some of its pieces, or drew a curve coarser than asked (a curve of
// extreme size that the flattening budget or depth cut short). A dashed stroke
// also reports true when the counting pass that places the dashes ran out of
// its length allowance and measured a culled, non-flat curve by its chord: the
// dashes after that curve are shifted from where an exact measure puts them.
func (rz *Rasterizer) Truncated() bool { return rz.so.truncated }

// SetStop installs a function polled once before every pixel row of a Fill or
// Stroke; when it returns true the scan stops there, the rows not yet reached
// stay zero, and [Rasterizer.Stopped] reports true. It lets a caller with a
// time budget end one very large fill mid-way instead of after it. A nil
// function removes the check. The function runs on the caller's goroutine and
// should be cheap.
func (rz *Rasterizer) SetStop(fn func() bool) { rz.sc.stop = fn }

// Stopped reports whether the last Fill or Stroke was cut short by the
// function given to [Rasterizer.SetStop], so its grid is incomplete.
func (rz *Rasterizer) Stopped() bool { return rz.sc.stopped }

// covScratch returns cov resized to n float64s and zeroed, growing the backing
// array only when the current one is too small.
func (rz *Rasterizer) covScratch(n int) []float64 {
	if cap(rz.cov) < n {
		rz.cov = make([]float64, n)
	}
	s := rz.cov[:n]
	for i := range s {
		s[i] = 0
	}
	return s
}

// Fill rasterizes pth's interior under rule into a per-pixel coverage grid
// (row-major, values 0..1) over the integer box [ox,oy,w,h] clamped to the
// [0,clampW) x [0,clampH) surface. It returns ok=false — and an untouched grid —
// for a nil path, a path enclosing no area, or one whose bounds fall entirely
// off the clamp surface. Curves are flattened; corner and edge pixels get
// fractional coverage (anti-aliased). The returned grid aliases the Rasterizer's
// scratch and is valid only until the next Fill / Stroke.
func (rz *Rasterizer) Fill(pth *Path, rule FillRule, clampW, clampH int) (cov []float64, ox, oy, w, h int, ok bool) {
	rz.filled, rz.fillEdgeN = true, 0
	if pth == nil {
		return nil, 0, 0, 0, 0, false
	}
	edges := fillEdges(pth.flatten(flattenTol))
	rz.fillEdgeN = len(edges)
	if len(edges) == 0 {
		return nil, 0, 0, 0, 0, false
	}
	minX, minY, maxX, maxY := edgeBounds(edges)
	ox, oy, w, h, ok = clampBox(minX, minY, maxX, maxY, clampW, clampH)
	if !ok {
		return nil, 0, 0, 0, 0, false
	}
	cov = rz.covScratch(w * h)
	coverInto(cov, edges, rule, ox, oy, w, h, pathSS, &rz.sc)
	return cov, ox, oy, w, h, true
}

// Stroke rasterizes pth's outline, width units wide with round joins and caps,
// into a per-pixel coverage grid (row-major, values 0..1) over the integer box
// [ox,oy,w,h] clamped to the [0,clampW) x [0,clampH) surface. The stroke is the
// union of a rectangle per segment and a disk (round join / cap) at every vertex;
// the union is taken as a per-pixel coverage MAX so overlapping pieces never
// double-darken. A closed sub-path strokes its closing segment too. It returns
// ok=false — and an untouched grid — for a nil path, width <= 0, a path with no
// strokeable segment, or one whose bounds fall entirely off the clamp surface.
// The returned grid aliases the Rasterizer's scratch and is valid only until the
// next Fill / Stroke.
