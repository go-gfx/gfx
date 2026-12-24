package resample

import (
	"bytes"
	"image"
	"math"
	"runtime"
	"strings"
	"testing"

	"github.com/go-gfx/gfx/raster"
)

var allModes = map[string]Mode{
	"nearest": Nearest, "bilinear": Bilinear, "box": Box, "bicubic": Bicubic, "lanczos": Lanczos,
}

// variants pairs each whole resize with its windowed form.
var variants = map[string]struct {
	whole  func(*raster.Image, int, int, Mode) (*raster.Image, error)
	window func(*raster.Image, int, int, image.Rectangle, Mode) (*raster.Image, error)
}{
	"straight":      {Resize, ResizeWindow},
	"premultiplied": {ResizePremultiplied, ResizeWindowPremultiplied},
}

// crop copies r out of m.
func crop(m *raster.Image, r image.Rectangle) *raster.Image {
	out := raster.New(r.Dx(), r.Dy())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		copy(out.Pix[out.PixOffset(0, y-r.Min.Y):], m.Pix[m.PixOffset(r.Min.X, y):m.PixOffset(r.Max.X, y)])
	}
	return out
}

// TestResizeWindowIsTheCroppedResize is the contract: enlarging, reducing or
// both at once, a window holds the very bytes of the whole result there.
func TestResizeWindowIsTheCroppedResize(t *testing.T) {
	src := randomImage(23, 17, 7)
	for _, size := range []image.Point{{23, 17}, {61, 50}, {9, 5}, {70, 6}, {4, 41}, {1, 1}} {
		full := image.Rectangle{Max: size}
		windows := []image.Rectangle{
			full,
			{Max: image.Pt(1, 1)},
			{Min: size.Sub(image.Pt(1, 1)), Max: size},
			{Min: image.Pt(size.X/3, size.Y/2), Max: image.Pt(size.X/3+(size.X+2)/3, size.Y/2+(size.Y+2)/3)},
			{Min: image.Pt(size.X/2, 0), Max: size},
			{Min: image.Pt(0, size.Y/2), Max: size},
		}
		for variant, fn := range variants {
			for name, mode := range allModes {
				whole, err := fn.whole(src, size.X, size.Y, mode)
				if err != nil {
					t.Fatal(err)
				}
				for _, win := range windows {
					got, err := fn.window(src, size.X, size.Y, win, mode)
					if err != nil {
						t.Fatalf("%s %s %v %v: %v", variant, name, size, win, err)
					}
					want := crop(whole, win)
					if got.W != want.W || got.H != want.H || !bytes.Equal(got.Pix, want.Pix) {
						t.Errorf("%s %s to %v: window %v differs from the crop", variant, name, size, win)
					}
				}
			}
		}
	}
}

// allocated returns the bytes f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestResizeWindowOfAnAbsurdSize asks for the far corner of the largest result
// allowed. Computing the whole would take 1<<64 bytes.
func TestResizeWindowOfAnAbsurdSize(t *testing.T) {
	const n = math.MaxInt32
	src := opaqueImage(40, 30, 3)
	corner := src.At(39, 29)
	win := image.Rect(n-64, n-64, n, n)
	for variant, fn := range variants {
		for name, mode := range allModes {
			var got *raster.Image
			var err error
			spent := allocated(func() { got, err = fn.window(src, n, n, win, mode) })
			if err != nil {
				t.Fatalf("%s %s: %v", variant, name, err)
			}
			if spent > 4<<20 {
				t.Errorf("%s %s: a 64x64 window allocated %d bytes", variant, name, spent)
			}
			if got.W != 64 || got.H != 64 {
				t.Fatalf("%s %s: got %dx%d", variant, name, got.W, got.H)
			}
			// The interpolating kernels ring past the last sample; the others
			// repeat it.
			if mode <= Box && (got.At(0, 0) != corner || got.At(63, 63) != corner) {
				t.Errorf("%s %s: corner is %v and %v, want %v", variant, name, got.At(0, 0), got.At(63, 63), corner)
			}
		}
	}
}

// TestResizeWindowReadsOnlyItsRows checks that a short window of a tall source
// does not filter the whole source into the scratch, which takes 32 bytes a
// pixel.
func TestResizeWindowReadsOnlyItsRows(t *testing.T) {
	src := opaqueImage(64, 8000, 5)
	for _, name := range []string{"box", "bicubic", "lanczos"} {
		spent := allocated(func() {
			if _, err := ResizeWindow(src, 64, 4000, image.Rect(0, 3000, 64, 3004), allModes[name]); err != nil {
				t.Fatal(err)
			}
		})
		if spent > 1<<20 {
			t.Errorf("%s: 4 rows allocated %d bytes, the whole scratch is %d", name, spent, 64*8000*32)
		}
	}
}

func TestResizeWindowErrors(t *testing.T) {
	src := opaqueImage(4, 4, 1)
	const huge = math.MaxInt32
	for _, tc := range []struct {
		name string
		src  *raster.Image
		w, h int
		win  image.Rectangle
		mode Mode
		want string
	}{
		{"zero width", src, 0, 4, image.Rect(0, 0, 1, 1), Box, "must be positive"},
		{"negative height", src, 4, -1, image.Rect(0, 0, 1, 1), Box, "must be positive"},
		{"no source columns", raster.New(0, 4), 4, 4, image.Rect(0, 0, 1, 1), Box, "source is empty"},
		{"no source rows", raster.New(4, 0), 4, 4, image.Rect(0, 0, 1, 1), Box, "source is empty"},
		{"mode too low", src, 4, 4, image.Rect(0, 0, 1, 1), Nearest - 1, "unknown mode"},
		{"mode too high", src, 4, 4, image.Rect(0, 0, 1, 1), Lanczos + 1, "unknown mode"},
		{"empty window", src, 4, 4, image.Rect(2, 2, 2, 3), Box, "empty or outside"},
		{"inverted window", src, 4, 4, image.Rectangle{Min: image.Pt(3, 3), Max: image.Pt(1, 1)}, Box, "empty or outside"},
		{"left of the result", src, 4, 4, image.Rect(-1, 0, 2, 2), Box, "empty or outside"},
		{"below the result", src, 4, 4, image.Rect(0, 0, 4, 5), Box, "empty or outside"},
		{"unaddressable window", src, huge, huge, image.Rect(0, 0, huge, huge), Box, "too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for variant, fn := range variants {
				got, err := fn.window(tc.src, tc.w, tc.h, tc.win, tc.mode)
				if got != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s: got %v, %v, want an error saying %q", variant, got, err, tc.want)
				}
			}
		})
	}
	if _, err := Resize(src, huge, huge, Nearest); err == nil {
		t.Error("Resize accepted a result no slice can hold")
	}
}

// TestResizeRefusesOver31Bits: past 1<<31 the index products no longer fit 64
// bits. An int of 32 bits cannot even name such a size.
func TestResizeRefusesOver31Bits(t *testing.T) {
	over := math.MaxInt32
	over++
	if over < 0 {
		t.Skip("int is 32 bits wide")
	}
	src := opaqueImage(4, 4, 1)
	win := image.Rect(0, 0, 1, 1)
	for _, size := range []image.Point{{over, 4}, {4, over}} {
		if _, err := ResizeWindow(src, size.X, size.Y, win, Nearest); err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%v: got %v", size, err)
		}
	}
	if _, err := ResizeWindow(src, math.MaxInt32, math.MaxInt32, win, Nearest); err != nil {
		t.Errorf("the largest size allowed: %v", err)
	}
}
