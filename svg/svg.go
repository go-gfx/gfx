// Copyright (c) 2026, the go-gfx/gfx authors
// All rights reserved.
//
// Use of this source code is governed by a BSD-3-Clause license that can be
// found in the LICENSE file at the root of this repository.

// Package svg parses a document from an SVG subset and rasterises it to a
// straight-alpha RGBA bitmap, built on the sibling [github.com/go-gfx/gfx/vector]
// and [github.com/go-gfx/gfx/raster] packages.
//
// It is not a general-purpose SVG renderer: it understands a practical subset —
// a root <svg> with a viewBox (or width/height), nested <g> groups carrying
// transforms and fills, <path> outlines (commands M/L/H/V/C/S/Q/T/Z and the
// elliptical arcs A/a, absolute and relative), <rect>, <circle>, <ellipse>,
// nested <svg> islands with their own viewBox, and embedded raster <image>
// data URIs.
//
// Fills and STROKES resolve black/white/currentColor/none, #rgb and #rrggbb
// literals, and url(#id) references to a <linearGradient> or <radialGradient> —
// in objectBoundingBox units (the SVG default, placed across the filled shape's
// own box) or userSpaceOnUse. A stroke honours stroke-width, carried through the
// transform as the length it is; caps and joins are round. <rect> honours rx/ry.
// An ink recolour and a transparent-or-opaque paper background are available.
//
// A value this subset does not implement leaves the shape UNPAINTED rather than
// inheriting: silently flooding it with the ancestor's colour is what rendered
// every gradient-filled document as a flat square. Malformed shapes are skipped
// rather than failing the page.
//
// Text is NOT rendered: <text> needs a font, which this package deliberately does
// not depend on.
//
// Every <g> element is reported in [Result.Groups] together with the
// device-pixel bounding box of everything it drew. That is the generic seam a
// consumer uses to map a group attribute back to a screen region: filter
// [Result.Groups] by whatever attribute you care about — id, class, aria-*, a
// custom data-* marker — and read its [Group.Bounds]. The package itself
// assigns no meaning to any particular attribute.
package svg

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // register JPEG decoder for embedded images
	_ "image/png"  // register PNG decoder for embedded images
	"math"
	"strconv"
	"strings"

	"github.com/go-gfx/gfx/raster"
	"github.com/go-gfx/gfx/vector"
)

// Options controls rasterization.
type Options struct {
	Scale float64 // device pixels per SVG user-unit (pt), both axes. <=0 defaults to 2.0

	// ScaleX and ScaleY override Scale on one axis, so a document can be
	// rasterised stretched (viewBox 30x10 into 18x40 pixels is ScaleX 0.6,
	// ScaleY 4) instead of rendered small and stretched afterwards. Zero or
	// negative means "use Scale" for that axis, so existing callers that set
	// only Scale are unchanged. A stroke is scaled by the geometric mean of
	// the two (the square root of the matrix determinant), one number for
	// both directions: the stroke is NOT stretched per axis as a browser
	// would draw it, so a horizontal and a vertical line of the same
	// stroke-width come out equally thick, between what the two axes would
	// give. Dash lengths and the radius of a radial gradient use the same
	// mean, so a radial gradient stays CIRCULAR under an anisotropic scale
	// (an ellipse needs a transformed paint in package vector, which is a
	// new API, not a change here; the shapes themselves are exact). The
	// surface and its ceilings are measured on the two axes together. A NaN
	// Scale is refused even when both axes are set.
	ScaleX, ScaleY float64
	Ink            color.RGBA // colour used for the default black / currentColor fills
	Paper          color.RGBA // page background fill (the document's fill="white" rect). If Paper.A==0, no background is painted (transparent).

	// MaxPixels refuses a surface larger than this, and skips an embedded
	// <image> larger than this. Zero means [DefaultMaxPixels].
	//
	// ⛔ Both numbers it guards come from the DOCUMENT, and an SVG is the kind
	// of thing people accept from strangers. A service rendering uploads should
	// set this to what its own pages need rather than inherit the default.
	MaxPixels int

	// The ceilings below refuse a document with a [*LimitError] (which matches
	// [ErrLimit]) instead of truncating it. Zero means the default; see the
	// Default* constants and the package README's "untrusted input" section.
	//
	// MaxBytes bounds the document text, MaxElements the XML elements,
	// MaxDepth their nesting, MaxSegments the path commands summed over every
	// shape. MaxWork bounds the pixel operations the render performs — each
	// painted box, clip, opacity layer and image counts its area — and defaults
	// to 64 full surfaces, never under 1<<24: it is what stops a few thousand
	// small elements each covering the whole page.
	MaxBytes    int
	MaxElements int
	MaxDepth    int
	MaxSegments int
	MaxWork     int
}

// DefaultMaxPixels is the surface [Rasterize] will produce when no ceiling is
// given, and the largest embedded raster it will decode.
//
// ⛔ Said in bytes, because a count of pixels does not tell anybody what it
// permits: a surface is four bytes a pixel, so forty million pixels is a
// hundred and sixty MILLION BYTES — 152 MiB. That is the same ceiling
// go-pdfkit/render uses, and it is a little over A4 at 600 dots to the inch.
//
// A service rendering documents from strangers should set [Options.MaxPixels]
// to what its own pages need rather than inherit this.
const DefaultMaxPixels = 40_000_000

// Group records one <g> element: its attributes (namespace-insensitive local
// names) and the device-pixel bounding box of everything drawn within it,
// including nested descendants. A group that drew nothing has an empty Bounds
// (see [image.Rectangle.Empty]). Groups are reported in document order.
type Group struct {
	Attrs  map[string]string
	Bounds image.Rectangle
}

// Result is a rasterized SVG document.
type Result struct {
	Image  *raster.Image // straight-alpha RGBA surface, W*H pixels
	Groups []Group       // one entry per <g> element, in document order
}

// xnode is a generic XML element used to load the whole document tree.
type xnode struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Children []xnode    `xml:",any"`
}

// attr returns the value of the named attribute and whether it was present.
//
// ⛔ Precedence when a name is given more than once: the UNPREFIXED attribute
// (the one in the SVG namespace) wins, whatever the order, because that is the
// one the format defines; a prefixed one (xlink:href, a foreign x:viewBox) is
// used only when no unprefixed one exists, and among prefixed ones the first
// wins. Taking the first of any prefix let `x:viewBox="0 0 1 1" viewBox="0 0
// 24 12"` size a document from a foreign attribute.
func (n *xnode) attr(name string) (string, bool) {
	prefixed, found := "", false
	for _, a := range n.Attrs {
		if a.Name.Local != name {
			continue
		}
		if a.Name.Space == "" {
			return a.Value, true
		}
		if !found {
			prefixed, found = a.Value, true
		}
	}
	return prefixed, found
}

// attrOr returns the named attribute or def when absent.
func (n *xnode) attrOr(name, def string) string {
	if v, ok := n.attr(name); ok {
		return v
	}
	return def
}

// attrMap returns every attribute keyed by its namespace-insensitive local
// name. When two attributes share a local name the unprefixed one wins
// whatever the order, as in [xnode.attr]; among prefixed ones the first wins.
func (n *xnode) attrMap() map[string]string {
	m := make(map[string]string, len(n.Attrs))
	for _, a := range n.Attrs {
		if _, seen := m[a.Name.Local]; !seen {
			m[a.Name.Local] = a.Value
		}
	}
	done := make(map[string]bool, 0)
	for _, a := range n.Attrs {
		if a.Name.Space == "" && !done[a.Name.Local] {
			m[a.Name.Local] = a.Value
			done[a.Name.Local] = true
		}
	}
	return m
}

// errNoSVG is returned when the document has no parseable <svg> root.
var errNoSVG = errors.New("svg: no parseable <svg> root")

// state is the inherited rendering context flowing down the element tree.
type state struct {
	m         matrix          // composed user->device transform
	fill      color.RGBA      // resolved current fill colour
	paint     bool            // whether the current fill paints anything
	fillRef   string          // id of the paint server filling the shape, "" for a plain colour
	stroke    color.RGBA      // resolved current stroke colour
	strokeOn  bool            // whether the outline is drawn
	strokeRef string          // id of the paint server stroking the shape
	strokeW   float64         // stroke width in USER units; scaled by m at paint time
	fillRule  vector.FillRule // nonzero (initial) or evenodd
	cap       vector.LineCap  // butt (initial), round or square
	join      vector.LineJoin // miter (initial), round or bevel
	miter     float64         // miter limit; zero lets the stroker use its default
	dash      []float64       // dash pattern in USER units; empty draws solid
	dashPhase float64         // dash offset in USER units
	fillOp    float64         // fill-opacity, 0..1
	strokeOp  float64         // stroke-opacity, 0..1
	clips     []*clipMask     // clips in force, intersected at paint time
	groups    []int           // indices into renderer.groups of the enclosing <g> ancestors
	vpW, vpH  float64         // current viewport size, for percentage lengths
}

// renderer holds the target surface and per-page options.
type renderer struct {
	root      xnode
	img       *raster.Image
	ink       color.RGBA
	paper     color.RGBA
	groups    []Group
	grads     map[string]gradient   // paint servers, by id
	clipDefs  map[string]*xnode     // <clipPath> elements, by id
	clipCache map[clipKey]*clipMask // clips already rasterised
	maxPixels int                   // the ceiling an embedded <image> may not pass

	lim      limits // resolved ceilings
	work     int64  // pixel operations charged so far
	segments int64  // path commands built so far
	clipMem  int64  // bytes held by cached clip masks
	err      error  // first ceiling passed; the walk stops once set

	// sink, when set, takes the shapes instead of the surface: the walk is
	// [Walk] rather than [Rasterize] and img is nil. unsupported collects the
	// features that walk met and could not hand over.
	sink        Sink
	unsupported map[string]bool

	// layers is the stack of open opacity groups, innermost last; spare holds
	// cleared buffers for reuse.
	layers []layer
	spare  []*raster.Image
}

// maxLayers bounds how many opacity groups may be open at once. Each is a
// full-size buffer and the nesting depth comes from the document, so it must
// not be left unbounded: deeper groups are drawn without their own opacity.
const maxLayers = 8

// layer is one open opacity group: the surface it will be blended onto and the
// device-pixel box painted into its own buffer.
type layer struct {
	under *raster.Image
	box   image.Rectangle
}

// beginLayer redirects drawing into a fresh transparent buffer. It reports
// false, changing nothing, for a walk (which has no surface; the feature is
// noted instead) or past maxLayers.
func (r *renderer) beginLayer() bool {
	if r.sink != nil {
		r.note("opacity")
		return false
	}
	if len(r.layers) >= maxLayers {
		return false
	}
	r.charge(int64(r.img.W) * int64(r.img.H))
	var buf *raster.Image
	if n := len(r.spare); n > 0 {
		buf, r.spare = r.spare[n-1], r.spare[:n-1]
	} else {
		buf = raster.New(r.img.W, r.img.H)
	}
	r.layers = append(r.layers, layer{under: r.img})
	r.img = buf
	return true
}

// endLayer blends the open group onto the surface beneath it, once, with
// opacity op, then clears the painted box and recycles the buffer.
func (r *renderer) endLayer(op float64) {
	l := r.layers[len(r.layers)-1]
	r.layers = r.layers[:len(r.layers)-1]
	src, dst := r.img, l.under
	box := l.box.Intersect(src.Bounds())
	r.charge(int64(box.Dx()) * int64(box.Dy()))
	for y := box.Min.Y; y < box.Max.Y; y++ {
		so := src.PixOffset(box.Min.X, y)
		do := dst.PixOffset(box.Min.X, y)
		for x := box.Min.X; x < box.Max.X; x++ {
			if a := src.Pix[so+3]; a != 0 {
				sa := uint8(math.Round(float64(a) * op))
				blendOver(dst.Pix[do:do+4], src.Pix[so], src.Pix[so+1], src.Pix[so+2], sa)
			}
			so += 4
			do += 4
		}
		row := src.Pix[src.PixOffset(box.Min.X, y):src.PixOffset(box.Max.X, y)]
		for i := range row {
			row[i] = 0
		}
	}
	r.spare = append(r.spare, src)
	r.img = dst
	if n := len(r.layers); n > 0 {
		r.layers[n-1].box = r.layers[n-1].box.Union(box)
	}
}

// gradient is one <linearGradient> or <radialGradient>. Coordinates are kept as
// authored: in the default objectBoundingBox units they are fractions of the
// filled shape's bounding box, which is why a gradient cannot be turned into a
// [vector.Paint] until the shape being painted is known.
type gradient struct {
	radial     bool
	x1, y1     float64 // linear: start point
	x2, y2     float64 // linear: end point
	cx, cy, rr float64 // radial: centre and radius
	userSpace  bool    // gradientUnits="userSpaceOnUse"
	stops      []vector.Stop
}

// collectDefs walks the whole document once, recording every paint server and
// every <clipPath> it finds by id. A pre-pass is required because SVG allows a
// shape to reference a definition declared after it.
func (r *renderer) collectDefs(n *xnode) {
	if n.XMLName.Local == "clipPath" {
		if id, ok := n.attr("id"); ok && id != "" {
			if r.clipDefs == nil {
				r.clipDefs = map[string]*xnode{}
			}
			r.clipDefs[id] = n
		}
	}
	switch n.XMLName.Local {
	case "linearGradient", "radialGradient":
		if id, ok := n.attr("id"); ok && id != "" {
			stops := 0
			for i := range n.Children {
				if n.Children[i].XMLName.Local == "stop" {
					stops++
				}
			}
			if stops > maxStops {
				r.fail("gradient stops", int64(stops), maxStops)
				return
			}
			r.grads[id] = parseGradient(n)
		}
	}
	for i := range n.Children {
		r.collectDefs(&n.Children[i])
	}
}

// parseGradient reads one paint server element and its <stop> children.
func parseGradient(n *xnode) gradient {
	g := gradient{
		radial:    n.XMLName.Local == "radialGradient",
		x2:        1, // SVG default: x1,y1,y2 = 0, x2 = 1
		cx:        0.5,
		cy:        0.5,
		rr:        0.5,
		userSpace: n.attrOr("gradientUnits", "") == "userSpaceOnUse",
	}
	num := func(name string, dst *float64) {
		if v, ok := n.attr(name); ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(v, "%")), 64); err == nil {
				if strings.HasSuffix(strings.TrimSpace(v), "%") {
					f /= 100
				}
				*dst = f
			}
		}
	}
	num("x1", &g.x1)
	num("y1", &g.y1)
	num("x2", &g.x2)
	num("y2", &g.y2)
	num("cx", &g.cx)
	num("cy", &g.cy)
	num("r", &g.rr)
	for i := range n.Children {
		c := &n.Children[i]
		if c.XMLName.Local != "stop" {
			continue
		}
		off := 0.0
		if v, ok := c.attr("offset"); ok {
			t := strings.TrimSpace(v)
			if f, err := strconv.ParseFloat(strings.TrimSuffix(t, "%"), 64); err == nil {
				if strings.HasSuffix(t, "%") {
					f /= 100
				}
				off = f
			}
		}
		col, ok := parseHexColor(c.attrOr("stop-color", ""))
		if !ok {
			switch strings.TrimSpace(c.attrOr("stop-color", "")) {
			case "white":
				col = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			case "black":
				col = color.RGBA{A: 255}
			default:
				continue
			}
		}
		if v, ok := c.attr("stop-opacity"); ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 && f <= 1 {
				col.A = uint8(f * 255)
			}
		}
		g.stops = append(g.stops, vector.Stop{Offset: off, Color: col})
	}
	return g
}

// paintExists reports whether a paint reference can be resolved. A reference to
// an id the document never declares must leave the shape UNPAINTED: treating it
// as an inherited colour is what flooded every gradient-filled logo with the
// black root fill.
func (r *renderer) paintExists(ref string) bool {
	if ref == "" {
		return true
	}
	_, ok := r.grads[ref]
	return ok
}

// paintFor turns a resolved paint into a [vector.Paint] for the box the shape
// covers. An objectBoundingBox gradient is placed across that box; a
// userSpaceOnUse one is placed by the current transform.
func (r *renderer) paintFor(st state, ref string, flat color.RGBA, ox, oy, w, h int) vector.Paint {
	g, ok := r.grads[ref]
	if !ok || len(g.stops) == 0 {
		flat.A = 255
		return vector.SolidPaint{Color: flat}
	}
	mapPt := func(x, y float64) (float64, float64) {
		if g.userSpace {
			return st.m.apply(x, y)
		}
		return float64(ox) + x*float64(w), float64(oy) + y*float64(h)
	}
	if g.radial {
		cx, cy := mapPt(g.cx, g.cy)
		rr := g.rr * float64(w)
		if g.userSpace {
			rr = g.rr * st.m.scale()
		}
		return vector.NewRadialGradient(cx, cy, rr, vector.Pad, g.stops...)
	}
	x1, y1 := mapPt(g.x1, g.y1)
	x2, y2 := mapPt(g.x2, g.y2)
	return vector.NewLinearGradient(x1, y1, x2, y2, vector.Pad, g.stops...)
}

// Rasterize parses ONE SVG document and renders it to a Result. It returns an
// error only for a document with no parseable <svg> root.
func Rasterize(doc string, opt Options) (*Result, error) {
	r, st, w, h, err := prepare(doc, opt)
	if err != nil {
		return nil, err
	}
	r.img = raster.New(w, h)

	// Opaque background: prefill the whole surface with Paper.
	if opt.Paper.A > 0 {
		for i := 0; i+3 < len(r.img.Pix); i += 4 {
			r.img.Pix[i] = opt.Paper.R
			r.img.Pix[i+1] = opt.Paper.G
			r.img.Pix[i+2] = opt.Paper.B
			r.img.Pix[i+3] = opt.Paper.A
		}
	}

	rootOp := 1.0
	if v, ok := r.root.attr("opacity"); ok {
		rootOp = parseOpacity(v, 1)
	}
	if rootOp < 1 && r.beginLayer() {
		for i := range r.root.Children {
			r.render(&r.root.Children[i], st)
		}
		r.endLayer(rootOp)
		if r.err != nil {
			return nil, r.err
		}
		return &Result{Image: r.img, Groups: r.groups}, nil
	}
	for i := range r.root.Children {
		r.render(&r.root.Children[i], st)
	}
	if r.err != nil {
		return nil, r.err
	}
	return &Result{Image: r.img, Groups: r.groups}, nil
}

// prepare does everything [Rasterize] and [Walk] share: parse the document,
// work out the viewport, check the pixel ceiling, collect the paint servers
// and build the initial state.
//
// ⛔ It exists so the two endings cannot drift apart. A shape's geometry,
// inheritance and transform must be the same whether it is being drawn or
// handed to a sink — two copies of this would be two documents.
func prepare(doc string, opt Options) (*renderer, state, int, int, error) {
	if err := prescan(doc, opt.limits(0, 0)); err != nil {
		return nil, state{}, 0, 0, err
	}
	var root xnode
	if err := xml.Unmarshal([]byte(doc), &root); err != nil {
		return nil, state{}, 0, 0, errNoSVG
	}
	if root.XMLName.Local != "svg" {
		return nil, state{}, 0, 0, errNoSVG
	}

	sx, sy := opt.axisScales()

	vbMinX, vbMinY, vbW, vbH, ok := rootViewport(&root)
	if !ok {
		return nil, state{}, 0, 0, errNoSVG
	}

	// ⛔ Compared as float64 BEFORE it becomes an int. A document may name any
	// float — 1e30 included — and converting that is implementation-defined:
	// arm64 saturates to MaxInt64, amd64 gives MinInt64, and two saturated
	// values multiplied wrap around to 1, which passes any ceiling.
	fw, fh := math.Round(vbW*sx), math.Round(vbH*sy)
	if !(fw > 0 && fh > 0) { // false for NaN as well
		return nil, state{}, 0, 0, errNoSVG
	}
	// ⛔ The surface is four bytes a pixel and its size comes from the
	// DOCUMENT. Measured before this check existed: a hundred-odd bytes of
	// text declaring width="40000" height="40000" allocated 6.1 GiB and was
	// rasterised without complaint. Scale multiplies it, and Scale is ours —
	// but the two numbers it multiplies are not.
	//
	// Multiplied in int64: two values a file chose, multiplied in int on a
	// 32-bit build, is how a ceiling is passed by overflowing past it.
	max := opt.MaxPixels
	if max <= 0 {
		max = DefaultMaxPixels
	}
	if fw*fh > float64(max) {
		return nil, state{}, 0, 0, &LimitError{What: fmt.Sprintf("pixels (a surface of %.0fx%.0f)", fw, fh),
			Got: int64(min(fw*fh, math.MaxInt64/2)), Max: int64(max)}
	}
	w, h := int(fw), int(fh)

	ink := opt.Ink
	if ink == (color.RGBA{}) {
		ink = color.RGBA{0, 0, 0, 255}
	}

	r := &renderer{
		root:      root,
		ink:       ink,
		paper:     opt.Paper,
		maxPixels: max,
		lim:       opt.limits(w, h),
	}

	r.grads = map[string]gradient{}
	r.collectDefs(&r.root)
	if r.err != nil {
		return nil, state{}, 0, 0, r.err
	}

	st := state{
		// Scale to device pixels AND translate the viewBox minimum to the origin,
		// so a viewBox like "0 -960 960 960" lands its content on the raster.
		m:     matrix{sx, 0, 0, sy, -vbMinX * sx, -vbMinY * sy},
		fill:  ink,
		paint: true,
		// The initial values from the SVG 1.1 property index: fill black,
		// stroke none, stroke-width 1, fill-rule nonzero, stroke-linecap butt,
		// stroke-linejoin miter, both opacities 1. ButtCap and MiterJoin are the
		// zero values, so they are named here rather than left implicit — the
		// previous code reached the stroker through a convenience wrapper that
		// forced ROUND, which happened to match Iconoir and would silently
		// round every pack that asks for butt.
		strokeW:  1,
		fillRule: vector.NonZero,
		cap:      vector.ButtCap,
		join:     vector.MiterJoin,
		fillOp:   1,
		strokeOp: 1,
		vpW:      vbW,
		vpH:      vbH,
	}
	// The root <svg> carries presentation attributes like any other element, and
	// they are inherited by everything inside it.
	st = r.applyPaintAttrs(&r.root, st)
	return r, st, w, h, nil
}

// axisScales resolves Scale, ScaleX and ScaleY into the two factors. An axis
// that names none (<=0) takes Scale, and a Scale that names none takes 2.0, so
// the uniform path computes exactly what it always did. NaN is not "none": it
// passes through and the surface check refuses it, as it always refused a NaN
// Scale.
func (o Options) axisScales() (sx, sy float64) {
	s := o.Scale
	if s != s { // NaN: refused by the surface check even if both axes are set
		return s, s
	}
	if s <= 0 {
		s = 2.0
	}
	sx, sy = o.ScaleX, o.ScaleY
	if sx <= 0 {
		sx = s
	}
	if sy <= 0 {
		sy = s
	}
	return sx, sy
}

// rootViewport determines the SVG user-space origin (minX, minY) and dimensions
// (w, h) from viewBox (preferred) or width/height. A viewBox may carry a
// non-zero — even negative — minimum (e.g. "0 -960 960 960", common in
// Material-style icon sets); the caller translates by (-minX, -minY) so that
// content lands on the raster instead of off it.
func rootViewport(root *xnode) (minX, minY, w, h float64, ok bool) {
	if vb, ok := root.attr("viewBox"); ok {
		f := parseFloats(vb)
		if len(f) == 4 && f[2] > 0 && f[3] > 0 {
			return f[0], f[1], f[2], f[3], true
		}
	}
	w = parseLen(root.attrOr("width", ""), 0)
	h = parseLen(root.attrOr("height", ""), 0)
	if w > 0 && h > 0 {
		return 0, 0, w, h, true
	}
	return 0, 0, 0, 0, false
}

// render walks one element, deriving a child state and drawing leaf shapes.
// notRendered are elements whose children define something for later use and are
// never drawn where they stand: <defs> holds reusable content, <clipPath> and
// <mask> hold shapes that clip or mask rather than paint, and <symbol>,
// <marker> and <pattern> are templates a <use> or a paint reference instantiates.
//
// Painting them is not a small error. pgf wraps every clipped picture in a
// <clipPath> whose shape is the picture's own frame, so drawing it laid an
// opaque plate over the whole figure — a pgfplots axis came out as a black
// rectangle with the data drawn on top of it.
var notRendered = map[string]bool{
	"defs": true, "clipPath": true, "mask": true,
	"symbol": true, "marker": true, "pattern": true,
}

// applyPaintAttrs folds an element's presentation attributes into the inherited
// state. It is separate from render because the ROOT <svg> needs it too, and the
// root is not rendered: Rasterize walks its children.
//
// That gap silently changed what an icon pack looks like. Iconoir puts
// fill="none" and stroke-width="1.5" on the root and stroke="currentColor" on
// each path, so with the root's attributes dropped every closed path inherited
// the default fill and a magnifier came out as a solid disc — 40% of the box
// inked instead of a thin outline — while the open handle path still stroked
// correctly and made the result look deliberate.
func (r *renderer) applyPaintAttrs(n *xnode, st state) state {
	if v, ok := n.attr("fill"); ok {
		st.fill, st.paint, st.fillRef = resolveFill(v, st.fill, st.paint, r.ink, r.paper)
		st.paint = st.paint && r.paintExists(st.fillRef)
	}
	if v, ok := n.attr("stroke"); ok {
		st.stroke, st.strokeOn, st.strokeRef = resolveFill(v, st.stroke, st.strokeOn, r.ink, r.paper)
		st.strokeOn = st.strokeOn && r.paintExists(st.strokeRef)
	}
	if v, ok := n.attr("fill-rule"); ok {
		// Read through the same function as clip-rule: the two attributes name
		// one rule, and two spellings of it would drift apart.
		st.fillRule = parseFillRule(v, st.fillRule)
	}
	if v, ok := n.attr("fill-opacity"); ok {
		st.fillOp = parseOpacity(v, st.fillOp)
	}
	if v, ok := n.attr("stroke-opacity"); ok {
		st.strokeOp = parseOpacity(v, st.strokeOp)
	}
	if v, ok := n.attr("stroke-linecap"); ok {
		switch strings.TrimSpace(v) {
		case "butt":
			st.cap = vector.ButtCap
		case "round":
			st.cap = vector.RoundCap
		case "square":
			st.cap = vector.SquareCap
		}
	}
	if v, ok := n.attr("stroke-linejoin"); ok {
		switch strings.TrimSpace(v) {
		case "miter":
			st.join = vector.MiterJoin
		case "round":
			st.join = vector.RoundJoin
		case "bevel":
			st.join = vector.BevelJoin
		}
	}
	if v, ok := n.attr("stroke-miterlimit"); ok {
		// Below 1 is an error; the stroker's own default stands.
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 1 {
			// A limit of 1000 already lets through every corner wider than a
			// tenth of a degree; a file asking for more is asking for a miter
			// reach of 1e7 half widths, not for a corner.
			st.miter = min(f, maxMiterLimit)
		}
	}
	if v, ok := n.attr("stroke-dasharray"); ok {
		st.dash = parseDashArray(v, st.vpW)
		if len(st.dash) > maxDashes {
			r.fail("dasharray entries", int64(len(st.dash)), maxDashes)
			st.dash = nil
		}
	}
	if v, ok := n.attr("stroke-dashoffset"); ok {
		st.dashPhase = parseLen(v, st.vpW)
	}
	if v, ok := n.attr("stroke-width"); ok {
		// An explicit width of zero switches the outline OFF, so the value is
		// taken whatever it is rather than only when positive. A width this
		// subset cannot parse reads as zero, which matches the package's rule
		// that a malformed shape is skipped rather than guessed at.
		st.strokeW = parseLen(v, st.vpW)
	}
	return st
}

func (r *renderer) render(n *xnode, parent state) {
	if r.err != nil || notRendered[n.XMLName.Local] {
		return
	}
	st := parent

	if v, ok := n.attr("transform"); ok {
		st.m = parent.m.mul(parseTransform(v))
	}
	st = r.applyPaintAttrs(n, st)
	if v, ok := n.attr("clip-path"); ok {
		if id, ok := parsePaintRef(v); ok {
			// ⛔ A clip is a rasterised MASK here, not a path, so a walk cannot
			// hand it over — and clipFor would allocate a surface the walk does
			// not have. It is reported instead, and clipFor is never called.
			if r.sink != nil {
				if _, ok := r.clipDefs[id]; ok {
					r.note("clip-path")
				}
			} else if c := r.clipFor(id, st); c != nil {
				// Clips nest by intersection, so a clip on a group and a clip
				// on the shape inside it both apply. A fresh slice keeps
				// siblings from aliasing one another's backing array.
				nc := make([]*clipMask, len(parent.clips)+1)
				copy(nc, parent.clips)
				nc[len(parent.clips)] = c
				st.clips = nc
			}
		}
	}
	if n.XMLName.Local == "g" {
		idx := len(r.groups)
		r.groups = append(r.groups, Group{Attrs: n.attrMap()})
		// Extend the ancestor list with a fresh slice so sibling groups never
		// alias each other's backing array.
		ng := make([]int, len(parent.groups)+1)
		copy(ng, parent.groups)
		ng[len(parent.groups)] = idx
		st.groups = ng
	}

	// opacity is not inherited and is not a per-child multiplier: the element
	// is rendered whole into its own buffer, which is then blended once (SVG
	// 1.1 §14.5).
	if v, ok := n.attr("opacity"); ok {
		if op := parseOpacity(v, 1); op < 1 {
			if r.beginLayer() {
				defer r.endLayer(op)
			}
		}
	}

	switch n.XMLName.Local {
	// ⛔ The shape elements are named HERE and again in shapePath, and both
	// lists must agree. A name present in one and missing from the other is
	// not an error anywhere: the element is walked and then dropped, or never
	// walked at all, and either way it is simply not painted. <line> was
	// missing from both; <ellipse> was missing until v0.24.0.
	case "path", "rect", "circle", "ellipse", "polygon", "polyline", "line":
		if st.paint || st.strokeOn {
			if p, ok := r.shapePath(n, st); ok {
				r.fillPath(p, st)
			}
		}
	case "image":
		// An embedded raster is not a shape; a vector consumer has to be told
		// it was there rather than left with a document missing a picture.
		if r.sink != nil {
			r.note("image")
		} else {
			r.drawImage(n, st)
		}
	case "svg":
		// A nested <svg> island: apply x/y offset and viewBox scaling, then
		// descend into its children as a group.
		st.m = r.nestedTransform(n, st)
		if vb, ok := n.attr("viewBox"); ok {
			if f := parseFloats(vb); len(f) == 4 && f[2] > 0 && f[3] > 0 {
				st.vpW, st.vpH = f[2], f[3]
			}
		}
		for i := range n.Children {
			r.render(&n.Children[i], st)
		}
	default:
		// <g> and any other container: just descend.
		for i := range n.Children {
			r.render(&n.Children[i], st)
		}
	}
}

// nestedTransform builds the transform for a nested <svg>: the element's own
// transform (already folded into st.m by render) composed with translate(x,y)
// and, if a viewBox is present, an extra scale mapping the viewBox onto
// width/height.
func (r *renderer) nestedTransform(n *xnode, st state) matrix {
	x := parseLen(n.attrOr("x", "0"), st.vpW)
	y := parseLen(n.attrOr("y", "0"), st.vpH)
	m := st.m.mul(matrix{1, 0, 0, 1, x, y})
	if vb, ok := n.attr("viewBox"); ok {
		f := parseFloats(vb)
		if len(f) == 4 && f[2] > 0 && f[3] > 0 {
			w := parseLen(n.attrOr("width", ""), st.vpW)
			h := parseLen(n.attrOr("height", ""), st.vpH)
			if w > 0 && h > 0 {
				m = m.mul(matrix{w / f[2], 0, 0, h / f[3], 0, 0})
			}
		}
	}
	return m
}

// addBounds unions a device-space rectangle into every enclosing <g> group's
// bounding box.
func (r *renderer) addBounds(st state, rect image.Rectangle) {
	if n := len(r.layers); n > 0 {
		r.layers[n-1].box = r.layers[n-1].box.Union(rect)
	}
	for _, gi := range st.groups {
		r.groups[gi].Bounds = r.groups[gi].Bounds.Union(rect)
	}
}

// fillPath rasterizes a device-space path: first its interior, then its outline,
// recording the covered bounding box against the enclosing groups.
//
// The two are composited in turn rather than gathered first, because a
// Rasterizer's coverage grid aliases its own scratch buffer and is only valid
// until the next Fill or Stroke call.
// scaleCov multiplies a coverage span by an opacity. paintFor forces a solid
// paint to full alpha, so fill-opacity and stroke-opacity are applied to the
// coverage instead — which is also where they belong for a gradient, whose own
// stop alphas must not be overwritten.
func scaleCov(cov []float64, k float64) []float64 {
	if k >= 1 {
		return cov
	}
	out := make([]float64, len(cov))
	for i, c := range cov {
		out[i] = c * k
	}
	return out
}

// strokeOK checks what a stroke asks of the stroker, and reports false after
// recording the ceiling it passed. The width, in device pixels, must be a sane
// length; and the number of dashes is estimated as the length of the path's
// control polygon — never shorter than the curve — over the pattern's period,
// because a dash of 1e-9 along a long path cuts it into billions of pieces.
func (r *renderer) strokeOK(p *vector.Path, st state) bool {
	scale := st.m.scale()
	if !finite(st.strokeW*scale, st.dashPhase*scale) {
		r.fail("stroke width", 0, maxCoord)
		return false
	}
	period := 0.0
	for _, d := range st.dash {
		period += d * scale
	}
	if len(st.dash)%2 == 1 {
		period *= 2
	}
	if !(period > 0) {
		return true // no dashes, or a collapsed transform: nothing to cut
	}
	var length, cx, cy float64
	p.Each(func(op vector.PathOp, pts ...[2]float64) {
		for _, q := range pts {
			length += math.Hypot(q[0]-cx, q[1]-cy)
			cx, cy = q[0], q[1]
		}
	})
	if length/period > maxDashRuns {
		r.fail("dash runs", 0, maxDashRuns)
		return false
	}
	return true
}

func (r *renderer) fillPath(p *vector.Path, st state) {
	// A walk takes the outline itself; only a rasterising run needs pixels.
	if r.sink != nil {
		r.emit(p, st)
		return
	}
	var rz vector.Rasterizer
	if st.paint && st.fillOp > 0 {
		if cov, ox, oy, w, h, ok := rz.Fill(p, st.fillRule, r.img.W, r.img.H); ok {
			r.charge(int64(w) * int64(h) * int64(1+len(st.clips)))
			if applyClips(st.clips, cov, ox, oy, w, h) {
				vector.Composite(r.img, scaleCov(cov, st.fillOp), ox, oy, w, h,
					r.paintFor(st, st.fillRef, st.fill, ox, oy, w, h))
				r.addBounds(st, image.Rect(ox, oy, ox+w, oy+h))
			}
		}
	}
	if r.err != nil || !st.strokeOn || st.strokeW <= 0 || st.strokeOp <= 0 || !r.strokeOK(p, st) {
		return
	}
	// A stroke width is a length in user units, so it passes through the
	// transform like any other length — and so do the dash lengths.
	scale := st.m.scale()
	style := vector.StrokeStyle{
		Width:      st.strokeW * scale,
		Cap:        st.cap,
		Join:       st.join,
		MiterLimit: st.miter,
		DashPhase:  st.dashPhase * scale,
	}
	if len(st.dash) > 0 {
		style.Dash = make([]float64, len(st.dash))
		for i, d := range st.dash {
			style.Dash[i] = d * scale
		}
	}
	if cov, ox, oy, w, h, ok := rz.StrokeWith(p, style, r.img.W, r.img.H); ok {
		r.charge(int64(w) * int64(h) * int64(1+len(st.clips)))
		if applyClips(st.clips, cov, ox, oy, w, h) {
			vector.Composite(r.img, scaleCov(cov, st.strokeOp), ox, oy, w, h,
				r.paintFor(st, st.strokeRef, st.stroke, ox, oy, w, h))
			r.addBounds(st, image.Rect(ox, oy, ox+w, oy+h))
		}
	}
}

// shapePath builds the device-space outline of one shape element, and reports
// false for anything that is not a shape this subset draws.
//
// It is the single place a shape's geometry is written, so a <clipPath> clips
// with exactly the outline the renderer would otherwise have painted — the two
// cannot drift apart.
func (r *renderer) shapePath(n *xnode, st state) (*vector.Path, bool) {
	p, ok := r.buildShape(n, st)
	if !ok {
		return nil, false
	}
	// ⛔ Checked here, once, because this is the one place every outline is
	// made — drawn, clipped or walked. A command count is a document-wide
	// budget; a coordinate that is NaN, infinite or ten million pixels away is
	// refused rather than handed to a flattener that subdivides in proportion to
	// the size of the curve.
	r.segments += int64(p.Len())
	if r.segments > r.lim.segments {
		r.fail("path commands", 0, r.lim.segments)
		return nil, false
	}
	bad := false
	p.Each(func(_ vector.PathOp, pts ...[2]float64) {
		for _, q := range pts {
			if !finite(q[0], q[1]) {
				bad = true
			}
		}
	})
	if bad {
		r.fail("coordinate magnitude", 0, maxCoord)
		return nil, false
	}
	return p, true
}

// buildShape is the geometry of one shape element, unchecked.
func (r *renderer) buildShape(n *xnode, st state) (*vector.Path, bool) {
	switch n.XMLName.Local {
	case "path":
		d, ok := n.attr("d")
		if !ok {
			return nil, false
		}
		return buildPath(d, st.m)
	case "rect":
		return rectPath(n, st)
	case "circle":
		return circlePath(n, st)
	case "ellipse":
		return ellipsePath(n, st)
	case "polygon":
		return polyPath(n, st, true)
	case "polyline":
		return polyPath(n, st, false)
	case "line":
		return linePath(n, st)
	}
	return nil, false
}

// linePath builds a <line>. It is an open two-point path, so it shows only
// under a stroke -- SVG 1.1 11.2 gives it no interior for a fill to find.
//
// ⛔ It was absent from the switch above, and a shape that is absent is not
// rejected: shapePath returns false and the element is dropped in silence.
// That is the second time -- <ellipse> was missing until v0.24.0 and a logo's
// disc disappeared the same way -- so line_test.go asserts PIXELS rather than
// parsing, which is the only kind of test that can tell the two apart.
func linePath(n *xnode, st state) (*vector.Path, bool) {
	x1 := parseLen(n.attrOr("x1", "0"), st.vpW)
	y1 := parseLen(n.attrOr("y1", "0"), st.vpH)
	x2 := parseLen(n.attrOr("x2", "0"), st.vpW)
	y2 := parseLen(n.attrOr("y2", "0"), st.vpH)
	if x1 == x2 && y1 == y2 {
		return nil, false
	}
	p := vector.NewPath()
	ax, ay := st.m.apply(x1, y1)
	bx, by := st.m.apply(x2, y2)
	p.MoveTo(ax, ay)
	p.LineTo(bx, by)
	return p, true
}

// rectPath builds a <rect>, rounded when rx or ry says so.
func rectPath(n *xnode, st state) (*vector.Path, bool) {
	x := parseLen(n.attrOr("x", "0"), st.vpW)
	y := parseLen(n.attrOr("y", "0"), st.vpH)
	w := parseLen(n.attrOr("width", "0"), st.vpW)
	h := parseLen(n.attrOr("height", "0"), st.vpH)
	if w <= 0 || h <= 0 {
		return nil, false
	}
	rx := parseLen(n.attrOr("rx", n.attrOr("ry", "0")), st.vpW)
	ry := parseLen(n.attrOr("ry", n.attrOr("rx", "0")), st.vpH)
	if rx > w/2 {
		rx = w / 2
	}
	if ry > h/2 {
		ry = h / 2
	}
	p := vector.NewPath()
	if rx > 0 && ry > 0 {
		buildRoundRect(p, x, y, w, h, rx, ry, st.m)
		return p, true
	}
	x0, y0 := st.m.apply(x, y)
	x1, y1 := st.m.apply(x+w, y)
	x2, y2 := st.m.apply(x+w, y+h)
	x3, y3 := st.m.apply(x, y+h)
	p.MoveTo(x0, y0)
	p.LineTo(x1, y1)
	p.LineTo(x2, y2)
	p.LineTo(x3, y3)
	p.Close()
	return p, true
}

// circlePath builds a <circle>, approximating the disc with four cubics.
func circlePath(n *xnode, st state) (*vector.Path, bool) {
	cx := parseLen(n.attrOr("cx", "0"), st.vpW)
	cy := parseLen(n.attrOr("cy", "0"), st.vpH)
	rr := parseLen(n.attrOr("r", "0"), st.vpW)
	return ovalPath(cx, cy, rr, rr, st)
}

// ellipsePath builds an <ellipse>, which is a circle with two radii.
//
// It is separate from <circle> only because the attributes differ: rx and ry
// against r. SVG 1.1 §9.4 says a zero or absent radius disables rendering,
// which is the same rule as a circle's, and rx/ry resolve against the
// viewport's width and height respectively -- a percentage radius on a
// non-square viewport is not the same number on both axes.
func ellipsePath(n *xnode, st state) (*vector.Path, bool) {
	cx := parseLen(n.attrOr("cx", "0"), st.vpW)
	cy := parseLen(n.attrOr("cy", "0"), st.vpH)
	rx := parseLen(n.attrOr("rx", "0"), st.vpW)
	ry := parseLen(n.attrOr("ry", "0"), st.vpH)
	return ovalPath(cx, cy, rx, ry, st)
}

// ovalPath approximates an axis-aligned oval with four cubics -- the standard
// construction, exact at the four extremes and within about 0.03% between them.
func ovalPath(cx, cy, rx, ry float64, st state) (*vector.Path, bool) {
	if rx <= 0 || ry <= 0 {
		return nil, false
	}
	const k = 0.5522847498307936
	p := vector.NewPath()
	move := func(x, y float64) { dx, dy := st.m.apply(x, y); p.MoveTo(dx, dy) }
	cube := func(c1x, c1y, c2x, c2y, x, y float64) {
		a1x, a1y := st.m.apply(c1x, c1y)
		a2x, a2y := st.m.apply(c2x, c2y)
		ex, ey := st.m.apply(x, y)
		p.CubicTo(a1x, a1y, a2x, a2y, ex, ey)
	}
	move(cx+rx, cy)
	cube(cx+rx, cy+k*ry, cx+k*rx, cy+ry, cx, cy+ry)
	cube(cx-k*rx, cy+ry, cx-rx, cy+k*ry, cx-rx, cy)
	cube(cx-rx, cy-k*ry, cx-k*rx, cy-ry, cx, cy-ry)
	cube(cx+k*rx, cy-ry, cx+rx, cy-k*ry, cx+rx, cy)
	p.Close()
	return p, true
}

// polyPath builds a <polygon> (closed) or a <polyline> (left open) from its
// "points" list — a flat run of x,y pairs separated by commas and/or
// whitespace. Fewer than two points builds nothing. An open polyline with a
// fill still fills as if closed, which is the SVG rule.
func polyPath(n *xnode, st state, closed bool) (*vector.Path, bool) {
	pts, ok := n.attr("points")
	if !ok {
		return nil, false
	}
	f := parseFloats(pts)
	if len(f) < 4 {
		return nil, false
	}
	p := vector.NewPath()
	x0, y0 := st.m.apply(f[0], f[1])
	p.MoveTo(x0, y0)
	for i := 2; i+1 < len(f); i += 2 {
		x, y := st.m.apply(f[i], f[i+1])
		p.LineTo(x, y)
	}
	if closed {
		p.Close()
	}
	return p, true
}

// drawImage decodes an embedded raster <image> and blits it into the transformed
// destination rectangle with nearest-neighbour sampling. Decode failures are
// silently skipped.
func (r *renderer) drawImage(n *xnode, st state) {
	href, ok := n.attr("href")
	if !ok {
		if href, ok = n.attr("xlink:href"); !ok {
			return
		}
	}
	data, ok := decodeDataURI(href)
	if !ok {
		return
	}
	// ⛔ The HEADER first. image.Decode allocates the pixel buffer before it
	// discovers anything is wrong, so a check on what it returns is a check
	// after the fact: measured, a 246-byte SVG whose <image> claimed
	// 20000x20000 held 1526.1 MiB and was then drawn into a 100x100 surface.
	// The picture is base64 in an attribute, so nothing about the document's
	// size says what it will cost.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return
	}
	if int64(cfg.Width)*int64(cfg.Height) > int64(r.maxPixels) {
		return
	}
	// A decode allocates and touches every source pixel, and each <image> may be
	// the size of the whole ceiling, so they count against the work budget.
	r.charge(int64(cfg.Width) * int64(cfg.Height))
	if r.err != nil {
		return
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return
	}
	x := parseLen(n.attrOr("x", "0"), st.vpW)
	y := parseLen(n.attrOr("y", "0"), st.vpH)
	w := parseLen(n.attrOr("width", "0"), st.vpW)
	h := parseLen(n.attrOr("height", "0"), st.vpH)
	if w <= 0 || h <= 0 {
		return
	}

	// Destination bounding box from the four transformed corners.
	xs := []float64{}
	ys := []float64{}
	for _, c := range [][2]float64{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}} {
		dx, dy := st.m.apply(c[0], c[1])
		xs = append(xs, dx)
		ys = append(ys, dy)
	}
	dx0 := int(math.Floor(minf(xs)))
	dy0 := int(math.Floor(minf(ys)))
	dx1 := int(math.Ceil(maxf(xs)))
	dy1 := int(math.Ceil(maxf(ys)))
	dx0, dy0 = clampi(dx0, 0, r.img.W), clampi(dy0, 0, r.img.H)
	dx1, dy1 = clampi(dx1, 0, r.img.W), clampi(dy1, 0, r.img.H)
	if dx1 <= dx0 || dy1 <= dy0 {
		return
	}
	r.charge(int64(dx1-dx0) * int64(dy1-dy0))

	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	spanX := float64(dx1 - dx0)
	spanY := float64(dy1 - dy0)
	// Nearest-neighbour: map each destination pixel centre onto a source index
	// in [0, sw-1] / [0, sh-1]. Rounding against (dim-1) keeps the index in range
	// without a boundary clamp.
	for py := dy0; py < dy1; py++ {
		fy := (float64(py-dy0) + 0.5) / spanY
		syc := sb.Min.Y + int(math.Round(fy*float64(sh-1)))
		for px := dx0; px < dx1; px++ {
			fx := (float64(px-dx0) + 0.5) / spanX
			sxc := sb.Min.X + int(math.Round(fx*float64(sw-1)))
			cr, cg, cb, ca := src.At(sxc, syc).RGBA()
			off := r.img.PixOffset(px, py)
			blendOver(r.img.Pix[off:off+4], uint8(cr>>8), uint8(cg>>8), uint8(cb>>8), uint8(ca>>8))
		}
	}
	r.addBounds(st, image.Rect(dx0, dy0, dx1, dy1))
}

// blendOver composites a straight-alpha source pixel over a straight-alpha
// destination pixel in place.
func blendOver(dst []uint8, sr, sg, sb, sa uint8) {
	if sa == 0 {
		return
	}
	if sa == 255 {
		dst[0], dst[1], dst[2], dst[3] = sr, sg, sb, 255
		return
	}
	af := float64(sa) / 255
	da := float64(dst[3]) / 255
	outA := af + da*(1-af) // > 0 because af > 0 here
	blend := func(s, d uint8) uint8 {
		sv := float64(s) / 255 * af
		dv := float64(d) / 255 * da * (1 - af)
		return uint8(math.Round((sv + dv) / outA * 255))
	}
	dst[0] = blend(sr, dst[0])
	dst[1] = blend(sg, dst[1])
	dst[2] = blend(sb, dst[2])
	dst[3] = uint8(math.Round(outA * 255))
}

// decodeDataURI extracts the raw bytes of a base64 data: URI. It reports
// ok=false for non-data or non-base64 URIs.
func decodeDataURI(href string) ([]byte, bool) {
	href = strings.TrimSpace(href)
	if !strings.HasPrefix(href, "data:") {
		return nil, false
	}
	comma := strings.IndexByte(href, ',')
	if comma < 0 {
		return nil, false
	}
	meta := href[len("data:"):comma]
	if !strings.Contains(meta, "base64") {
		return nil, false
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(href[comma+1:]))
	if err != nil {
		return nil, false
	}
	return data, true
}

func minf(v []float64) float64 {
	m := v[0]
	for _, x := range v[1:] {
		if x < m {
			m = x
		}
	}
	return m
}

func maxf(v []float64) float64 {
	m := v[0]
	for _, x := range v[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

func clampi(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
