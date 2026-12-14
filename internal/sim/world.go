// Package sim holds the authoritative world: a fixed-tick simulation over a
// large population of entities.
//
// The layout is structure-of-arrays rather than a slice of structs. At a
// million entities that choice is the difference between a demo and a
// slideshow: each system sweeps one or two contiguous float32 arrays, so the
// prefetcher gets a predictable stride and a cache line carries 16 useful
// values instead of one entity's worth of unrelated fields.
package sim

import (
	"math"
	"math/rand"
	"runtime"
	"sync"
)

// EntityID indexes every parallel array in World. IDs are stable for the life
// of the world; this demo has a fixed population, so there is no free list.
type EntityID uint32

// Kind is a small behavioural class. It only steers the movement system and
// gives the client something to colour by.
type Kind uint8

const (
	KindDrifter Kind = iota // wide, slow orbits
	KindRunner              // fast, direction changes
	KindSwirl               // tight rotation about a moving centre
	kindCount
)

// World is the authoritative state. Every exported field is a parallel array
// indexed by EntityID.
type World struct {
	Width, Height float32

	PosX, PosY []float32
	VelX, VelY []float32
	Phase      []float32 // per-entity offset so same-kind entities desync
	Kind       []Kind

	Tick uint64

	workers int
	rng     *rand.Rand
}

// NewWorld creates n entities scattered across a w x h space.
func NewWorld(n int, w, h float32, seed int64) *World {
	rng := rand.New(rand.NewSource(seed))
	world := &World{
		Width:   w,
		Height:  h,
		PosX:    make([]float32, n),
		PosY:    make([]float32, n),
		VelX:    make([]float32, n),
		VelY:    make([]float32, n),
		Phase:   make([]float32, n),
		Kind:    make([]Kind, n),
		workers: runtime.GOMAXPROCS(0),
		rng:     rng,
	}

	for i := 0; i < n; i++ {
		world.PosX[i] = rng.Float32() * w
		world.PosY[i] = rng.Float32() * h
		angle := rng.Float32() * 2 * math.Pi
		kind := Kind(rng.Intn(int(kindCount)))
		speed := map[Kind]float32{
			KindDrifter: 8,
			KindRunner:  34,
			KindSwirl:   18,
		}[kind]
		world.VelX[i] = float32(math.Cos(float64(angle))) * speed
		world.VelY[i] = float32(math.Sin(float64(angle))) * speed
		world.Phase[i] = rng.Float32() * 2 * math.Pi
		world.Kind[i] = kind
	}
	return world
}

// Len reports the entity count.
func (w *World) Len() int { return len(w.PosX) }

// Step advances the simulation by dt seconds.
//
// The entity range is split across GOMAXPROCS goroutines. Entities never read
// each other's state inside a step, so the shards need no synchronisation
// beyond the WaitGroup — that independence is what makes the simulation scale
// linearly with cores.
func (w *World) Step(dt float32) {
	n := w.Len()
	if n == 0 {
		return
	}
	w.Tick++

	chunk := (n + w.workers - 1) / w.workers
	var wg sync.WaitGroup
	for start := 0; start < n; start += chunk {
		end := min(start+chunk, n)
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			w.stepRange(lo, hi, dt)
		}(start, end)
	}
	wg.Wait()
}

// stepRange integrates [lo,hi). Kept free of allocation and of calls that
// escape so it stays inlinable and cheap.
func (w *World) stepRange(lo, hi int, dt float32) {
	t := float32(w.Tick) * dt

	for i := lo; i < hi; i++ {
		switch w.Kind[i] {
		case KindDrifter:
			// Gentle curl so paths bend instead of running straight.
			w.VelX[i] += -w.VelY[i] * 0.35 * dt
			w.VelY[i] += w.VelX[i] * 0.35 * dt

		case KindRunner:
			// Periodic steer; the phase offset keeps runners from turning
			// in lockstep.
			steer := fastSin(t*0.9 + w.Phase[i])
			w.VelX[i] += -w.VelY[i] * steer * 1.6 * dt
			w.VelY[i] += w.VelX[i] * steer * 1.6 * dt

		case KindSwirl:
			w.VelX[i] += -w.VelY[i] * 1.5 * dt
			w.VelY[i] += w.VelX[i] * 1.5 * dt
		}

		w.PosX[i] += w.VelX[i] * dt
		w.PosY[i] += w.VelY[i] * dt

		// Wrap rather than clamp: a toroidal space keeps density uniform, so
		// the interest-management numbers are not skewed by crowding at walls.
		if w.PosX[i] < 0 {
			w.PosX[i] += w.Width
		} else if w.PosX[i] >= w.Width {
			w.PosX[i] -= w.Width
		}
		if w.PosY[i] < 0 {
			w.PosY[i] += w.Height
		} else if w.PosY[i] >= w.Height {
			w.PosY[i] -= w.Height
		}
	}
}

// fastSin is a Bhaskara-style sine approximation, accurate to ~0.002 over a
// full period. The movement systems use it for steering only, where the exact
// value does not matter but the cost does: at a million entities per tick,
// math.Sin dominates the profile.
func fastSin(x float32) float32 {
	const twoPi = 2 * math.Pi
	x -= twoPi * float32(int32(x/twoPi))
	if x < 0 {
		x += twoPi
	}
	neg := false
	if x > math.Pi {
		x -= math.Pi
		neg = true
	}
	y := 16 * x * (math.Pi - x) / (5*math.Pi*math.Pi - 4*x*(math.Pi-x))
	if neg {
		return -y
	}
	return y
}
