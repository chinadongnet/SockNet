// Package stats tracks live connection and byte counters for the proxy engine.
// Counters are atomic so the serving goroutines and the UI ticker can touch them
// without locking; a small registry of active connections is kept under a mutex
// so the engine can force-close everything on graceful stop.
package stats

import (
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chinadong/socknet/internal/core"
)

// Stats holds the engine's live counters and active-connection registry.
type Stats struct {
	active   atomic.Int64
	total    atomic.Int64
	bytesUp  atomic.Int64
	bytesDn  atomic.Int64
	since    time.Time
	upstream atomic.Value // string

	mu    sync.Mutex
	conns map[uint64]net.Conn
	seq   uint64
}

// New creates a Stats with its start time set to now.
func New(since time.Time) *Stats {
	s := &Stats{since: since, conns: make(map[uint64]net.Conn)}
	s.upstream.Store("unknown")
	return s
}

// SetUpstreamState records a coarse upstream health string ("ok"/"failing").
func (s *Stats) SetUpstreamState(state string) { s.upstream.Store(state) }

// AddUp adds to the client->upstream byte counter.
func (s *Stats) AddUp(n int64) { s.bytesUp.Add(n) }

// AddDown adds to the upstream->client byte counter.
func (s *Stats) AddDown(n int64) { s.bytesDn.Add(n) }

// Track registers a live connection and returns an id plus an untrack func to
// call when it closes. It increments both the active and total counters.
func (s *Stats) Track(c net.Conn) (id uint64, untrack func()) {
	s.mu.Lock()
	s.seq++
	id = s.seq
	s.conns[id] = c
	s.mu.Unlock()

	s.active.Add(1)
	s.total.Add(1)

	var once sync.Once
	return id, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.conns, id)
			s.mu.Unlock()
			s.active.Add(-1)
		})
	}
}

// CloseAll force-closes every tracked connection. Used by graceful stop to
// unblock in-flight tunnels. Returns the number closed.
func (s *Stats) CloseAll() int {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for _, c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}
	return len(conns)
}

// Snapshot returns a point-in-time view for the UI.
func (s *Stats) Snapshot() core.StatsSnapshot {
	up, _ := s.upstream.Load().(string)
	return core.StatsSnapshot{
		ActiveConns:   s.active.Load(),
		TotalConns:    s.total.Load(),
		BytesUp:       s.bytesUp.Load(),
		BytesDown:     s.bytesDn.Load(),
		UpstreamState: up,
		Since:         s.since,
	}
}
