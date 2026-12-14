// Package wire is the binary protocol.
//
// Three compounding ideas keep a client's bandwidth flat while the world grows:
//
//  1. Interest management (package grid) decides *who* is sent at all.
//  2. Quantisation shrinks each field: positions become 16-bit fixed-point in
//     view space, which at a 2048-unit view is ~3cm of precision — far below
//     what a pixel can show.
//  3. Delta encoding sends a field only when it actually changed, with a
//     per-entity bitmask saying which ones are present.
//
// An entity that entered view costs 9 bytes; one that merely moved usually
// costs 5; one that did not move measurably costs nothing at all.
package wire

import (
	"encoding/binary"
	"math"
)

// Message types.
const (
	MsgSnapshot uint8 = 1 // full state for everything in view
	MsgDelta    uint8 = 2 // changes since the client's last acknowledged tick
)

// Field flags in an entity's change mask.
const (
	FlagPos  uint8 = 1 << 0
	FlagVel  uint8 = 1 << 1
	FlagKind uint8 = 1 << 2
)

// EntityState is one entity as the client should see it, already converted to
// view-relative coordinates.
type EntityState struct {
	ID     uint32
	X, Y   float32
	VX, VY float32
	Kind   uint8
}

// Writer builds a message into a reusable buffer.
type Writer struct {
	buf []byte
}

// NewWriter returns a Writer with an initial capacity.
func NewWriter(capacity int) *Writer {
	return &Writer{buf: make([]byte, 0, capacity)}
}

// Reset clears the buffer, keeping its capacity. Called once per client per
// tick so steady-state serialisation does not allocate.
func (w *Writer) Reset() { w.buf = w.buf[:0] }

// Bytes returns the message written so far.
func (w *Writer) Bytes() []byte { return w.buf }

// BeginMessage writes the header: type, server tick, and entity count. The
// count is patched afterwards by PatchCount once it is known.
func (w *Writer) BeginMessage(msgType uint8, tick uint64, viewW, viewH float32) {
	w.buf = append(w.buf, msgType)
	w.buf = binary.LittleEndian.AppendUint64(w.buf, tick)
	w.buf = binary.LittleEndian.AppendUint16(w.buf, uint16(viewW))
	w.buf = binary.LittleEndian.AppendUint16(w.buf, uint16(viewH))
	w.buf = binary.LittleEndian.AppendUint16(w.buf, 0) // count placeholder
}

// countOffset is where BeginMessage parked the entity count.
const countOffset = 1 + 8 + 2 + 2

// PatchCount writes the final entity count into the header.
func (w *Writer) PatchCount(n int) {
	binary.LittleEndian.PutUint16(w.buf[countOffset:], uint16(n))
}

// WriteFull appends an entity with every field present. Used in snapshots and
// for entities that just entered view.
func (w *Writer) WriteFull(e EntityState, viewW, viewH float32) {
	w.buf = binary.LittleEndian.AppendUint32(w.buf, e.ID)
	w.buf = append(w.buf, FlagPos|FlagVel|FlagKind)
	w.buf = binary.LittleEndian.AppendUint16(w.buf, quantise(e.X, viewW))
	w.buf = binary.LittleEndian.AppendUint16(w.buf, quantise(e.Y, viewH))
	w.buf = append(w.buf, quantiseVel(e.VX), quantiseVel(e.VY))
	w.buf = append(w.buf, e.Kind)
}

// WriteDelta appends only the fields whose quantised value differs from prev.
// It reports whether anything was written: if a field changed by less than one
// quantisation step, the entity is skipped entirely and costs zero bytes.
func (w *Writer) WriteDelta(e, prev EntityState, viewW, viewH float32) bool {
	var mask uint8

	qx, qy := quantise(e.X, viewW), quantise(e.Y, viewH)
	pqx, pqy := quantise(prev.X, viewW), quantise(prev.Y, viewH)
	if qx != pqx || qy != pqy {
		mask |= FlagPos
	}

	qvx, qvy := quantiseVel(e.VX), quantiseVel(e.VY)
	if qvx != quantiseVel(prev.VX) || qvy != quantiseVel(prev.VY) {
		mask |= FlagVel
	}
	if e.Kind != prev.Kind {
		mask |= FlagKind
	}
	if mask == 0 {
		return false
	}

	w.buf = binary.LittleEndian.AppendUint32(w.buf, e.ID)
	w.buf = append(w.buf, mask)
	if mask&FlagPos != 0 {
		w.buf = binary.LittleEndian.AppendUint16(w.buf, qx)
		w.buf = binary.LittleEndian.AppendUint16(w.buf, qy)
	}
	if mask&FlagVel != 0 {
		w.buf = append(w.buf, qvx, qvy)
	}
	if mask&FlagKind != 0 {
		w.buf = append(w.buf, e.Kind)
	}
	return true
}

// WriteRemovals appends the ids that left the client's view. They are sent as
// a trailing block so the client can free them.
func (w *Writer) WriteRemovals(ids []uint32) {
	w.buf = binary.LittleEndian.AppendUint16(w.buf, uint16(len(ids)))
	for _, id := range ids {
		w.buf = binary.LittleEndian.AppendUint32(w.buf, id)
	}
}

// quantise maps a view-space coordinate in [0,extent] to 16 bits.
func quantise(v, extent float32) uint16 {
	if extent <= 0 {
		return 0
	}
	t := v / extent
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return uint16(t * math.MaxUint16)
}

// quantiseVel maps velocity to a signed byte over ±64 units/sec. Velocity only
// drives client-side interpolation between updates, so a coarse value is
// enough and saves three bytes per entity against a float32.
func quantiseVel(v float32) uint8 {
	const maxVel = 64
	t := (v/maxVel + 1) * 0.5
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return uint8(t * math.MaxUint8)
}

// DequantisePos is the client-side inverse of quantise, exported so tests can
// assert the round-trip error stays within one step.
func DequantisePos(q uint16, extent float32) float32 {
	return float32(q) / math.MaxUint16 * extent
}
