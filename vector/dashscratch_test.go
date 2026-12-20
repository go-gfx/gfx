package vector

import (
	"math"
	"math/rand"
	"slices"
	"testing"
)

// dashLine is cut on a scratch of its own, giving the pieces.
func dashLine(line polyline, dash []float64, phase float64, box dashBox, budget *int) []polyline {
	var ds dashScratch
	ds.cut(line, dash, phase, box, budget, new(int), nil)
	return ds.runs
}

// refDashLine is the cutting written with a slice of its own for every dash, as
// it was before the scratch: the pieces cut on a scratch are held to it.
func refDashLine(line polyline, dash []float64, phase float64, box dashBox, budget *int) (out []polyline) {
	pattern := dash
	if len(pattern)%2 == 1 {
		pattern = append(append([]float64{}, dash...), dash...)
	}
	index, on, left := dashStart(pattern, phase)
	var cur []point
	solid := false
	if on {
		cur = []point{line.pts[0]}
	}
	flush := func() {
		if len(cur) > 1 {
			out = append(out, polyline{pts: cur})
		}
		cur = nil
	}
	skip := func(d float64) {
		if d <= 0 {
			return
		}
		flush()
		pos := pattern[index] - left
		for i := 0; i < index; i++ {
			pos += pattern[i]
		}
		index, on, left = dashStart(pattern, pos+d)
	}
	for i := 0; i+1 < len(line.pts); i++ {
		a, b := line.pts[i], line.pts[i+1]
		segLen := math.Hypot(b.x-a.x, b.y-a.y)
		if math.IsNaN(segLen) || math.IsInf(segLen, 0) {
			flush()
			continue
		}
		t0, t1, vis := box.clip(a, b)
		if !vis {
			skip(segLen)
			continue
		}
		at, end := t0*segLen, t1*segLen
		skip(at)
		pointAt := func(at float64) point {
			t := at / math.Max(segLen, math.SmallestNonzeroFloat64)
			return point{a.x + (b.x-a.x)*t, a.y + (b.y-a.y)*t}
		}
		if (on || solid) && cur == nil {
			cur = []point{pointAt(at)}
		}
		for !solid && end-at > left {
			if *budget <= 0 {
				solid = true
				if cur == nil {
					cur = []point{pointAt(at)}
				}
				break
			}
			at += left
			if on {
				cur = append(cur, pointAt(at))
				flush()
			} else {
				cur = []point{pointAt(at)}
			}
			on = !on
			*budget--
			index, left = nextDash(pattern, index)
		}
		if !solid {
			left -= end - at
		}
		if on || solid {
			if t1 < 1 {
				cur = append(cur, pointAt(end))
			} else {
				cur = append(cur, b)
			}
		}
		if t1 < 1 {
			skip(segLen - end)
		}
	}
	flush()
	return out
}

// Random lines, patterns, phases, boxes and budgets, all cut one after another
// on one scratch, give the pieces the plain cutting gives: none is missing,
// none is another line's, and none was written over after it was cut.
func TestDashesCutOnAScratchAreTheSame(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	coord := func() float64 {
		switch rng.Intn(20) {
		case 0:
			return math.NaN()
		case 1:
			return math.Inf(1)
		}
		return rng.Float64()*300 - 100
	}
	var ds dashScratch
	pieces, spent, joined := 0, 0, 0
	for range 3000 {
		line := polyline{pts: make([]point, 2+rng.Intn(6))}
		for i := range line.pts {
			line.pts[i] = point{coord(), coord()}
			if i > 0 && rng.Intn(5) == 0 {
				line.pts[i] = line.pts[i-1]
			}
		}
		dash := make([]float64, 1+rng.Intn(5))
		for i := range dash {
			dash[i] = float64(rng.Intn(4)) * rng.Float64() * 20
		}
		dash[0] += 0.5
		phase := rng.Float64() * 50
		box := dashBox{0, 0, 100, 100}
		b1 := rng.Intn(60)
		b2 := b1
		want := refDashLine(line, dash, phase, box, &b1)
		ds.reset()
		// A line cut before it, so the runs compared do not start at zero.
		other := maxDashPieces
		ds.cut(hline(0, 50, 5), []float64{3}, 1, box, &other, new(int), nil)
		skip := len(ds.runs)
		ds.cut(line, dash, phase, box, &b2, new(int), nil)
		got := ds.runs[skip:]
		same := func(a, b polyline) bool { return a.closed == b.closed && slices.Equal(a.pts, b.pts) }
		if !slices.EqualFunc(got, want, same) || b1 != b2 {
			t.Fatalf("line %v dash %v phase %v:\n got %v (%d left)\nwant %v (%d left)", line.pts, dash, phase, got, b2, want, b1)
		}
		pieces += len(want)
		if b1 == 0 {
			spent++
		}
		for _, l := range want {
			if len(l.pts) > 2 {
				joined++
			}
		}
	}
	if pieces < 1000 || spent < 100 || joined < 100 {
		t.Errorf("the lines drawn at random did not try enough: %d pieces, %d budgets spent, %d dashes round a corner", pieces, spent, joined)
	}
}

// A rasteriser that has drawn a finely dashed line draws the next like it
// without a slice for each dash: thousands of dashes, a handful of allocations.
func TestADashedStrokeReusesItsScratch(t *testing.T) {
	p := (&Path{}).MoveTo(0, 50).LineTo(100, 50)
	style := StrokeStyle{Width: 1, Dash: []float64{0.01}}
	var rz Rasterizer
	draw := func() {
		if _, _, _, _, _, ok := rz.StrokeWith(p, style, 100, 100); !ok {
			t.Fatal("nothing drawn")
		}
	}
	draw()
	if n := rz.EdgeCount(); n < 10000 {
		t.Fatalf("%d edges: the line was not cut finely", n)
	}
	if n := testing.AllocsPerRun(5, draw); n > 20 {
		t.Errorf("%v allocations for a stroke like the last", n)
	}
}

// What the scratch keeps between strokes is bounded by the edge budget, not by
// the path: one of many points or many sub-paths fills it without a dash cut.
func TestTheDashScratchKeepsNoMoreThanTheEdgeBudget(t *testing.T) {
	const budget, many = 64, 10000
	long, parts := &Path{}, &Path{}
	long.MoveTo(0, 0)
	for i := range many {
		x, y := float64(i%100), float64(i/100)
		long.LineTo(x, y+0.5)
		parts.MoveTo(x, y)
		parts.LineTo(x+0.5, y)
	}
	for _, c := range []struct {
		name string
		p    *Path
		dash []float64
	}{
		{"one long line, dashed", long, []float64{1e9}},
		{"many sub-paths, dashed", parts, []float64{1e9}},
		{"many sub-paths, solid", parts, nil},
	} {
		var rz Rasterizer
		rz.SetEdgeBudget(budget)
		rz.StrokeWith(c.p, StrokeStyle{Width: 1, Dash: c.dash}, 100, 100)
		if n := cap(rz.ds.runs); n > budget {
			t.Errorf("%s: room for %d runs kept under a budget of %d edges", c.name, n, budget)
		}
		if n := cap(rz.ds.pts); n > 2*budget+1 {
			t.Errorf("%s: room for %d points kept under a budget of %d edges", c.name, n, budget)
		}
	}
}

// The room kept is compared with the budget at its edge, and with one so large
// that doubling it would wrap.
func TestReleaseKeepsWhatTheEdgesWouldTake(t *testing.T) {
	for _, c := range []struct {
		limit     int
		runs, pts bool // whether the array is kept
	}{{8, true, true}, {7, false, false}, {math.MaxInt, true, true}} {
		ds := dashScratch{runs: make([]polyline, 3, 8), pts: make([]point, 3, 16)}
		ds.release(c.limit)
		if got := cap(ds.runs) == 8; got != c.runs {
			t.Errorf("limit %d: room for 8 runs kept is %v, want %v", c.limit, got, c.runs)
		}
		if got := cap(ds.pts) == 16; got != c.pts {
			t.Errorf("limit %d: room for 16 points kept is %v, want %v", c.limit, got, c.pts)
		}
		if len(ds.runs) != 0 || len(ds.pts) != 0 {
			t.Errorf("limit %d: %d runs and %d points left", c.limit, len(ds.runs), len(ds.pts))
		}
	}
}

// Between strokes the scratch holds no run: one would keep alive the points of a
// path the caller has dropped, or an array the scratch has outgrown.
func TestTheDashScratchHoldsNoRunBetweenStrokes(t *testing.T) {
	var rz Rasterizer
	for _, dash := range [][]float64{nil, {1}} {
		rz.StrokeWith((&Path{}).MoveTo(0, 50).LineTo(100, 50), StrokeStyle{Width: 1, Dash: dash}, 100, 100)
		if len(rz.ds.runs) != 0 || cap(rz.ds.runs) == 0 {
			t.Fatalf("dash %v: %d runs kept, room for %d", dash, len(rz.ds.runs), cap(rz.ds.runs))
		}
		for i, r := range rz.ds.runs[:cap(rz.ds.runs)] {
			if r.pts != nil {
				t.Fatalf("dash %v: run %d still points at its line", dash, i)
			}
		}
	}
}
