// Package core is SockNet's protocol-conversion engine. It is pure Go with no
// dependency on Wails, so the whole proxy pipeline can be built and tested
// headless. The interfaces here are the contract everything else depends on and
// are deliberately shaped to admit Phase 2 (multi-upstream failover/racing) and
// Phase 3 (tun2socks UDP) without rework.
package core

import (
	"context"
	"net"
	"time"
)

// Dialer is the minimal outbound capability the proxy needs. The address may be
// a domain name; implementations MUST NOT resolve it locally — SOCKS5 forwards
// the name verbatim so the upstream side performs DNS (correct geo/routing).
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Upstream is a named, health-checkable Dialer.
//
//	Phase 1: a single SOCKS5 upstream.
//	Phase 2: a Group implements Upstream over []Upstream (failover / race / round-robin).
//	Phase 3: a tun-backed upstream, still just a Dialer to callers.
type Upstream interface {
	Dialer
	Name() string
	Type() string                    // "socks5" | "direct" | "group"
	Check(ctx context.Context) error // Health probe: used by "Test upstream" now, health checks later.
}

// PacketDialer is an OPTIONAL capability discovered via type assertion. Phase 3
// (tun2socks UDP, DNS) requires it; the Phase 1 SOCKS5 client does not provide
// it, so keeping it separate lets TCP-only upstreams compile today.
type PacketDialer interface {
	ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error)
}

// Connector is an OPTIONAL capability: an upstream that maintains a persistent
// session (e.g. SSH) implements it so the engine can establish and validate the
// connection at Start — surfacing auth/network failures immediately instead of
// on the first proxied request. Stateless upstreams (SOCKS5) omit it.
type Connector interface {
	// Connect establishes (and validates) the underlying session.
	Connect(ctx context.Context) error
	// Close tears the session down.
	Close() error
}

// State is the engine lifecycle state.
type State int

const (
	StateStopped State = iota
	StateStarting
	StateRunning
	StateStopping
	StateError
)

func (s State) String() string {
	switch s {
	case StateStopped:
		return "stopped"
	case StateStarting:
		return "starting"
	case StateRunning:
		return "running"
	case StateStopping:
		return "stopping"
	case StateError:
		return "error"
	default:
		return "unknown"
	}
}

// Events is implemented by the UI layer (and by a no-op/log sink in tests). The
// core only pushes through this interface; it never imports the Wails runtime.
type Events interface {
	StateChanged(s State, err error)
	Stats(snap StatsSnapshot)
	Log(e LogEntry)
}

// StatsSnapshot is a point-in-time view of engine activity. Phase 2 will append
// a per-upstream slice here; that is purely additive and breaks nothing.
type StatsSnapshot struct {
	State         string    `json:"state"`
	ActiveConns   int64     `json:"activeConns"`
	TotalConns    int64     `json:"totalConns"`
	BytesUp       int64     `json:"bytesUp"`   // client -> upstream
	BytesDown     int64     `json:"bytesDown"` // upstream -> client
	UpstreamState string    `json:"upstreamState"`
	Since         time.Time `json:"since"`
}

// LogEntry is one structured log line surfaced to the UI.
type LogEntry struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"` // debug | info | warn | error
	Msg   string    `json:"msg"`
}

// NopEvents is an Events implementation that discards everything. Useful for
// tests and headless runs.
type NopEvents struct{}

func (NopEvents) StateChanged(State, error) {}
func (NopEvents) Stats(StatsSnapshot)       {}
func (NopEvents) Log(LogEntry)              {}
