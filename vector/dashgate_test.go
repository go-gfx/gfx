package vector

import (
	"runtime"
	"testing"
)

// fineDash is a pattern that, on a small surface, cuts as many pieces as the
// ceiling lets it: far past any stop or edge budget.
func fineDash() (*Path, StrokeStyle) {
	p := (&Path{}).MoveTo(0, 50).LineTo(100, 50)
	return p, StrokeStyle{Width: 1, Dash: []float64{1e-4}}
}

// The pieces cut after a gate says stop are none: the cutting ends on the call
// that said so, not at the end of the line.
func TestStrokeLinesHonoursGateWithinOnePiece(t *testing.T) {
	p, style := fineDash()
	const stopAt = 100
	calls := 0
	gate := func(made int) bool { calls++; return made >= stopAt }
	var ds dashScratch
	lines, aborted := ds.strokeLines(p, style, dashBox{-20, -20, 120, 120}, flattenMaxPathPoints, gate)
	if !aborted {
		t.Fatal("not aborted")
	}
	if calls != stopAt {
		t.Fatalf("gate asked %d times, want %d (pieces cut after it said stop)", calls, stopAt)
	}
	if len(lines) > stopAt {
		t.Fatalf("%d pieces kept past a stop at %d", len(lines), stopAt)
	}
	// Without a gate the same line is cut up to the ceiling.
	lines, aborted = ds.strokeLines(p, style, dashBox{-20, -20, 120, 120}, flattenMaxPathPoints, nil)
	if aborted || len(lines) < 1000 {
		t.Fatalf("ungated: aborted=%v pieces=%d", aborted, len(lines))
	}
}

// A stop is honoured while the dashes are being cut: the stop function is asked
// at the first poll and nothing of the dashed line is built or drawn.
func TestDashedStrokeStopsDuringPieceGeneration(t *testing.T) {
	var rz Rasterizer
	calls := 0
	rz.SetStop(func() bool { calls++; return true })
	p, style := fineDash()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, _, _, _, _, ok := rz.StrokeWith(p, style, 100, 100)
	runtime.ReadMemStats(&after)
	if ok || !rz.Stopped() {
		t.Fatalf("ok=%v stopped=%v", ok, rz.Stopped())
	}
	if calls != 1 {
		t.Fatalf("stop asked %d times, want 1", calls)
	}
	if rz.EdgeCount() != 0 {
		t.Fatalf("%d edges built after stop", rz.EdgeCount())
	}
	// 2^18 cut pieces are tens of MB; a stop at the first poll is a few KB.
	if got := after.TotalAlloc - before.TotalAlloc; got > 4<<20 {
		t.Fatalf("allocated %d KB cutting dashes after a stop", got>>10)
	}
}

// An exhausted edge budget ends the cutting too, not only the drawing after it.
func TestDashedStrokeEdgeBudgetEndsPieceGeneration(t *testing.T) {
	var rz Rasterizer
	rz.SetEdgeBudget(100)
	p, style := fineDash()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rz.StrokeWith(p, style, 100, 100)
	runtime.ReadMemStats(&after)
	if !rz.Truncated() {
		t.Fatal("not truncated")
	}
	if n := rz.EdgeCount(); n == 0 || n > 100+maxPieceEdges {
		t.Fatalf("edges %d", n)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 4<<20 {
		t.Fatalf("allocated %d KB cutting dashes past the budget", got>>10)
	}
}

// A stop that comes later than the first poll still ends the cutting then.
func TestDashedStrokeStopAfterSomePolls(t *testing.T) {
	var rz Rasterizer
	calls := 0
	rz.SetStop(func() bool { calls++; return calls >= 3 })
	p, style := fineDash()
	if _, _, _, _, _, ok := rz.StrokeWith(p, style, 100, 100); ok || !rz.Stopped() {
		t.Fatalf("ok=%v stopped=%v", ok, rz.Stopped())
	}
	if calls != 3 {
		t.Fatalf("stop asked %d times, want 3", calls)
	}
}
