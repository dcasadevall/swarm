package server

import (
	"math"
	"testing"

	"github.com/dcasadevall/swarm/internal/grid"
	"github.com/dcasadevall/swarm/internal/sim"
	"github.com/dcasadevall/swarm/internal/wire"
)

func newTestWorld(t *testing.T, n int, size float32) (*sim.World, *grid.Grid) {
	t.Helper()
	w := sim.NewWorld(n, size, size, 11)
	g := grid.New(size, size, 128)
	g.Rebuild(w.PosX, w.PosY)
	return w, g
}

func TestBuildDeltaFirstMessageIsSnapshot(t *testing.T) {
	w, g := newTestWorld(t, 20_000, 4096)
	v := NewView(2048, 2048, 320, 180)

	msg := v.BuildDelta(w, g, true)
	if msg[0] != wire.MsgSnapshot {
		t.Fatalf("message type = %d, want snapshot (%d)", msg[0], wire.MsgSnapshot)
	}
	if v.LastVisible == 0 {
		t.Fatal("snapshot saw no entities")
	}
}

// A stationary client watching a moving world pays less after the first
// message, because only changed fields go on the wire.
//
// How much less depends on how far entities move per tick relative to one
// quantisation step. Measured at the shipped defaults (a sparse world, where
// a view spans a lot of ground and a step is coarse), not at a contrived
// density where nearly every entity crosses a step every tick.
func TestDeltaIsSmallerThanSnapshot(t *testing.T) {
	const size = 65536
	w := sim.NewWorld(200_000, size, size, 11)
	g := grid.New(size, size, 256)
	g.Rebuild(w.PosX, w.PosY)
	v := NewView(size/2, size/2, 640, 360)

	snapshot := len(v.BuildDelta(w, g, true))

	w.Step(1.0 / 30)
	g.Rebuild(w.PosX, w.PosY)
	delta := len(v.BuildDelta(w, g, false))

	if delta >= snapshot {
		t.Fatalf("delta (%d bytes) is not smaller than snapshot (%d bytes)", delta, snapshot)
	}
	t.Logf("snapshot %d bytes, delta %d bytes (%.0f%%)",
		snapshot, delta, float64(delta)/float64(snapshot)*100)
}

// A world that does not move must cost nothing after the snapshot. This is the
// strictest form of the delta guarantee.
func TestUnchangedWorldCostsAlmostNothing(t *testing.T) {
	w, g := newTestWorld(t, 10_000, 4096)
	v := NewView(2048, 2048, 320, 180)

	v.BuildDelta(w, g, true)
	// No Step: the world is frozen.
	second := v.BuildDelta(w, g, false)

	// Only the header plus an empty removal block should remain.
	const headerAndRemovals = 1 + 8 + 2 + 2 + 2 + 2
	if len(second) != headerAndRemovals {
		t.Fatalf("frozen world cost %d bytes, want %d", len(second), headerAndRemovals)
	}
}

// Bandwidth must track view size, not world population — the whole point of
// interest management.
func TestBandwidthScalesWithViewNotPopulation(t *testing.T) {
	const size = 8192
	var costs []int

	for _, n := range []int{50_000, 200_000} {
		w := sim.NewWorld(n, size, size, 5)
		g := grid.New(size, size, 128)
		g.Rebuild(w.PosX, w.PosY)

		// Hold the *expected entity count* constant: view area scales with the
		// square of the half-extent, so to keep density-times-area fixed the
		// extents shrink by the square root of the population ratio. Getting
		// this wrong (scaling linearly) made an earlier version of this test
		// fail for arithmetic reasons rather than real ones.
		scale := float32(math.Sqrt(50_000 / float64(n)))
		v := NewView(size/2, size/2, 320*scale, 180*scale)
		costs = append(costs, len(v.BuildDelta(w, g, true)))
	}

	ratio := float64(costs[1]) / float64(costs[0])
	if ratio < 0.5 || ratio > 2.0 {
		t.Fatalf("cost moved %.2fx (%d then %d) when population grew 4x at matched "+
			"view density; interest management should keep this flat",
			ratio, costs[0], costs[1])
	}
}

// Entities that leave the view must be announced, or clients would render
// stale ghosts for ever.
func TestEntitiesLeavingViewAreRemoved(t *testing.T) {
	w, g := newTestWorld(t, 20_000, 4096)
	v := NewView(1000, 1000, 300, 300)
	v.BuildDelta(w, g, true)
	firstSeen := v.LastVisible

	// Jump the camera far away; nearly everything known should be dropped.
	v.Move(2000, 2000, w.Width, w.Height)
	v.BuildDelta(w, g, false)

	if v.LastRemoved == 0 {
		t.Fatal("no removals after moving the view away")
	}
	if v.LastRemoved < firstSeen/2 {
		t.Fatalf("only %d of %d entities removed after a large jump", v.LastRemoved, firstSeen)
	}
}

func TestViewMoveWraps(t *testing.T) {
	v := NewView(10, 10, 100, 100)
	v.Move(-50, -50, 1000, 1000)
	if v.CentreX < 0 || v.CentreX >= 1000 || v.CentreY < 0 || v.CentreY >= 1000 {
		t.Fatalf("view escaped world bounds: (%f, %f)", v.CentreX, v.CentreY)
	}
}

// Steady-state serialisation must not allocate, or GC pressure would grow with
// client count.
func TestBuildDeltaDoesNotAllocateInSteadyState(t *testing.T) {
	w, g := newTestWorld(t, 50_000, 8192)
	v := NewView(4096, 4096, 320, 180)
	v.BuildDelta(w, g, true)

	// Warm every internal buffer first.
	for i := 0; i < 20; i++ {
		w.Step(1.0 / 30)
		g.Rebuild(w.PosX, w.PosY)
		v.BuildDelta(w, g, false)
	}

	allocs := testing.AllocsPerRun(50, func() {
		v.BuildDelta(w, g, false)
	})
	// The map of known entities may still rehash occasionally; a small budget
	// catches real regressions without being brittle.
	if allocs > 8 {
		t.Fatalf("BuildDelta allocated %.1f times per call in steady state", allocs)
	}
}

func BenchmarkBuildDelta(b *testing.B) {
	const size = 65536
	w := sim.NewWorld(1_000_000, size, size, 1)
	g := grid.New(size, size, 256)
	g.Rebuild(w.PosX, w.PosY)
	v := NewView(size/2, size/2, 640, 360)
	v.BuildDelta(w, g, true)

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		v.BuildDelta(w, g, false)
	}
	b.ReportMetric(float64(v.LastBytes), "bytes/tick")
	b.ReportMetric(float64(v.LastVisible), "visible")
}
