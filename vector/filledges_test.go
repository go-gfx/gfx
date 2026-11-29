package vector

import "testing"

// A fill builds edges too, and a caller that charges its work by EdgeCount has
// to see them: a path of a thousand squares is a thousand squares' edges, and
// the last Stroke's count is not the answer after a Fill.
func TestEdgeCountCountsFillEdges(t *testing.T) {
	var rz Rasterizer
	p := &Path{}
	for i := 0; i < 1000; i++ {
		x := float64(i % 100)
		y := float64(i / 100)
		p.MoveTo(x, y).LineTo(x+0.5, y).LineTo(x+0.5, y+0.5).LineTo(x, y+0.5).Close()
	}
	if _, _, _, _, _, ok := rz.Fill(p, NonZero, 200, 200); !ok {
		t.Fatal("no fill")
	}
	if n := rz.EdgeCount(); n < 4000 {
		t.Fatalf("a fill of 1000 squares counted %d edges, want at least 4000", n)
	}
	// The count follows the last call: a stroke after it is its own, a fill that
	// draws nothing is zero.
	if _, _, _, _, _, ok := rz.Stroke((&Path{}).MoveTo(0, 0).LineTo(10, 10), 2, 200, 200); !ok {
		t.Fatal("no stroke")
	}
	if n := rz.EdgeCount(); n == 0 || n >= 4000 {
		t.Fatalf("a stroke of one segment counted %d edges", n)
	}
	rz.Fill(nil, NonZero, 200, 200)
	if n := rz.EdgeCount(); n != 0 {
		t.Fatalf("a nil fill counted %d edges", n)
	}
}
