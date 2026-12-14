package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/coder/websocket"
)

// client is one connected browser.
//
// The tick loop never blocks on a client. It pokes a one-slot channel; if the
// slot is already full the client is still busy with the previous tick and the
// poke is dropped. That is the right trade for a state-synchronisation
// protocol: every message carries current absolute state, so a client that
// misses a tick catches up on the next one rather than replaying a backlog.
type client struct {
	conn   *websocket.Conn
	srv    *Server
	view   *View
	wake   chan struct{}
	inputs chan inputMsg
}

// inputMsg is what the browser sends: where the viewer is looking, and whether
// it wants a fresh snapshot.
type inputMsg struct {
	DX     float32 `json:"dx"`
	DY     float32 `json:"dy"`
	Resync bool    `json:"resync"`
	ViewW  float32 `json:"viewW"`
	ViewH  float32 `json:"viewH"`
}

func newClient(conn *websocket.Conn, srv *Server, x, y, halfW, halfH float32) *client {
	return &client{
		conn:   conn,
		srv:    srv,
		view:   NewView(x, y, halfW, halfH),
		wake:   make(chan struct{}, 1),
		inputs: make(chan inputMsg, 8),
	}
}

// notify signals that a new tick is ready. Never blocks.
func (c *client) notify() {
	select {
	case c.wake <- struct{}{}:
	default: // still sending the previous tick; skip this one
	}
}

// serve runs the per-client read and write loops until the context ends.
func (c *client) serve(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go c.readLoop(ctx, cancel)

	// The first message is a full snapshot; everything after it is a delta
	// against what this client already knows.
	needSnapshot := true

	for {
		select {
		case <-ctx.Done():
			return
		case in := <-c.inputs:
			c.applyInput(in)
			if in.Resync {
				needSnapshot = true
			}
		case <-c.wake:
			if err := c.sendState(ctx, needSnapshot); err != nil {
				return
			}
			needSnapshot = false
		}
	}
}

func (c *client) applyInput(in inputMsg) {
	if in.ViewW > 0 && in.ViewH > 0 {
		// Clamp so one client cannot ask for the whole world and defeat the
		// interest management the demo is about.
		c.view.HalfW = min(in.ViewW, c.srv.cfg.WorldSize/2) / 2
		c.view.HalfH = min(in.ViewH, c.srv.cfg.WorldSize/2) / 2
	}
	if in.DX != 0 || in.DY != 0 {
		c.view.Move(in.DX, in.DY, c.srv.cfg.WorldSize, c.srv.cfg.WorldSize)
	}
}

func (c *client) sendState(ctx context.Context, full bool) error {
	c.srv.mu.RLock()
	payload := c.view.BuildDelta(c.srv.world, c.srv.grid, full)
	c.srv.mu.RUnlock()

	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.conn.Write(writeCtx, websocket.MessageBinary, payload)
}

func (c *client) readLoop(ctx context.Context, cancel context.CancelFunc) {
	defer cancel()
	for {
		typ, data, err := c.conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var in inputMsg
		if err := json.Unmarshal(data, &in); err != nil {
			continue // ignore malformed input rather than dropping the client
		}
		select {
		case c.inputs <- in:
		default: // input backlog: the newest intent wins, so drop this one
		}
	}
}
