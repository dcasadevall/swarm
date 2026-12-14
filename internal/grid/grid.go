// Package grid provides the interest-management structure.
//
// This is the part that matters. Simulating a million entities is mostly a
// question of cache layout and cores. Deciding *which few hundred* of them a
// given client should hear about, every tick, without touching the other
// 999,700, is the actual networking problem — and it is what keeps bandwidth
// per client flat as the world grows.
//
// The structure is a uniform bucket grid rebuilt from scratch each tick. For a
// population that moves every tick this beats an incrementally-updated tree:
// the rebuild is two linear passes with no pointer chasing, no rebalancing and
// no allocation after the first tick.
package grid

import "math"

// Grid buckets entity indices by cell using a counting sort.
//
// cellStart has len(cells)+1 entries; the indices for cell c live in
// entities[cellStart[c]:cellStart[c+1]]. That is the CSR layout — one
// allocation for the offsets, one for the payload, and every query is a
// contiguous read.
type Grid struct {
	CellSize      float32
	Cols, Rows    int
	width, height float32

	cellStart []int32
	entities  []int32
	counts    []int32
}

// New builds a grid covering w x h with square cells of cellSize.
func New(w, h, cellSize float32) *Grid {
	cols := max(int(w/cellSize), 1)
	rows := max(int(h/cellSize), 1)
	return &Grid{
		CellSize:  cellSize,
		Cols:      cols,
		Rows:      rows,
		width:     w,
		height:    h,
		cellStart: make([]int32, cols*rows+1),
		counts:    make([]int32, cols*rows),
	}
}

// CellOf returns the cell index containing (x, y).
//
// Indices wrap rather than clamp, matching the toroidal world. Clamping here
// was a real bug: QueryRect wraps its cell range, so a clamping CellOf put
// entities near the high edge in a cell the wrapped query never visited, and
// they silently vanished from clients standing near the seam.
func (g *Grid) CellOf(x, y float32) int {
	cx := wrapIndex(floorDiv(x, g.CellSize), g.Cols)
	cy := wrapIndex(floorDiv(y, g.CellSize), g.Rows)
	return cy*g.Cols + cx
}

// Rebuild refills the grid from the given positions.
//
// Two passes, both linear: count per cell, prefix-sum into offsets, then
// scatter. Allocation happens only if the population grew.
func (g *Grid) Rebuild(posX, posY []float32) {
	n := len(posX)
	if cap(g.entities) < n {
		g.entities = make([]int32, n)
	}
	g.entities = g.entities[:n]

	for i := range g.counts {
		g.counts[i] = 0
	}
	for i := 0; i < n; i++ {
		g.counts[g.CellOf(posX[i], posY[i])]++
	}

	var running int32
	for c, cnt := range g.counts {
		g.cellStart[c] = running
		running += cnt
	}
	g.cellStart[len(g.counts)] = running

	// cursor reuses counts as the per-cell write head, avoiding a third array.
	cursor := g.counts
	copy(cursor, g.cellStart[:len(cursor)])
	for i := 0; i < n; i++ {
		c := g.CellOf(posX[i], posY[i])
		g.entities[cursor[c]] = int32(i)
		cursor[c]++
	}
}

// CellEntities returns the entity indices in cell c. The slice aliases internal
// storage and is only valid until the next Rebuild.
func (g *Grid) CellEntities(c int) []int32 {
	return g.entities[g.cellStart[c]:g.cellStart[c+1]]
}

// QueryRect appends every entity index within the axis-aligned rectangle
// centred on (cx, cy) with the given half-extents.
//
// The rectangle wraps at the world edges, matching the toroidal simulation, so
// a client near a border still sees neighbours across the seam instead of a
// suspiciously empty half-screen.
func (g *Grid) QueryRect(posX, posY []float32, cx, cy, halfW, halfH float32, out []int32) []int32 {
	out = out[:0]

	// floorDiv, not a plain int() conversion: Go truncates toward zero, so a
	// rectangle reaching to -1.17 cells would start at cell -1 instead of -2
	// and silently drop the wrapped column. That cost a real bug — entities
	// just across the seam disappeared for clients near the world edge.
	minCX := floorDiv(cx-halfW, g.CellSize)
	maxCX := floorDiv(cx+halfW, g.CellSize)
	minCY := floorDiv(cy-halfH, g.CellSize)
	maxCY := floorDiv(cy+halfH, g.CellSize)

	for gy := minCY; gy <= maxCY; gy++ {
		wy := wrapIndex(gy, g.Rows)
		for gx := minCX; gx <= maxCX; gx++ {
			wx := wrapIndex(gx, g.Cols)
			for _, id := range g.CellEntities(wy*g.Cols + wx) {
				// Cells on the boundary are only partly inside the rectangle,
				// so re-test each candidate against the real extents.
				if withinWrapped(posX[id], cx, halfW, g.width) &&
					withinWrapped(posY[id], cy, halfH, g.height) {
					out = append(out, id)
				}
			}
		}
	}
	return out
}

// withinWrapped reports whether v is within half of centre on a circular axis
// of the given size.
func withinWrapped(v, centre, half, size float32) bool {
	d := v - centre
	if d > size/2 {
		d -= size
	} else if d < -size/2 {
		d += size
	}
	if d < 0 {
		d = -d
	}
	return d <= half
}

// floorDiv divides and rounds toward negative infinity.
func floorDiv(v, size float32) int {
	return int(math.Floor(float64(v / size)))
}

func wrapIndex(i, n int) int {
	i %= n
	if i < 0 {
		i += n
	}
	return i
}
