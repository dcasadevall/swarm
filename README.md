# swarm

**A million entities simulated. A few hundred on the wire.**

A small Go server that simulates one million moving entities at a fixed 30 Hz tick
and streams a personalised, delta-encoded view to every connected browser. Open
the page and you are looking at a live slice of a world far too large to send.

```
simulated      1,000,000
in your view         227
ratio            1 : 4,405
your bandwidth  70.8 KB/s
sim + grid         6.6 ms      (20% of the 33 ms tick budget)
```

![swarm running with one million entities](docs/swarm.jpg)

---

## The point

Simulating a million entities is mostly a question of memory layout and cores.
The interesting problem is the other one:

> Which few hundred of them does *this* client need to hear about, this tick,
> without touching the other 999,700?

Sending everything to everyone is quadratic and dies early. **swarm** keeps each
client's cost proportional to what it can actually see, so bandwidth stays flat
as the world grows. Three mechanisms compound:

| | Mechanism | Effect |
|---|---|---|
| 1 | **Interest management** — a uniform grid, rebuilt every tick | decides *who* is sent at all |
| 2 | **Quantisation** — positions to 16-bit fixed point in view space | 4 bytes instead of 8, sub-pixel precision |
| 3 | **Delta encoding** — per-entity field mask | unchanged entities cost *zero* bytes |

An entity entering view costs 12 bytes. One that merely moved costs 9. One that
did not move measurably costs nothing.

## Measured

Apple M4 Max (16 cores), Go 1.26, `go test -bench`. Reproduce with `make bench`.

| Benchmark | Result |
|---|---|
| Simulate 1M entities, one tick | **1.04 ms** · 958M entities/sec · 0 allocs |
| Simulate 4M entities, one tick | 4.28 ms · 936M entities/sec · 0 allocs |
| Rebuild the spatial grid, 1M entities | 2.61 ms · 0 allocs |
| Query one client's view out of 1M | **16.9 µs** · 0 allocs |
| Build one client's delta message | **12.8 µs** · 0 allocs |

At 30 Hz the tick budget is 33 ms. Simulation plus grid rebuild is about 3.7 ms
of it, so the remaining ~88% is headroom for clients.

The zero-allocation figures matter more than the timings: steady-state
serialisation never touches the heap, so GC pressure does not grow with client
count.

## Honest numbers

Some claims in this space do not survive contact with arithmetic, so:

- **A million entities are simulated, not replicated.** No client receives a
  million entities, and no client should want to. The headline ratio (1:4,405)
  *is* the result.
- **Density decides bandwidth, not population.** A million entities in a tiny
  world put thousands in every view and the numbers get much worse. The default
  world is 65,536 units square — about 65 units between neighbours — which is a
  plausible density for a shard of a large world.
- **Delta encoding saves less when things move fast.** At the default density a
  delta runs ~89% of a snapshot, because most visible entities do cross a
  quantisation step each tick. The saving is large only for slow or idle
  entities; `TestUnchangedWorldCostsAlmostNothing` pins the ideal case at 17
  bytes for a frozen world.
- Benchmarks are single-machine, in-process, and exclude the network.

## Run it

```bash
go run ./cmd/swarmd              # http://localhost:8080
go run ./cmd/swarmd -entities 4000000 -tick 20
```

Drag or `WASD` to fly the camera. `T` toggles trails.

| Flag | Default | |
|---|---|---|
| `-entities` | `1000000` | population |
| `-tick` | `30` | simulation ticks per second |
| `-addr` | `:8080` | listen address |

## How it fits together

```
          ┌──────────────── one goroutine ────────────────┐
tick ───► │  world.Step(dt)      structure-of-arrays,     │
          │                      sharded across cores     │
          │  grid.Rebuild()      counting sort, CSR       │
          └───────────────────────┬───────────────────────┘
                                  │ read lock
        ┌─────────────────────────┼─────────────────────────┐
        ▼                         ▼                         ▼
   ┌─────────┐              ┌─────────┐              ┌─────────┐
   │ client  │              │ client  │              │ client  │   one goroutine each
   │ query   │              │ query   │              │ query   │   grid.QueryRect
   │ delta   │              │ delta   │              │ delta   │   vs. known state
   └────┬────┘              └────┬────┘              └────┬────┘
        ▼                        ▼                        ▼
    ~70 KB/s                 ~70 KB/s                 ~70 KB/s
```

The tick loop never blocks on a client. Each client has a one-slot wake channel:
if it is still busy sending the previous tick, the poke is dropped. Every message
carries current absolute state, so a client that misses a tick catches up on the
next one instead of replaying a backlog.

### Layout

| Package | What it does |
|---|---|
| `internal/sim` | the world: parallel float32 arrays, sharded fixed-tick integration |
| `internal/grid` | uniform bucket grid, counting-sorted into CSR, wrapping queries |
| `internal/wire` | binary protocol: quantisation, field masks, delta encoding |
| `internal/server` | per-client views, WebSocket fan-out, tick loop |
| `cmd/swarmd` | the binary, with the web client embedded |

### Choices worth explaining

**Structure of arrays.** At a million entities this is the difference between a
demo and a slideshow: each system sweeps contiguous `float32` arrays, so a cache
line carries 16 useful values instead of one entity's unrelated fields.

**Rebuild the grid rather than update it.** Everything moves every tick, so an
incrementally maintained tree spends its life rebalancing. Two linear passes —
count, then scatter — with no pointer chasing and no allocation after the first
tick.

**A toroidal world.** Positions wrap rather than clamp, which keeps density
uniform. Clamping would crowd entities at the walls and quietly flatter the
interest-management numbers.

**Approximate sine.** The movement systems steer with a Bhaskara approximation
(~0.002 error). The exact value does not matter for steering; at a million
entities per tick `math.Sin` dominates the profile.

## Tests

```bash
go test ./...
make bench
```

The suite is written against the claims above rather than the implementation.
The two that earn their keep:

- `TestQueryRectMatchesBruteForce` checks the grid query against the naive
  O(n) answer, including all four wrap cases. It caught a real bug: `int()`
  truncates toward zero, so a view reaching to `-1.17` cells started at cell
  `-1` instead of `-2` and silently dropped a wrapped column — entities
  vanishing for clients near the world seam, invisible in a demo.
- `TestBandwidthScalesWithViewNotPopulation` asserts the headline property
  directly: grow the population, hold view density, and the cost must not move.

## Licence

MIT © Daniel Casadevall Pino

Part of the work at [concurrent-minds.dev](https://concurrent-minds.dev) —
real-time systems and AI generation pipelines.
