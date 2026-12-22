package vector

import (
	"runtime"
	"testing"
	"time"
)

// extremeCurve is a closed path whose one cubic has control points far off any
// surface.
func extremeCurve() *Path {
	return (&Path{}).MoveTo(1, 1).CubicTo(-1e9, 1e9, 0, -1e9, 5, 5).Close()
}

// Extreme stroke geometry costs work bounded by the surface, not by the
// coordinates: the call returns within a budget whatever the width.
func TestStrokeExtremeGeometryReturnsPromptly(t *testing.T) {
	for _, c := range []struct {
		name  string
		width float64
		w, h  int
	}{
		{"wide-1x256", 1e9, 1, 256},
		{"wide-1x4096", 1e9, 1, 4096},
		{"thin-9x7", 1, 9, 7},
	} {
		t.Run(c.name, func(t *testing.T) {
			var rz Rasterizer
			if raceEnabled {
				// The default row limit is seconds of sweep, minutes under the
				// race detector and cover; the work counted below is the same.
				rz.rowBudget = 1 << 20
			}
			done := make(chan struct{})
			start := time.Now()
			go func() {
				defer close(done)
				rz.StrokeWith(extremeCurve(), StrokeStyle{Width: c.width}, c.w, c.h)
			}()
			select {
			case <-done:
			case <-time.After(150 * time.Second):
				t.Fatalf("StrokeWith did not return in 150 s")
			}
			// 0.1 s here, 20 s on a loaded host under the race detector and cover;
			// the unbounded work was past 100 s at this size.
			t.Logf("took %v", time.Since(start))
			// The bound itself is counted, so it holds on any host. A stroke a
			// billion wide shows the whole curve, so its work is the ceilings of a
			// curve's points and of the surface's edge budget; a thin one shows a
			// few pixels of it, and the cull leaves a few points.
			maxFlat, maxEdges := 512, 4096
			if c.width > 1e6 {
				maxFlat = flattenMaxCurvePoints + 16
				maxEdges = defaultBudgetFor(c.w, c.h) + maxPieceEdges
			}
			if rz.ds.flat > maxFlat {
				t.Errorf("flattened %d points, want at most %d", rz.ds.flat, maxFlat)
			}
			if n := rz.EdgeCount(); n > maxEdges {
				t.Errorf("built %d edges, want at most %d", n, maxEdges)
			}
		})
	}
}

// The allocation is proportional to the surface, not to the coordinates.
func TestStrokeExtremeGeometryAllocBounded(t *testing.T) {
	for _, c := range []struct{ w, h int }{{9, 7}, {128, 128}} {
		var rz Rasterizer
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		rz.StrokeWith(extremeCurve(), StrokeStyle{Width: 1}, c.w, c.h)
		runtime.ReadMemStats(&after)
		got := after.TotalAlloc - before.TotalAlloc
		// 64 KiB a pixel of half-perimeter, floor 4 MiB.
		limit := uint64(64<<10) * uint64(c.w+c.h)
		limit = max(limit, 4<<20)
		if got > limit {
			t.Errorf("%dx%d: allocated %d KiB, limit %d KiB", c.w, c.h, got>>10, limit>>10)
		}
	}
}

func coverAt(cov []float64, ox, oy, w, h, x, y int) float64 {
	if x < ox || y < oy || x >= ox+w || y >= oy+h {
		return 0
	}
	return cov[(y-oy)*w+(x-ox)]
}

// Leaving the parts of a curve that cannot reach the surface as chords changes
// no pixel: the stroke of the culled curve equals the stroke of the same curve
// flattened in full.
func TestStrokeCullKeepsCoverage(t *testing.T) {
	const W, H = 64, 48
	curves := []*Path{
		(&Path{}).MoveTo(10, 10).CubicTo(-4000, 300, 4000, -250, 50, 40),
		(&Path{}).MoveTo(-3000, 20).CubicTo(10, 200, 20, -200, 3000, 20),
		(&Path{}).MoveTo(5, 5).QuadTo(9000, -9000, 60, 30),
	}
	for i, c := range curves {
		style := StrokeStyle{Width: 3, Cap: RoundCap, Join: RoundJoin}
		var a, b Rasterizer
		got, gx, gy, gw, gh, ok := a.StrokeWith(c, style, W, H)
		full := &Path{}
		for _, s := range c.flatten(flattenTol) {
			for j, p := range s.pts {
				if j == 0 {
					full.MoveTo(p.x, p.y)
				} else {
					full.LineTo(p.x, p.y)
				}
			}
		}
		want, wx, wy, ww, wh, ok2 := b.StrokeWith(full, style, W, H)
		if ok != ok2 {
			t.Fatalf("curve %d: ok %v vs %v", i, ok, ok2)
		}
		if !ok {
			continue
		}
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				g, w := coverAt(got, gx, gy, gw, gh, x, y), coverAt(want, wx, wy, ww, wh, x, y)
				if d := g - w; d > 1e-6 || d < -1e-6 {
					t.Fatalf("curve %d: pixel %d,%d coverage %v, in full %v", i, x, y, g, w)
				}
			}
		}
	}
}

// Many edges as wide as the surface is tall cost a scanline apiece in the
// sweep; the stroke ends before that work does, and says so.
func TestStrokeRowWorkBounded(t *testing.T) {
	var rz Rasterizer
	rz.rowBudget = 1 << 18 // the ceiling's own size is too slow for a loaded race run
	p := (&Path{}).MoveTo(0, 0)
	for i := 0; i < 60000; i++ {
		p.LineTo(float64(i%2), float64(i%4096))
	}
	start := time.Now()
	rz.StrokeWith(p, StrokeStyle{Width: 8000}, 1, 4096)
	// About a second here, two minutes on a loaded host under race and cover;
	// the truncation below is the deterministic witness, this a backstop.
	if d := time.Since(start); d > 400*time.Second {
		t.Errorf("took %v", d)
	}
	if !rz.Truncated() {
		t.Errorf("a stroke past its row work must say so")
	}
}

// A quadratic far off the box is ended in chords where the box is missed, so
// culling yields fewer points than flattening to tolerance, and the same
// points when the curve crosses the box.
func TestFlattenQuadCullsWhatMissesTheBox(t *testing.T) {
	box := &flatCull{box: dashBox{x0: 0, y0: 0, x1: 16, y1: 16}}
	count := func(cx, cy float64, cull *flatCull) int {
		budget := flattenMaxCurvePoints
		return len(flattenQuad(nil, 1, 1, cx, cy, 5, 5, flattenTol, flattenMaxDepth, &budget, cull))
	}
	if far, full := count(-1e6, 1e6, box), count(-1e6, 1e6, nil); far >= full {
		t.Fatalf("a quad far off the box kept %d points, unculled %d", far, full)
	}
	if near, full := count(8, 12, box), count(8, 12, nil); near != full {
		t.Fatalf("a quad inside the box kept %d points, unculled %d", near, full)
	}
}
