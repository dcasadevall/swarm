package sim

import (
	"math"
	"testing"
)

func TestNewWorldPopulatesInBounds(t *testing.T) {
	w := NewWorld(10_000, 4096, 4096, 42)
	if w.Len() != 10_000 {
		t.Fatalf("Len() = %d, want 10000", w.Len())
	}
	for i := 0; i < w.Len(); i++ {
		if w.PosX[i] < 0 || w.PosX[i] >= w.Width || w.PosY[i] < 0 || w.PosY[i] >= w.Height {
			t.Fatalf("entity %d out of bounds at (%f, %f)", i, w.PosX[i], w.PosY[i])
		}
	}
}

// Entities must stay inside the world for ever; a leak here would corrupt the
// grid, which indexes by position.
func TestStepKeepsEntitiesInBounds(t *testing.T) {
	w := NewWorld(5_000, 2048, 2048, 7)
	for tick := 0; tick < 600; tick++ {
		w.Step(1.0 / 30)
	}
	for i := 0; i < w.Len(); i++ {
		if w.PosX[i] < 0 || w.PosX[i] >= w.Width || w.PosY[i] < 0 || w.PosY[i] >= w.Height {
			t.Fatalf("entity %d escaped to (%f, %f) after 600 ticks", i, w.PosX[i], w.PosY[i])
		}
		if math.IsNaN(float64(w.PosX[i])) || math.IsNaN(float64(w.PosY[i])) {
			t.Fatalf("entity %d went NaN", i)
		}
	}
}

func TestStepAdvancesTick(t *testing.T) {
	w := NewWorld(100, 512, 512, 1)
	for i := 0; i < 5; i++ {
		w.Step(1.0 / 30)
	}
	if w.Tick != 5 {
		t.Fatalf("Tick = %d, want 5", w.Tick)
	}
}

// Entities must actually move, or the benchmarks below would be measuring an
// empty loop.
func TestStepMovesEntities(t *testing.T) {
	w := NewWorld(1_000, 2048, 2048, 3)
	before := make([]float32, len(w.PosX))
	copy(before, w.PosX)

	for i := 0; i < 10; i++ {
		w.Step(1.0 / 30)
	}

	moved := 0
	for i := range before {
		if before[i] != w.PosX[i] {
			moved++
		}
	}
	if moved < len(before)/2 {
		t.Fatalf("only %d of %d entities moved", moved, len(before))
	}
}

func TestFastSinApproximatesSin(t *testing.T) {
	for x := float32(-10); x < 10; x += 0.05 {
		got := float64(fastSin(x))
		want := math.Sin(float64(x))
		if math.Abs(got-want) > 0.01 {
			t.Fatalf("fastSin(%f) = %f, want ~%f", x, got, want)
		}
	}
}

func benchmarkStep(b *testing.B, n int) {
	w := NewWorld(n, 8192, 8192, 1)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		w.Step(1.0 / 30)
	}
	// entities/sec is the figure the README quotes.
	b.ReportMetric(float64(n)*float64(b.N)/b.Elapsed().Seconds(), "entities/sec")
}

func BenchmarkStep100k(b *testing.B) { benchmarkStep(b, 100_000) }
func BenchmarkStep1M(b *testing.B)   { benchmarkStep(b, 1_000_000) }
func BenchmarkStep4M(b *testing.B)   { benchmarkStep(b, 4_000_000) }
