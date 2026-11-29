package vector

import "testing"

func countPoints(subs []subpath) int {
	n := 0
	for _, s := range subs {
		n += len(s.pts)
	}
	return n
}

// wide returns a curve that is far wider than any surface, so that flattening
// it to a fine tolerance wants a point for every few pixels it crosses.
func wideQuad() *Path {
	return NewPath().MoveTo(0, 0).QuadTo(5e14, 1e15, 1e15, 0)
}

func wideCubic() *Path {
	return NewPath().MoveTo(0, 0).CubicTo(3e14, 1e15, 7e14, 1e15, 1e15, 0)
}

func TestFlattenCurvePointsAreBounded(t *testing.T) {
	for name, p := range map[string]*Path{"quad": wideQuad(), "cubic": wideCubic()} {
		subs := p.flatten(0.1)
		if n := countPoints(subs); n > 1<<16+64 { // the budget, and a chord for each level still open when it ran out
			t.Errorf("%s: %d points, limit %d", name, n, 1<<16)
		}
		if len(subs) == 0 || len(subs[0].pts) < 2 {
			t.Errorf("%s: the curve left no chord to draw", name)
		}
	}
}

func TestFlattenPathPointsAreBounded(t *testing.T) {
	p := NewPath().MoveTo(0, 0)
	for i := 0; i < 32; i++ {
		p.CubicTo(3e14, 1e15, 7e14, 1e15, 1e15, float64(i))
	}
	if n := countPoints(p.flatten(0.1)); n > 1<<20+32*64 {
		t.Fatalf("%d points, limit %d", n, 1<<20)
	}
}

func TestFlattenNormalCurveUnchanged(t *testing.T) {
	subs := NewPath().MoveTo(0, 0).CubicTo(0, 50, 100, 50, 100, 0).flatten(0.1)
	if n := countPoints(subs); n < 8 || n > 200 {
		t.Fatalf("an ordinary curve flattened to %d points", n)
	}
}
