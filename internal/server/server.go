// Package server runs the authoritative loop and fans state out to clients.
//
// One goroutine owns the world and steps it on a fixed tick. Each connection
// gets its own goroutine that builds and sends that client's personalised
// delta. The world is only read during fan-out, so a read lock is enough; no
// client can stall the simulation, and a slow socket drops frames for itself
// alone.
package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/dcasadevall/swarm/internal/grid"
	"github.com/dcasadevall/swarm/internal/sim"
)

// Config holds the tunables.
type Config struct {
	Entities   int
	WorldSize  float32
	CellSize   float32
	TickHz     int
	ViewW      float32
	ViewH      float32
	MaxClients int
}

// DefaultConfig is tuned so a laptop runs the headline numbers comfortably.
//
// WorldSize deserves a word. Density — not population — decides how many
// entities land in a view, and therefore a client's bandwidth. At 65536² a
// million entities sit about 65 units apart, so a 1280x720 camera holds a few
// hundred: a plausible density for a shard of a large world, and the regime
// where interest management is worth having. Shrink the world and the view
// fills up; the demo still works, it just stops being a realistic picture of
// what a client would ever subscribe to.
func DefaultConfig() Config {
	return Config{
		Entities:   1_000_000,
		WorldSize:  65536,
		CellSize:   256,
		TickHz:     30,
		ViewW:      1280,
		ViewH:      720,
		MaxClients: 64,
	}
}

// Stats is the snapshot the HUD polls.
type Stats struct {
	Entities      int     `json:"entities"`
	Clients       int     `json:"clients"`
	Tick          uint64  `json:"tick"`
	TickHz        int     `json:"tickHz"`
	StepMillis    float64 `json:"stepMs"`
	GridMillis    float64 `json:"gridMs"`
	FanoutMillis  float64 `json:"fanoutMs"`
	BudgetPercent float64 `json:"budgetPct"`
	WorldSize     float32 `json:"worldSize"`
}

// Server owns the world and the connected clients.
type Server struct {
	cfg   Config
	world *sim.World
	grid  *grid.Grid
	log   *slog.Logger

	mu      sync.RWMutex // guards world/grid during fan-out
	clients sync.Map     // *client -> struct{}
	nClient atomic.Int64

	stepNs   atomic.Int64
	gridNs   atomic.Int64
	fanoutNs atomic.Int64
}

// New creates a server with the given config.
func New(cfg Config, log *slog.Logger) *Server {
	return &Server{
		cfg:   cfg,
		world: sim.NewWorld(cfg.Entities, cfg.WorldSize, cfg.WorldSize, 1),
		grid:  grid.New(cfg.WorldSize, cfg.WorldSize, cfg.CellSize),
		log:   log,
	}
}

// Run drives the simulation until ctx is cancelled.
func (s *Server) Run(ctx context.Context) {
	interval := time.Second / time.Duration(s.cfg.TickHz)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	dt := float32(1) / float32(s.cfg.TickHz)
	s.log.Info("simulation started",
		"entities", s.cfg.Entities,
		"tickHz", s.cfg.TickHz,
		"world", s.cfg.WorldSize)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(dt)
		}
	}
}

func (s *Server) tick(dt float32) {
	s.mu.Lock()
	start := time.Now()
	s.world.Step(dt)
	stepDone := time.Now()
	s.grid.Rebuild(s.world.PosX, s.world.PosY)
	gridDone := time.Now()
	s.mu.Unlock()

	s.stepNs.Store(stepDone.Sub(start).Nanoseconds())
	s.gridNs.Store(gridDone.Sub(stepDone).Nanoseconds())

	// Fan out under a read lock: clients build their own deltas in parallel.
	fanStart := time.Now()
	s.mu.RLock()
	s.clients.Range(func(k, _ any) bool {
		k.(*client).notify()
		return true
	})
	s.mu.RUnlock()
	s.fanoutNs.Store(time.Since(fanStart).Nanoseconds())
}

// Stats returns the current timing snapshot.
func (s *Server) Stats() Stats {
	stepMs := float64(s.stepNs.Load()) / 1e6
	gridMs := float64(s.gridNs.Load()) / 1e6
	fanMs := float64(s.fanoutNs.Load()) / 1e6
	budgetMs := 1000.0 / float64(s.cfg.TickHz)

	s.mu.RLock()
	tick := s.world.Tick
	s.mu.RUnlock()

	return Stats{
		Entities:      s.cfg.Entities,
		Clients:       int(s.nClient.Load()),
		Tick:          tick,
		TickHz:        s.cfg.TickHz,
		StepMillis:    stepMs,
		GridMillis:    gridMs,
		FanoutMillis:  fanMs,
		BudgetPercent: (stepMs + gridMs + fanMs) / budgetMs * 100,
		WorldSize:     s.cfg.WorldSize,
	}
}

// HandleStats serves the HUD poll.
func (s *Server) HandleStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.Stats())
}

// HandleWS upgrades a connection and serves one client until it disconnects.
func (s *Server) HandleWS(w http.ResponseWriter, r *http.Request) {
	if s.nClient.Load() >= int64(s.cfg.MaxClients) {
		http.Error(w, "server full", http.StatusServiceUnavailable)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The demo is served from the same origin, but a reader may host the
		// client elsewhere while pointing at a local server.
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.log.Warn("websocket accept failed", "err", err)
		return
	}
	defer conn.CloseNow()

	// Start each client at a random spot so several browsers do not all watch
	// the same patch of world.
	c := newClient(conn, s, s.cfg.WorldSize/2, s.cfg.WorldSize/2, s.cfg.ViewW/2, s.cfg.ViewH/2)
	s.clients.Store(c, struct{}{})
	s.nClient.Add(1)
	defer func() {
		s.clients.Delete(c)
		s.nClient.Add(-1)
	}()

	c.serve(r.Context())
}
