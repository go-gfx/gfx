package svg

import (
	"image/color"
	"math"
	"testing"
)

const wideDoc = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 30 10"><rect width="15" height="10" fill="#000"/></svg>`

func TestAxisScalesResolution(t *testing.T) {
	for _, c := range []struct {
		name   string
		o      Options
		sx, sy float64
	}{
		{"zero value defaults to 2", Options{}, 2, 2},
		{"uniform only", Options{Scale: 3}, 3, 3},
		{"x overrides", Options{Scale: 3, ScaleX: 5}, 5, 3},
		{"y overrides", Options{Scale: 3, ScaleY: 5}, 3, 5},
		{"both override", Options{Scale: 3, ScaleX: 0.5, ScaleY: 4}, 0.5, 4},
		{"axis without Scale", Options{ScaleX: 7}, 7, 2},
		{"negative axis means none", Options{Scale: 3, ScaleX: -1, ScaleY: -2}, 3, 3},
	} {
		if sx, sy := c.o.axisScales(); sx != c.sx || sy != c.sy {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", c.name, sx, sy, c.sx, c.sy)
		}
	}
}

// The case that motivated the option: a 30x10 viewBox into an 18x40 box.
func TestPerAxisScaleSizesTheSurfaceOnEachAxis(t *testing.T) {
	res, err := Rasterize(wideDoc, Options{ScaleX: 0.6, ScaleY: 4})
	if err != nil {
		t.Fatal(err)
	}
	if b := res.Image.Bounds(); b.Dx() != 18 || b.Dy() != 40 {
		t.Fatalf("surface %dx%d, want 18x40", b.Dx(), b.Dy())
	}
	// The left half of the viewBox is filled: columns 0..8 ink, 9..17 paper.
	black := color.RGBA{0, 0, 0, 255}
	if got := res.Image.At(4, 20); got != black {
		t.Errorf("(4,20) = %v, want ink", got)
	}
	if got := res.Image.At(14, 20); got == black {
		t.Errorf("(14,20) = %v, want paper", got)
	}
}

// A per-axis raster draws what the uniform one draws, resampled: the shape
// edges land where the two scales put them.
func TestPerAxisScaleEqualsUniformWhenAxesAgree(t *testing.T) {
	a, err := Rasterize(wideDoc, Options{Scale: 4})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Rasterize(wideDoc, Options{ScaleX: 4, ScaleY: 4})
	if err != nil {
		t.Fatal(err)
	}
	if a.Image.Bounds() != b.Image.Bounds() {
		t.Fatalf("bounds %v vs %v", a.Image.Bounds(), b.Image.Bounds())
	}
	bb := a.Image.Bounds()
	for y := bb.Min.Y; y < bb.Max.Y; y++ {
		for x := bb.Min.X; x < bb.Max.X; x++ {
			if a.Image.At(x, y) != b.Image.At(x, y) {
				t.Fatalf("pixel (%d,%d): %v vs %v", x, y, a.Image.At(x, y), b.Image.At(x, y))
			}
		}
	}
}

func TestPerAxisStrokeUsesTheGeometricMean(t *testing.T) {
	doc := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path d="M0 5L10 5" stroke="#000" stroke-width="2"/></svg>`
	var got float64
	_, err := Walk(doc, Options{ScaleX: 1, ScaleY: 4}, SinkFunc(func(s Shape) { got = s.StrokeWidth }))
	if err != nil {
		t.Fatal(err)
	}
	if want := 2 * math.Sqrt(1*4); math.Abs(got-want) > 1e-9 {
		t.Errorf("stroke width %v, want %v", got, want)
	}
}

func TestPerAxisScaleIsBoundedByThePixelCeiling(t *testing.T) {
	// Each axis alone is modest; the product is what the ceiling measures.
	if _, err := Rasterize(wideDoc, Options{ScaleX: 1e4, ScaleY: 1e4}); err == nil {
		t.Error("a 300000x100000 surface was accepted")
	}
	if _, err := Rasterize(wideDoc, Options{ScaleX: math.NaN(), ScaleY: 1}); err == nil {
		t.Error("a NaN ScaleX was accepted")
	}
	if _, err := Rasterize(wideDoc, Options{ScaleX: 1, ScaleY: 1, MaxPixels: 299}); err == nil {
		t.Error("300 pixels accepted under MaxPixels 299")
	}
	if _, err := Rasterize(wideDoc, Options{ScaleX: 1, ScaleY: 1, MaxPixels: 300}); err != nil {
		t.Errorf("300 pixels refused under MaxPixels 300: %v", err)
	}
}

func benchAxis(b *testing.B, o Options) {
	doc := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 400">` + shapes(50) + `</svg>`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Rasterize(doc, o); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUniformScale(b *testing.B)   { benchAxis(b, Options{Scale: 1}) }
func BenchmarkPerAxisScaleEq(b *testing.B) { benchAxis(b, Options{ScaleX: 1, ScaleY: 1}) }
func BenchmarkPerAxisScaleNE(b *testing.B) { benchAxis(b, Options{ScaleX: 0.5, ScaleY: 2}) }
