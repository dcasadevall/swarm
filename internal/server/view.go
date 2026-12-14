package server

import (
	"github.com/dcasadevall/swarm/internal/grid"
	"github.com/dcasadevall/swarm/internal/sim"
	"github.com/dcasadevall/swarm/internal/wire"
)

// View is one client's window into the world: where it is looking, what it has
// already been told, and the scratch space to work that out again next tick.
//
// Everything here is per-client and touched by exactly one goroutine, so none
// of it needs a lock.
type View struct {
	CentreX, CentreY float32
	HalfW, HalfH     float32

	// known is what this client currently believes, keyed by entity id. It is
	// the baseline every delta is computed against.
	known map[uint32]wire.EntityState

	// Scratch buffers, reused every tick to keep the steady state allocation
	// free.
	candidates []int32
	seen       map[uint32]struct{}
	removed    []uint32
	writer     *wire.Writer

	// Stats for the HUD.
	LastVisible int
	LastBytes   int
	LastRemoved int
}

// NewView creates a view centred on (x, y) with the given half-extents.
func NewView(x, y, halfW, halfH float32) *View {
	return &View{
		CentreX:    x,
		CentreY:    y,
		HalfW:      halfW,
		HalfH:      halfH,
		known:      make(map[uint32]wire.EntityState, 2048),
		candidates: make([]int32, 0, 4096),
		seen:       make(map[uint32]struct{}, 2048),
		removed:    make([]uint32, 0, 512),
		writer:     wire.NewWriter(64 * 1024),
	}
}

// ViewW and ViewH are the full extents of the window.
func (v *View) ViewW() float32 { return v.HalfW * 2 }
func (v *View) ViewH() float32 { return v.HalfH * 2 }

// toViewSpace converts a world position to coordinates relative to the view's
// top-left corner, wrapping across the world seam so a client near an edge
// sees a continuous field rather than a cut.
func (v *View) toViewSpace(x, y, worldW, worldH float32) (float32, float32) {
	dx := x - (v.CentreX - v.HalfW)
	dy := y - (v.CentreY - v.HalfH)
	if dx < 0 {
		dx += worldW
	} else if dx > worldW {
		dx -= worldW
	}
	if dy < 0 {
		dy += worldH
	} else if dy > worldH {
		dy -= worldH
	}
	return dx, dy
}

// BuildDelta produces the next message for this client.
//
// The cost of this call is proportional to the number of entities *in view*,
// not to the size of the world: the grid query touches only the overlapping
// cells. That is the property the whole demo exists to show.
func (v *View) BuildDelta(w *sim.World, g *grid.Grid, full bool) []byte {
	v.candidates = g.QueryRect(w.PosX, w.PosY, v.CentreX, v.CentreY, v.HalfW, v.HalfH, v.candidates)

	msgType := wire.MsgDelta
	if full {
		msgType = wire.MsgSnapshot
		clear(v.known)
	}

	v.writer.Reset()
	v.writer.BeginMessage(msgType, w.Tick, v.ViewW(), v.ViewH())

	clear(v.seen)
	written := 0

	for _, id := range v.candidates {
		vx, vy := v.toViewSpace(w.PosX[id], w.PosY[id], w.Width, w.Height)
		state := wire.EntityState{
			ID:   uint32(id),
			X:    vx,
			Y:    vy,
			VX:   w.VelX[id],
			VY:   w.VelY[id],
			Kind: uint8(w.Kind[id]),
		}
		v.seen[state.ID] = struct{}{}

		prev, isKnown := v.known[state.ID]
		switch {
		case full || !isKnown:
			// New to this client: it has no baseline, so send everything.
			v.writer.WriteFull(state, v.ViewW(), v.ViewH())
			v.known[state.ID] = state
			written++
		default:
			if v.writer.WriteDelta(state, prev, v.ViewW(), v.ViewH()) {
				v.known[state.ID] = state
				written++
			}
			// Unchanged at wire precision: nothing sent, baseline untouched.
		}
	}

	// Anything previously known but no longer in view has to be dropped, or
	// the client would render stale entities for ever.
	v.removed = v.removed[:0]
	for id := range v.known {
		if _, still := v.seen[id]; !still {
			v.removed = append(v.removed, id)
		}
	}
	for _, id := range v.removed {
		delete(v.known, id)
	}

	v.writer.PatchCount(written)
	v.writer.WriteRemovals(v.removed)

	out := v.writer.Bytes()
	v.LastVisible = len(v.candidates)
	v.LastBytes = len(out)
	v.LastRemoved = len(v.removed)
	return out
}

// Move repositions the view, wrapping at the world bounds.
func (v *View) Move(dx, dy, worldW, worldH float32) {
	v.CentreX += dx
	v.CentreY += dy
	if v.CentreX < 0 {
		v.CentreX += worldW
	} else if v.CentreX >= worldW {
		v.CentreX -= worldW
	}
	if v.CentreY < 0 {
		v.CentreY += worldH
	} else if v.CentreY >= worldH {
		v.CentreY -= worldH
	}
}
