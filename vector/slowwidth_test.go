package vector

import (
	"math"
	"math/rand"
	"testing"
)

// slowWidthSeed is the fuzz input (corpus entry seed-slowwidth) of a stroke 1.2e10
// wide, dashed at 1/16, on a 48x256 surface: it fills the edge budget with
// pieces that each cross every scanline, the sweep's worst crossings sort.
var slowWidthSeed = []byte("\x05\x30\x30\x06\x00\x00\x07\x07\x01\x08\x00\x01\x01\x05\x30\x30\x06\x07")

func BenchmarkStrokeSlowWidthSeed(b *testing.B) {
	p, style := decodeFuzzStroke(slowWidthSeed)
	var rz Rasterizer
	rz.SetEdgeBudget(strokeBound(48, 256))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rz.StrokeWith(p, style, 48, 256)
	}
}

// The seed still draws what it drew: it is cut at the edge budget and says so.
func TestSlowWidthSeedStillTruncates(t *testing.T) {
	p, style := decodeFuzzStroke(slowWidthSeed)
	var rz Rasterizer
	rz.SetEdgeBudget(strokeBound(48, 256))
	rz.StrokeWith(p, style, 48, 256)
	if !rz.Truncated() {
		t.Fatal("the seed's stroke was not reported Truncated")
	}
	if n := rz.EdgeCount(); n > strokeBound(48, 256)+maxPieceEdges {
		t.Fatalf("built %d edges", n)
	}
}

// coverInto, whose long scanlines are sorted by the sweep's near-sorted pass,
// gives the coverage, bit for bit, of the reference that sorts every scanline
// from scratch, on lists far past the insertion sort's limit: random edges that
// cross many rows, so the order changes from one sub-scanline to the next.
func TestCoverIntoLongScanlinesMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	const w, h, ss = 40, 30, 4
	for _, n := range []int{30, 200, 3000} {
		for _, rule := range []FillRule{NonZero, EvenOdd} {
			edges := make([]edge, n)
			ref := make([]refEdge, n)
			for i := range edges {
				e := edge{rng.Float64() * w, rng.Float64()*h*1.4 - 3, rng.Float64() * w, rng.Float64()*h*1.4 - 3}
				if i%5 == 0 { // many equal x: ties
					e.x1 = e.x0
				}
				edges[i] = e
				ref[i] = refEdge{e.x0, e.y0, e.x1, e.y1}
			}
			got := make([]float64, w*h)
			coverInto(got, edges, rule, 0, 0, w, h, ss, nil)
			want := make([]float64, w*h)
			refCoverInto(want, ref, rule, 0, 0, w, h, ss, nil)
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("n=%d rule=%v: pixel %d got %v want %v", n, rule, i, got[i], want[i])
				}
			}
		}
	}
}

// TestSortScanLeavesTheActiveListAloneForShortLists holds the split in
// sortScan: a list that fits the insertion sort goes to sortCrossings and the
// active list is not rewritten, a longer one is sorted and the active list takes
// the sorted order, which is what the next sub-scanline starts from.
func TestSortScanLeavesTheActiveListAloneForShortLists(t *testing.T) {
	for _, n := range []int{5, insertionSortMax + 40} {
		sc := &sweep{active: make([]int32, n)}
		xs := make([]crossing, n)
		for i := range xs {
			sc.active[i] = int32(i)
			xs[i] = crossing{x: float64(n - i), dir: 1, id: int32(i)}
		}
		sc.sortScan(xs)
		for i := 1; i < n; i++ {
			if xs[i-1].x > xs[i].x {
				t.Fatalf("n=%d: crossings not sorted at %d", n, i)
			}
		}
		for k := range sc.active {
			want := int32(k) // untouched
			if !insertionFits(n) {
				want = xs[k].id
			}
			if sc.active[k] != want {
				t.Fatalf("n=%d: active[%d] = %d, want %d", n, k, sc.active[k], want)
			}
		}
	}
}

// Edges wholly left or right of the box are parked, not swept: coverInto still
// gives, bit for bit, the coverage of the reference that sweeps them all. The
// edges here span far outside a box that does not start at the origin, begin and
// end at every height so the parked winding is taken up and retired mid-scan, and
// are numerous enough that the active list is long.
func TestCoverIntoParkedEdgesMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	const ox, oy, w, h, ss = 7, 3, 40, 30, 4
	for _, n := range []int{10, 300, 3000} {
		for _, rule := range []FillRule{NonZero, EvenOdd} {
			edges := make([]edge, n)
			ref := make([]refEdge, n)
			for i := range edges {
				var x0, x1 float64
				switch i % 3 {
				case 0: // wholly left
					x0, x1 = -400*rng.Float64()-ox-3, -400*rng.Float64()-ox-3
				case 1: // wholly right
					x0, x1 = ox+w+3+400*rng.Float64(), ox+w+3+400*rng.Float64()
				default: // anywhere
					x0, x1 = rng.Float64()*500-250, rng.Float64()*500-250
				}
				y0, y1 := oy+rng.Float64()*h*1.4-3, oy+rng.Float64()*h*1.4-3
				e := edge{x0, y0, x1, y1}
				edges[i] = e
				ref[i] = refEdge{x0, y0, x1, y1}
			}
			got := make([]float64, w*h)
			coverInto(got, edges, rule, ox, oy, w, h, ss, nil)
			want := make([]float64, w*h)
			refCoverInto(want, ref, rule, ox, oy, w, h, ss, nil)
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("n=%d rule=%v: pixel %d got %v want %v", n, rule, i, got[i], want[i])
				}
			}
		}
	}
}

// A shape whose every edge is left of the box, or right of it, or one of each
// on either side of a box it spans, still fills the box: the spans run out to
// the parked crossings.
func TestCoverIntoFillsFromParkedEdgesAlone(t *testing.T) {
	const w, h, ss = 8, 4, 2
	for name, edges := range map[string][]edge{
		"left and right": {{-100, -1, -100, h + 1}, {100, h + 1, 100, -1}},
		"left only":      {{-100, -1, -100, h + 1}},
	} {
		got := make([]float64, w*h)
		coverInto(got, edges, NonZero, 0, 0, w, h, ss, nil)
		want := make([]float64, w*h)
		for i := range want {
			want[i] = 1
		}
		if name == "left only" { // one crossing bounds no span
			want = make([]float64, w*h)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: pixel %d got %v want %v", name, i, got[i], want[i])
			}
		}
	}
}

// A parked edge that ends exactly on a sample centre no longer crosses it: the
// half-open [ymin, ymax) convention of the swept edges holds for the parked ones.
// With two sub-scanlines a row, y=10.25 is a centre.
func TestCoverIntoParkedEdgeEndingOnASampleCentre(t *testing.T) {
	const w, h, ss, end = 8, 16, 2, 10.25
	for name, x := range map[string]float64{"left": -100, "right": 100} {
		edges := []edge{{x, 0, x, end}, {4, h, 4, 0}}
		ref := []refEdge{{x, 0, x, end}, {4, h, 4, 0}}
		got := make([]float64, w*h)
		coverInto(got, edges, NonZero, 0, 0, w, h, ss, nil)
		want := make([]float64, w*h)
		refCoverInto(want, ref, NonZero, 0, 0, w, h, ss, nil)
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: pixel %d got %v want %v", name, i, got[i], want[i])
			}
		}
	}
}

// An edge is parked only when it reaches more than parkLife below the centre
// that takes it up: one that reaches exactly that far is swept.
func TestCrossingsParkLife(t *testing.T) {
	const sy = 0.25
	for name, tc := range map[string]struct {
		ymax   float64
		parked int
	}{
		"exactly parkLife": {sy + parkLife, 0},
		"longer":           {sy + parkLife + 0.25, 1},
	} {
		edges := []edge{{-100, 0, -100, tc.ymax}}
		sc := &sweep{lo: 0, hi: 8}
		sc.start(edges)
		xs := sc.crossings(edges, sy)
		if len(sc.parked) != tc.parked || len(xs) != 1-tc.parked {
			t.Errorf("%s: %d parked, %d crossings; want %d, %d", name, len(sc.parked), len(xs), tc.parked, 1-tc.parked)
		}
	}
}

// Only a finite, moderate edge that clears the box by the margin is parked: an
// edge with NaN, infinite or huge coordinates, or one that reaches the margin, is
// swept like any other.
func TestParkable(t *testing.T) {
	sc := &sweep{lo: 10, hi: 20}
	inf, nan := math.Inf(1), math.NaN()
	for _, tc := range []struct {
		name         string
		e            edge
		left, parked bool
	}{
		{"left", edge{0, 0, 8, 5}, true, true},
		{"right", edge{22, 0, 30, 5}, false, true},
		{"left touches margin", edge{0, 0, 9, 5}, false, false},
		{"right touches margin", edge{21, 0, 30, 5}, false, false},
		{"straddles", edge{0, 0, 30, 5}, false, false},
		{"inside", edge{12, 0, 15, 5}, false, false},
		{"NaN x", edge{nan, 0, -50, 5}, false, false},
		{"NaN y", edge{-50, nan, -50, 5}, false, false},
		{"Inf x", edge{-inf, 0, -50, 5}, false, false},
		{"Inf y", edge{-50, 0, -50, inf}, false, false},
		{"huge", edge{-2e15, 0, -2e15, 5}, false, false},
		{"just under the limit", edge{-9e14, 0, -9e14, 5}, true, true},
	} {
		left, ok := sc.parkable(tc.e)
		if left != tc.left || ok != tc.parked {
			t.Errorf("%s: parkable = %v, %v; want %v, %v", tc.name, left, ok, tc.left, tc.parked)
		}
	}
}

// The parked edges leave in the order they end, and take their winding and their
// count with them.
func TestParkedHeapRetiresInOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	sc := &sweep{}
	const n = 200
	var wind, right int
	for i := 0; i < n; i++ {
		e := edge{0, 0, 0, 1}
		if i%2 == 0 {
			e.y0, e.y1 = 1, 0
		}
		left := i%3 != 0
		sc.park(e, rng.Float64(), left)
		switch {
		case !left:
			right++
		case i%2 == 0:
			wind--
		default:
			wind++
		}
	}
	if sc.leftWind != wind || sc.rightN != right {
		t.Fatalf("after parking: wind %d right %d, want %d %d", sc.leftWind, sc.rightN, wind, right)
	}
	prev := -1.0
	for len(sc.parked) > 0 {
		top := sc.parked[0]
		if top.ymax < prev {
			t.Fatalf("retired %v after %v", top.ymax, prev)
		}
		prev = top.ymax
		sc.unpark()
	}
	if sc.leftWind != 0 || sc.rightN != 0 {
		t.Fatalf("after retiring all: wind %d right %d", sc.leftWind, sc.rightN)
	}
}

// A long fill whose crossings stay nearly sorted from one sub-scanline to the
// next is sorted by the near-sorted pass, not by the long sort: many parallel
// slanted edges, which pass each other only now and then.
func TestCoverIntoNearlySortedFillAvoidsTheLongSort(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	const w, h, ss, n = 40, 30, 4, 3000
	edges := make([]edge, n)
	for i := range edges {
		x := float64(i) * w / n
		edges[i] = edge{x, -1, x + rng.Float64()*4 - 2, h + 1}
	}
	calls := 0
	saved := sortLongFn
	sortLongFn = func(xs []crossing, cmp func(a, b crossing) int) {
		calls++
		saved(xs, cmp)
	}
	defer func() { sortLongFn = saved }()
	coverInto(make([]float64, w*h), edges, NonZero, 0, 0, w, h, ss, nil)
	if calls > 1 {
		t.Fatalf("the long sort ran %d times on a nearly sorted fill", calls)
	}
}
