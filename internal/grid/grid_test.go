package grid

import (
	"math/rand"
	"testing"
)

func buildWorld(n int, w, h float32, seed int64) ([]float32, []float32) {
	rng := rand.New(rand.NewSource(seed))
	px := make([]float32, n)
	py := make([]float32, n)
	for i := 0; i < n; i++ {
		px[i] = rng.Float32() * w
		py[i] = rng.Float32() * h
	}
	return px, py
}

// Every entity must land in exactly one cell: the counting sort is the
// foundation of every query.
func TestRebuildPlacesEveryEntityOnce(t *testing.T) {
	px, py := buildWorld(50_000, 4096, 4096, 1)
	g := New(4096, 4096, 128)
	g.Rebuild(px, py)

	seen := make(map[int32]int)
	for c := 0; c < g.Cols*g.Rows; c++ {
		for _, id := range g.CellEntities(c) {
			seen[id]++
		}
	}
	if len(seen) != len(px) {
		t.Fatalf("grid holds %d entities, want %d", len(seen), len(px))
	}
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("entity %d appears %d times", id, count)
		}
	}
}

func TestRebuildIsIdempotent(t *testing.T) {
	px, py := buildWorld(10_000, 2048, 2048, 2)
	g := New(2048, 2048, 64)
	g.Rebuild(px, py)
	first := len(g.QueryRect(px, py, 1024, 1024, 200, 200, nil))
	g.Rebuild(px, py)
	second := len(g.QueryRect(px, py, 1024, 1024, 200, 200, nil))
	if first != second {
		t.Fatalf("query after second rebuild = %d, want %d", second, first)
	}
}

// The query is an optimisation, so it must agree exactly with the brute-force
// answer. This is the test that makes the bandwidth claim trustworthy.
func TestQueryRectMatchesBruteForce(t *testing.T) {
	const w, h = 4096, 4096
	px, py := buildWorld(20_000, w, h, 3)
	g := New(w, h, 128)
	g.Rebuild(px, py)

	cases := []struct{ cx, cy, halfW, halfH float32 }{
		{2048, 2048, 300, 200}, // interior
		{100, 100, 250, 250},   // wraps low on both axes
		{4000, 4000, 300, 300}, // wraps high on both axes
		{2048, 50, 150, 400},   // wraps on one axis only
	}

	for _, tc := range cases {
		got := g.QueryRect(px, py, tc.cx, tc.cy, tc.halfW, tc.halfH, nil)
		gotSet := make(map[int32]bool, len(got))
		for _, id := range got {
			gotSet[id] = true
		}

		want := 0
		for i := range px {
			if withinWrapped(px[i], tc.cx, tc.halfW, w) &&
				withinWrapped(py[i], tc.cy, tc.halfH, h) {
				want++
				if !gotSet[int32(i)] {
					t.Fatalf("centre (%v,%v): entity %d missing from query",
						tc.cx, tc.cy, i)
				}
			}
		}
		if len(got) != want {
			t.Fatalf("centre (%v,%v): query returned %d, brute force %d",
				tc.cx, tc.cy, len(got), want)
		}
	}
}

// The headline property: a client's cost depends on its view, not on the size
// of the world. Growing the population 10x at fixed density must not grow the
// per-query result.
func TestQueryCostIndependentOfWorldSize(t *testing.T) {
	const density = 0.004 // entities per square unit
	const halfW, halfH = 200, 150

	var results []int
	for _, side := range []float32{2048, 8192} {
		n := int(side * side * density)
		px, py := buildWorld(n, side, side, 9)
		g := New(side, side, 128)
		g.Rebuild(px, py)
		results = append(results, len(g.QueryRect(px, py, side/2, side/2, halfW, halfH, nil)))
	}

	small, large := results[0], results[1]
	ratio := float64(large) / float64(small)
	if ratio < 0.7 || ratio > 1.4 {
		t.Fatalf("visible count changed %.2fx with a 16x larger world (%d then %d); "+
			"interest management should keep this flat", ratio, small, large)
	}
}

func BenchmarkRebuild1M(b *testing.B) {
	px, py := buildWorld(1_000_000, 8192, 8192, 1)
	g := New(8192, 8192, 128)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		g.Rebuild(px, py)
	}
}

func BenchmarkQueryRect1M(b *testing.B) {
	px, py := buildWorld(1_000_000, 8192, 8192, 1)
	g := New(8192, 8192, 128)
	g.Rebuild(px, py)
	out := make([]int32, 0, 4096)
	b.ResetTimer()
	b.ReportAllocs()
	var visible int
	for i := 0; i < b.N; i++ {
		out = g.QueryRect(px, py, 4096, 4096, 320, 180, out)
		visible = len(out)
	}
	b.ReportMetric(float64(visible), "visible")
}
