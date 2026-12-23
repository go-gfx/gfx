package vector

import (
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
