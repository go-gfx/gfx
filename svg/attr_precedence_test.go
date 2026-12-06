package svg

import (
	"math"
	"testing"
)

// An attribute given prefixed and unprefixed: the unprefixed (SVG namespace)
// one wins, whatever the order, and what is drawn follows it.
func TestUnprefixedAttributeWinsInEitherOrder(t *testing.T) {
	for name, attrs := range map[string]string{
		"prefixed first":   `x:viewBox="0 0 1 1" viewBox="0 0 24 12"`,
		"unprefixed first": `viewBox="0 0 24 12" x:viewBox="0 0 1 1"`,
	} {
		doc := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:x="urn:x" ` + attrs +
			`><rect width="12" height="12" fill="#000"/></svg>`
		res, err := Rasterize(doc, Options{Scale: 1})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b := res.Image.Bounds(); b.Dx() != 24 || b.Dy() != 12 {
			t.Fatalf("%s: raster %dx%d, want 24x12", name, b.Dx(), b.Dy())
		}
		if res.Image.At(3, 6).A != 255 || res.Image.At(20, 6).A != 0 {
			t.Errorf("%s: the left half must be ink, the right half empty", name)
		}
	}
}

func TestPrefixedAttributeIsUsedWhenAloneAndFirstOfSeveralWins(t *testing.T) {
	n := &xnode{}
	if _, ok := n.attr("href"); ok {
		t.Error("attribute on an empty node")
	}
	doc := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:a="urn:a" xmlns:b="urn:b" a:viewBox="0 0 8 4" b:viewBox="0 0 1 1"/>`
	res, err := Rasterize(doc, Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	if b := res.Image.Bounds(); b.Dx() != 8 || b.Dy() != 4 {
		t.Errorf("raster %dx%d, want the first prefixed 8x4", b.Dx(), b.Dy())
	}
}

func TestGroupAttrsFollowTheSamePrecedence(t *testing.T) {
	for _, attrs := range []string{`a:id="p" id="u" b:id="q"`, `id="u" a:id="p" b:id="q"`, `a:id="p" b:id="q" id="u" id="late"`} {
		doc := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:a="urn:a" xmlns:b="urn:b" viewBox="0 0 4 4"><g ` + attrs + `><rect width="2" height="2"/></g></svg>`
		res, err := Rasterize(doc, Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Groups[0].Attrs["id"]; got != "u" {
			t.Errorf("%s: id = %q, want the first unprefixed", attrs, got)
		}
	}
	doc := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:a="urn:a" xmlns:b="urn:b" viewBox="0 0 4 4"><g a:id="p" b:id="q"/></svg>`
	res, err := Rasterize(doc, Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Groups[0].Attrs["id"]; got != "p" {
		t.Errorf("only prefixed: id = %q, want the first", got)
	}
}

func TestNaNScaleIsRefusedEvenWithBothAxesSet(t *testing.T) {
	if _, err := Rasterize(wideDoc, Options{Scale: math.NaN(), ScaleX: 1, ScaleY: 1}); err == nil {
		t.Error("a NaN Scale was accepted because both axes were set")
	}
}
