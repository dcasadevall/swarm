package wire

import (
	"encoding/binary"
	"math"
	"testing"
)

const viewW, viewH = 640, 360

func TestQuantiseRoundTripWithinOneStep(t *testing.T) {
	step := float32(viewW) / math.MaxUint16
	for v := float32(0); v <= viewW; v += 0.37 {
		got := DequantisePos(quantise(v, viewW), viewW)
		if diff := float32(math.Abs(float64(got - v))); diff > step {
			t.Fatalf("round trip of %f gave %f (error %f > step %f)", v, got, diff, step)
		}
	}
}

// At a 640-unit view, 16 bits must be far finer than a pixel — otherwise the
// quantisation would be visible and the byte savings would not be free.
func TestQuantisePrecisionIsSubPixel(t *testing.T) {
	step := float32(viewW) / math.MaxUint16
	if step > 0.05 {
		t.Fatalf("quantisation step %f units is too coarse", step)
	}
}

func TestWriteFullEmitsFixedSize(t *testing.T) {
	w := NewWriter(256)
	w.BeginMessage(MsgSnapshot, 1, viewW, viewH)
	header := len(w.Bytes())

	w.WriteFull(EntityState{ID: 7, X: 10, Y: 20, VX: 1, VY: -1, Kind: 2}, viewW, viewH)

	// id(4) + mask(1) + x(2) + y(2) + vx(1) + vy(1) + kind(1)
	if got := len(w.Bytes()) - header; got != 12 {
		t.Fatalf("full entity = %d bytes, want 12", got)
	}
}

// The core delta property: an entity that did not move measurably costs zero.
func TestWriteDeltaSkipsUnchanged(t *testing.T) {
	w := NewWriter(256)
	w.BeginMessage(MsgDelta, 1, viewW, viewH)
	before := len(w.Bytes())

	state := EntityState{ID: 3, X: 100, Y: 100, VX: 5, VY: 5, Kind: 1}
	if w.WriteDelta(state, state, viewW, viewH) {
		t.Fatal("WriteDelta reported a write for an identical state")
	}
	if len(w.Bytes()) != before {
		t.Fatalf("unchanged entity wrote %d bytes, want 0", len(w.Bytes())-before)
	}
}

// Sub-quantisation movement must also cost nothing, or the wire would carry
// noise at a precision no one can see.
func TestWriteDeltaSkipsSubQuantumMovement(t *testing.T) {
	w := NewWriter(256)
	w.BeginMessage(MsgDelta, 1, viewW, viewH)
	before := len(w.Bytes())

	prev := EntityState{ID: 3, X: 100, Y: 100, VX: 5, VY: 5, Kind: 1}
	next := prev
	next.X += 0.0001

	if w.WriteDelta(next, prev, viewW, viewH) {
		t.Fatal("sub-quantum movement was written")
	}
	if len(w.Bytes()) != before {
		t.Fatal("sub-quantum movement consumed bytes")
	}
}

func TestWriteDeltaPositionOnlyIsCompact(t *testing.T) {
	w := NewWriter(256)
	w.BeginMessage(MsgDelta, 1, viewW, viewH)
	header := len(w.Bytes())

	prev := EntityState{ID: 3, X: 100, Y: 100, VX: 5, VY: 5, Kind: 1}
	next := prev
	next.X += 20 // big enough to change the quantised value, velocity unchanged

	if !w.WriteDelta(next, prev, viewW, viewH) {
		t.Fatal("moved entity was not written")
	}
	// id(4) + mask(1) + x(2) + y(2)
	if got := len(w.Bytes()) - header; got != 9 {
		t.Fatalf("position-only delta = %d bytes, want 9", got)
	}
}

func TestHeaderRoundTrip(t *testing.T) {
	w := NewWriter(256)
	w.BeginMessage(MsgSnapshot, 0xDEAD, viewW, viewH)
	w.PatchCount(1234)

	b := w.Bytes()
	if b[0] != MsgSnapshot {
		t.Fatalf("type = %d, want %d", b[0], MsgSnapshot)
	}
	if tick := binary.LittleEndian.Uint64(b[1:]); tick != 0xDEAD {
		t.Fatalf("tick = %d, want 0xDEAD", tick)
	}
	if n := binary.LittleEndian.Uint16(b[countOffset:]); n != 1234 {
		t.Fatalf("count = %d, want 1234", n)
	}
}

func TestWriteRemovals(t *testing.T) {
	w := NewWriter(256)
	w.BeginMessage(MsgDelta, 1, viewW, viewH)
	before := len(w.Bytes())
	w.WriteRemovals([]uint32{1, 2, 3})

	// count(2) + 3 ids(4 each)
	if got := len(w.Bytes()) - before; got != 14 {
		t.Fatalf("3 removals = %d bytes, want 14", got)
	}
}
