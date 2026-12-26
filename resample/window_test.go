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

// TestPremultipliedWindowCopiesOnlyItsRows: Bilinear and Box premultiply a copy
// of the source, which must be of the rows read and not of the whole.
func TestPremultipliedWindowCopiesOnlyItsRows(t *testing.T) {
	src := opaqueImage(500, 2000, 5)
	for _, name := range []string{"bilinear", "box"} {
		spent := allocated(func() {
			if _, err := ResizeWindowPremultiplied(src, 500, 2000, image.Rect(250, 1500, 251, 1501), allModes[name]); err != nil {
				t.Fatal(err)
			}
		})
		if spent > 1<<20 {
			t.Errorf("%s: 1 pixel allocated %d bytes, the source is %d", name, spent, len(src.Pix))
		}
	}
}

// TestPremultipliedModesIgnoreHiddenColour mixes a translucent red with a fully
// transparent green, half and half. The green must not show, and the alpha is
// the mean.
func TestPremultipliedModesIgnoreHiddenColour(t *testing.T) {
	src := raster.New(2, 2)
	for y := 0; y < 2; y++ {
		copy(src.Pix[src.PixOffset(0, y):], []uint8{255, 0, 0, 200, 0, 255, 0, 0})
	}
	for name, mode := range allModes {
		if mode == Nearest {
			continue // it selects a pixel, it never mixes
		}
		got, err := ResizePremultiplied(src, 1, 1, mode)
		if err != nil {
			t.Fatal(err)
		}
		if want := []uint8{255, 0, 0, 100}; !bytes.Equal(got.Pix, want) {
			t.Errorf("%s: got %v, want %v", name, got.Pix, want)
		}
		straight, err := Resize(src, 1, 1, mode)
		if err != nil {
			t.Fatal(err)
		}
		if straight.Pix[1] == 0 {
			t.Errorf("%s: the straight resize hides the green, so this source proves nothing", name)
		}
	}
}

// wantRefusal fails the test unless call returns an error saying want. A panic is
// a failure like another: what a refusal is for is that the caller gets an error.
func wantRefusal(t *testing.T, name, want string, call func() (*raster.Image, error)) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: panic: %v, want an error saying %q", name, r, want)
		}
	}()
	if got, err := call(); got != nil || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: got %v, want an error saying %q", name, err, want)
	}
}

// TestResizeRefusesTooMuchMemory: a size each side of which is allowed can still
// need more than a slice can hold, in the result or, for a small result, in the
// scratch of source rows by result columns.
func TestResizeRefusesTooMuchMemory(t *testing.T) {
	tall := raster.New(1, 1<<18)
	for _, tc := range []struct {
		name  string
		src   *raster.Image
		w, h  int
		modes []string
	}{
		{"result", opaqueImage(4, 4, 1), math.MaxInt32, 1 << 20, []string{"nearest", "bilinear", "box", "bicubic", "lanczos"}},
		{"scratch", tall, 1 << 18, 1, []string{"box", "bicubic", "lanczos"}},
	} {
		for variant, fn := range variants {
			for _, name := range tc.modes {
				wantRefusal(t, tc.name+", "+variant+" "+name, "too large", func() (*raster.Image, error) {
					return fn.whole(tc.src, tc.w, tc.h, allModes[name])
				})
				if t.Failed() {
					// No slice can hold the result, so accepting it only panics. The
					// scratch would really be allocated: do not go on to it.
					return
				}
			}
		}
	}
	// Without a scratch the same small result is fine.
	for _, mode := range []Mode{Nearest, Bilinear} {
		if _, err := Resize(tall, 1<<18, 1, mode); err != nil {
			t.Errorf("mode %d: %v", mode, err)
		}
	}
}

// TestMemoryNeededIsAnUpperBound compares the estimate the refusal rests on with
// what a resize really allocates. Each case makes a different slice the large
// one.
func TestMemoryNeededIsAnUpperBound(t *testing.T) {
	// The runtime rounds a slice up to its size class or to a whole page, and a
	// goroutine costs a little too. The sizes are the smallest that dwarf this:
	// each case runs in every mode, and CI counts every pixel under the race
	// detector.
	const slack = 1 << 17
	for _, tc := range []struct {
		name       string
		srcW, srcH int
		w, h       int
		win        image.Rectangle
	}{
		{"result", 50, 40, 200, 300, image.Rect(0, 0, 200, 300)},
		{"reduction", 500, 400, 50, 40, image.Rect(0, 0, 50, 40)},
		{"one pixel of a wide source", 100000, 1, 200000, 1, image.Rect(199999, 0, 200000, 1)},
		{"premultiplied copy", 400, 400, 1, 1, image.Rect(0, 0, 1, 1)},
		{"accumulator", 1000, 1, 30000, 1, image.Rect(0, 0, 30000, 1)},
		{"scratch", 1, 400, 1000, 1, image.Rect(0, 0, 1000, 1)},
		{"vertical weights", 1, 20000, 1, 10000, image.Rect(0, 0, 1, 10000)},
		{"scratch rows of one result row", 10, 400, 20000, 400, image.Rect(0, 200, 20000, 201)},
		{"an accumulator for each worker", 1, 1, 20000, 8, image.Rect(0, 0, 20000, 8)},
	} {
		src, win := opaqueImage(tc.srcW, tc.srcH, 9), tc.win
		for variant, fn := range variants {
			for name, mode := range allModes {
				need := memoryNeeded(tc.srcW, tc.srcH, tc.w, tc.h, win, mode, variant == "premultiplied")
				used := float64(allocated(func() {
					if _, err := fn.window(src, tc.w, tc.h, win, mode); err != nil {
						t.Fatal(err)
					}
				}))
				if used > need*1.125+slack {
					t.Errorf("%s, %s %s: %.0f bytes allocated, estimated %.0f", tc.name, variant, name, used, need)
				}
				// The scratch has a row for each source row, however far the filter
				// reaches past the edge: counting more would refuse what fits.
				if tc.name == "scratch" && need > 2*used+slack {
					t.Errorf("%s, %s %s: estimated %.0f for %.0f bytes allocated", tc.name, variant, name, need, used)
				}
			}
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
				wantRefusal(t, variant, tc.want, func() (*raster.Image, error) {
					return fn.window(tc.src, tc.w, tc.h, tc.win, tc.mode)
				})
			}
		})
	}
	wantRefusal(t, "Resize", "too large", func() (*raster.Image, error) { return Resize(src, huge, huge, Nearest) })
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
