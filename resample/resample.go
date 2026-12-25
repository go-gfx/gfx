// Package resample resizes RGBA images with a choice of separable filters:
// nearest-neighbour, bilinear, box/area, bicubic (Catmull-Rom) and Lanczos
// (a=3). It is the shared resizer the go-gfx consumers — go-images, go-widgets,
// go-webengine, desktop icon/thumbnail rendering — build on instead of pulling
// in x/image/draw.
//
// Every mode has a straight variant (Resize) and a premultiplied-alpha variant
// (ResizePremultiplied). Resizing mixes neighbouring pixels, and mixing straight
// (non-premultiplied) colour lets a fully transparent pixel's arbitrary colour
// bleed into the visible edge of a cut-out — a dark or pale fringe.
// ResizePremultiplied multiplies colour by alpha before filtering and divides it
// back out afterwards, which removes the fringe; it is what you want whenever the
// source has transparency. The two coincide on a fully opaque image.
//
// ResizeWindow and ResizeWindowPremultiplied compute only a rectangle of the
// result, byte for byte what cropping the whole would give.
//
// The bicubic and Lanczos modes follow Pillow's convolution resampler: the
// filter footprint widens with the reduction factor, so they antialias a
// reduction as well as interpolate an enlargement. They match Pillow to a high
// PSNR (see docs/perf.md); the premultiplied variants match Pillow's
// premultiplied-alpha RGBA resize.
package resample

import (
	"fmt"
	"image"
	"math"

	"github.com/go-gfx/gfx/raster"
)

// Mode selects the resampling filter.
type Mode int

const (
	// Nearest selects the source pixel nearest each destination pixel. Fast and
	// exact for integer enlargements, but blocky and aliasing.
	Nearest Mode = iota
	// Bilinear linearly interpolates the four nearest source pixels. Smoother
	// than Nearest, but only ever looks at four neighbours, so it aliases a heavy
	// reduction.
	Bilinear
	// Box averages the source region each destination pixel covers, weighting
	// every source pixel by how much of it falls inside — PIL's Image.BOX /
	// OpenCV's INTER_AREA / scikit-image's downscale_local_mean at integer ratios.
	// The plain antialiasing reduction filter; enlarging, it reduces to Nearest.
	Box
	// Bicubic resamples with the Keys cubic (a = -1/2, the Catmull-Rom spline),
	// a smooth four-tap kernel whose footprint widens with the reduction factor:
	// sharper than Bilinear when enlarging and a proper antialiasing low-pass when
	// reducing. Pillow's BICUBIC / x/image/draw's CatmullRom.
	Bicubic
	// Lanczos resamples with the a = 3 windowed-sinc kernel: wider and sharper
	// than Bicubic at more cost, the highest-fidelity mode either direction.
	// Pillow's LANCZOS / x/image/draw's Lanczos.
	Lanczos
)

// Resize returns src scaled to w by h pixels using the given mode, filtering
// each channel independently (straight alpha). It returns an error if w or h is
// not positive or is over 1<<31 - 1, if the result and the working memory would
// take more than 1 TiB (2 GiB where int has 32 bits), if src is empty, or for an
// unknown mode.
//
// The result takes 4*w*h bytes. A caller whose w and h come from an untrusted
// document, and who shows only part of the result, wants ResizeWindow.
func Resize(src *raster.Image, w, h int, mode Mode) (*raster.Image, error) {
	return resize(src, w, h, image.Rectangle{Max: image.Pt(w, h)}, mode, false)
}

// ResizePremultiplied is Resize with the colour channels filtered in
// premultiplied-alpha space, so a transparent pixel's colour does not bleed into
// the visible edge of a cut-out. On a fully opaque image it is identical to
// Resize.
//
// Bicubic and Lanczos premultiply in float64 inside the kernel (full precision);
// Bilinear and Box premultiply in the byte domain around their kernels; Nearest
// selects whole pixels and never blends, so it is unchanged. It returns an error
// in the same cases as Resize.
func ResizePremultiplied(src *raster.Image, w, h int, mode Mode) (*raster.Image, error) {
	return resize(src, w, h, image.Rectangle{Max: image.Pt(w, h)}, mode, true)
}

// ResizeWindow returns the part of Resize(src, w, h, mode) inside window, a
// rectangle in the pixel coordinates of the w by h result: the same bytes as
// resizing the whole and cropping it, without computing or storing the rest.
// The returned image is window.Dx() by window.Dy(), its pixel (0, 0) being the
// result's pixel window.Min.
//
// Time and memory depend on src and on the window, not on w and h, so an image
// blown up to an absurd size by a document costs no more than what is seen of
// it. It returns an error in the same cases as Resize, and if window is empty or
// is not inside the w by h result.
func ResizeWindow(src *raster.Image, w, h int, window image.Rectangle, mode Mode) (*raster.Image, error) {
	return resize(src, w, h, window, mode, false)
}

// ResizeWindowPremultiplied is ResizeWindow for ResizePremultiplied.
func ResizeWindowPremultiplied(src *raster.Image, w, h int, window image.Rectangle, mode Mode) (*raster.Image, error) {
	return resize(src, w, h, window, mode, true)
}

// maxMemory is the most bytes a resize may take: 1 TiB, or what an int counts
// where it has 32 bits. Under it no length computed by the kernels overflows an
// int.
const maxMemory = min(math.MaxInt, 1<<40)

// memoryNeeded bounds from above the bytes of the slices a resize makes: the
// result, the premultiplied copy of the source rows read, and for the separable
// modes the sampling plan of each axis, the float64 scratch between the two
// passes and the accumulator row of each vertical worker. It is a float64
// because the products can exceed 64 bits.
//
// The plans are sized for Lanczos, the widest filter: three source pixels each
// side, times the reduction factor.
func memoryNeeded(srcW, srcH, w, h int, win image.Rectangle, mode Mode, premultiply bool) float64 {
	winW, winH := float64(win.Dx()), float64(win.Dy())
	scaleX, scaleY := float64(srcW)/float64(w), float64(srcH)/float64(h)
	tapsX := 2*math.Ceil(3*max(scaleX, 1)) + 1
	tapsY := 2*math.Ceil(3*max(scaleY, 1)) + 1
	rows := min(float64(srcH), winH*scaleY+tapsY)

	need := 4 * winW * winH
	if premultiply && (mode == Bilinear || mode == Box) {
		need += 4 * float64(srcW) * rows
	}
	if mode >= Box {
		// Three ints an index, then its weights.
		need += 8 * (winW*(3+tapsX) + winH*(3+tapsY))
		need += 32 * winW * (rows + float64(numWorkers(win.Dy())))
	}
	return need
}

// resize computes the part of the w by h resize of src that lies in win. A whole
// resize is the window that covers everything.
func resize(src *raster.Image, w, h int, win image.Rectangle, mode Mode, premultiply bool) (*raster.Image, error) {
	switch {
	case w <= 0 || h <= 0:
		return nil, fmt.Errorf("resample: dimensions must be positive, got %dx%d", w, h)
	case w > math.MaxInt32 || h > math.MaxInt32:
		return nil, fmt.Errorf("resample: dimensions %dx%d are too large", w, h)
	case src.W <= 0 || src.H <= 0:
		return nil, fmt.Errorf("resample: the source is empty, %dx%d", src.W, src.H)
	case mode < Nearest || mode > Lanczos:
		return nil, fmt.Errorf("resample: unknown mode %d", mode)
	case win.Empty() || !win.In(image.Rectangle{Max: image.Pt(w, h)}):
		return nil, fmt.Errorf("resample: window %v is empty or outside the %dx%d result", win, w, h)
	case memoryNeeded(src.W, src.H, w, h, win, mode, premultiply) > maxMemory:
		return nil, fmt.Errorf("resample: a %dx%d result from a %dx%d source is too large", win.Dx(), win.Dy(), src.W, src.H)
	}
	dst := raster.New(win.Dx(), win.Dy())
	switch mode {
	case Nearest:
		resizeNearest(dst.Pix, src.Pix, src.W, src.H, w, h, win)
	case Bilinear:
		resizeBilinear(dst.Pix, src.Pix, src.W, src.H, w, h, win, premultiply)
	case Box:
		resizeArea(dst.Pix, src.Pix, src.W, src.H, w, h, win, premultiply)
	case Bicubic:
		resampleFiltered(dst.Pix, src.Pix, src.W, src.H, w, h, win, cubicFilter, premultiply)
	case Lanczos:
		resampleFiltered(dst.Pix, src.Pix, src.W, src.H, w, h, win, lanczosFilter, premultiply)
	}
	return dst, nil
}
