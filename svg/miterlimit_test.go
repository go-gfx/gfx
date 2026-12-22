// Copyright (c) 2026, the go-gfx/gfx authors
// All rights reserved.
//
// Use of this source code is governed by a BSD-3-Clause license that can be
// found in the LICENSE file at the root of this repository.

package svg

import (
	"fmt"
	"image/color"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
)

// A miter limit past what any corner can use is read as the largest one that
// is: the file's number is not a reach the stroker is to take on trust.
func TestStrokeMiterLimitIsClamped(t *testing.T) {
	const tmpl = `<svg viewBox="0 0 40 40" fill="none" stroke-width="6">` +
		`<path d="M6 34 L20 8 L34 34" stroke="currentColor" stroke-miterlimit="%s"/></svg>`
	limit := func(attr string) float64 {
		var got float64
		_, err := Walk(fmt.Sprintf(tmpl, attr), Options{}, SinkFunc(func(s Shape) { got = s.MiterLimit }))
		if err != nil {
			t.Fatalf("Walk(%q): %v", attr, err)
		}
		return got
	}
	for attr, want := range map[string]float64{
		"4": 4, "1000": 1000, "1001": 1000, "1e7": 1000, "10000000": 1000, "1e308": 1000, "inf": 1000,
	} {
		if got := limit(attr); got != want {
			t.Errorf("stroke-miterlimit=%q reaches the stroker as %v, want %v", attr, got, want)
		}
	}
}

// A miter limit of ten million on a few kilobytes of curves far from a small
// surface, which once reached the stroker as a box a million half widths wide,
// costs what any other stroke on that surface costs.
func TestStrokeHugeMiterLimitCostsLittle(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	c := func() float64 { return (r.Float64()*2 - 1) * 1e6 }
	var d strings.Builder
	for i := 0; i < 256; i++ {
		fmt.Fprintf(&d, "M%.0f %.0f C%.0f %.0f %.0f %.0f %.0f %.0f ", c(), c(), c(), c(), c(), c(), c(), c())
	}
	doc := `<svg viewBox="0 0 9 7" fill="none" stroke="currentColor" stroke-width="2" ` +
		`stroke-miterlimit="10000000"><path d="` + d.String() + `"/></svg>`
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := Rasterize(doc, Options{Ink: color.RGBA{A: 255}})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Logf("Rasterize: %v", err)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 16<<20 {
		t.Errorf("allocated %d MiB", got>>20)
	}
}
