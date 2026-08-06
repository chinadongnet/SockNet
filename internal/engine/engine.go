// Package engine owns the proxy lifecycle: it builds the upstream, binds the
// local listener, serves the HTTP proxy, tracks stats, and stops gracefully. It
// sits above core (interfaces), httpproxy, stats, and upstream, so those stay
// free of import cycles and independently testable.
package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/core/httpproxy"
	"github.com/chinadong/socknet/internal/core/mixed"
	"github.com/chinadong/socknet/internal/core/socksproxy"
	"github.com/chinadong/socknet/internal/core/stats"
	"github.com/chinadong/socknet/internal/core/tunstack"
	"github.com/chinadong/socknet/internal/core/upstream"
	"github.com/chinadong/socknet/internal/logging"
)

// statsInterval is how often the running engine pushes a stats snapshot.
const statsInterval = time.Second

// Logger is the logging surface the engine and its subcomponents use.
type Logger interface {
	Debug(string)
	Info(string)
	Warn(string)
	Error(string)
}

// Engine owns one instance's lifecycle: one upstream + one local HTTP proxy +
// one optional virtual NIC.
type Engine struct {
	events core.Events
	log    Logger

	tun *tunstack.Manager
	// detail is the shared, optional per-connection detail recorder. nil (or
	// disabled) means the proxies record nothing.
	detail *flowlog.Recorder

	mu        sync.Mutex
	state     core.State
	lastErr   string
	listener  net.Listener
	httpSrv   *http.Server
	proxy     *httpproxy.Server
	upstream  core.Upstream
	stats     *stats.Stats
	cancel    context.CancelFunc
	tickerDon chan struct{}
	serveDone chan struct{}
	startedAt time.Time
	listenStr string
}

// New creates an idle Engine. events receives state/stats/log callbacks; log is
// the (optionally prefixed) logger feeding the UI's log pane.
func New(events core.Events, log Logger) *Engine {
	if events == nil {
		events = core.NopEvents{}
	}
	if log == nil {
		log = logging.NewRing(0)
	}
	return &Engine{events: events, log: log, state: core.StateStopped, tun: tunstack.New(log)}
}

// SetDetailRecorder attaches the shared detail-log recorder. Call before Start.
func (e *Engine) SetDetailRecorder(r *flowlog.Recorder) { e.detail = r }

// State returns the current lifecycle state.
func (e *Engine) State() core.State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

// TunRoutePlan returns the route commands for the current/last TUN session.
func (e *Engine) TunRoutePlan() []string {
	return e.tun.RoutePlan()
}

// ListenAddr returns the bound listener address, or "" if not running.
func (e *Engine) ListenAddr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.listenStr
}

// StartedAt returns when the current run began (zero if not running).
func (e *Engine) StartedAt() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startedAt
}

// Snapshot returns current stats (zero-valued when stopped).
func (e *Engine) Snapshot() core.StatsSnapshot {
	e.mu.Lock()
	st := e.stats
	state := e.state
	e.mu.Unlock()
	if st == nil {
		return core.StatsSnapshot{State: state.String()}
	}
	snap := st.Snapshot()
	snap.State = state.String()
	return snap
}

// BuildUpstream constructs an Upstream from config without starting the engine.
// Exposed so the UI can build a throwaway upstream for a "Test upstream" probe.
// Composite (group / chain) configs must have their Members resolved
// (config.ResolveUpstream) first.
func BuildUpstream(cfg config.UpstreamConfig) (core.Upstream, error) {
	return buildUpstreamVia(cfg, nil)
}

// ConnectTimeout scales a single-upstream connect/check budget by hop count for
// a chain: Chain.Connect establishes each session hop serially under one
// deadline, so N slow-but-healthy hops need N budgets, not one shared 20s that
// cancels hop 2 because hop 1 spent most of it.
func ConnectTimeout(up core.Upstream, per time.Duration) time.Duration {
	if c, ok := up.(*upstream.Chain); ok {
		return per * time.Duration(len(c.Hops()))
	}
	return per
}

// buildUpstreamVia constructs an Upstream whose outbound TCP is dialed through
// base (nil = dial from the local machine). base is non-nil only for a hop
// inside a chain, where it carries the transport of the previous hop.
func buildUpstreamVia(cfg config.UpstreamConfig, base core.Dialer) (core.Upstream, error) {
	switch cfg.Type {
	case config.UpstreamSOCKS5:
		return upstream.NewSOCKS5Via(cfg, 10*time.Second, base)
	case config.UpstreamSSH:
		return upstream.NewSSHVia(cfg, 15*time.Second, base)
	case config.UpstreamDirect:
		if base != nil {
			return nil, errors.New("direct egress cannot be a non-first chain hop")
		}
		return upstream.NewDirect(cfg.LocalIP, 10*time.Second), nil
	case config.UpstreamGroup:
		if len(cfg.Members) == 0 {
			return nil, errors.New("group upstream has no resolved members (save the config first)")
		}
		members := make([]core.Upstream, 0, len(cfg.Members))
		for _, m := range cfg.Members {
			if m.Type == config.UpstreamGroup {
				return nil, errors.New("group members cannot be groups")
			}
			// A group-level egress NIC (set when this group is a chain's first hop,
			// see the chain branch below) pins each locally-dialed member's
			// outbound bind, overriding the member's own saved NIC. m is a copy,
			// so the stored config is never mutated.
			if base == nil && cfg.LocalIP != "" {
				m.LocalIP = cfg.LocalIP
			}
			// A group used as a chain hop threads the same base into every member,
			// so each member dials out through the previous hop.
			mu, err := buildUpstreamVia(m, base)
			if err != nil {
				return nil, fmt.Errorf("group member %s: %w", m.ID, err)
			}
			members = append(members, mu)
		}
		return upstream.NewGroup(upstreamLabel(cfg), cfg.Strategy, members)
	case config.UpstreamChain:
		if len(cfg.Members) == 0 {
			return nil, errors.New("chain upstream has no resolved hops (save the config first)")
		}
		hops := make([]core.Upstream, 0, len(cfg.Members))
		var prev core.Dialer = base // hop 1 dials from base (nil = local machine)
		for i, m := range cfg.Members {
			// The chain-level egress NIC pins the first hop's outbound bind — that
			// is the only hop dialed from the local machine (later hops leave from
			// inside the tunnel). Applied only when this chain is itself dialed
			// locally (base == nil) and an egress IP is set; empty keeps the first
			// hop line's own NIC choice. Overriding a copy never mutates config.
			if i == 0 && base == nil && cfg.LocalIP != "" {
				m.LocalIP = cfg.LocalIP
			}
			h, err := buildUpstreamVia(m, prev)
			if err != nil {
				return nil, fmt.Errorf("chain hop %d (%s): %w", i+1, m.ID, err)
			}
			hops = append(hops, h)
			prev = upstream.Hop(i+1, h) // next hop dials through this one (labelled)
		}
		return upstream.NewChain(upstreamLabel(cfg), hops)
	default:
		return nil, fmt.Errorf("unsupported upstream type %q", cfg.Type)
	}
}

// upstreamLabel names a composite upstream for logs.
func upstreamLabel(cfg config.UpstreamConfig) string {
	if cfg.ID != "" {
		return cfg.ID
	}
	return cfg.Type
}

// Start validates the instance, builds the upstream, binds the listener, and
// begins serving. It returns an error synchronously if binding fails so the UI
// can surface it (e.g. port already in use).
func (e *Engine) Start(inst config.Instance) error {
	if err := inst.Validate(); err != nil {
		return fmt.Errorf("invalid instance: %w", err)
	}

	e.mu.Lock()
	if e.state == core.StateRunning || e.state == core.StateStarting {
		e.mu.Unlock()
		return errors.New("instance is already running")
	}
	e.setState(core.StateStarting, nil)
	e.mu.Unlock()

	up, err := BuildUpstream(inst.Upstream)
	if err != nil {
		e.fail(err)
		return err
	}

	// For session-based upstreams (SSH), establish and validate the connection
	// now so auth/network failures surface immediately instead of on the first
	// proxied request.
	if conn, ok := up.(core.Connector); ok {
		if hv, ok := up.(interface{ VerifiesHostKey() bool }); ok && !hv.VerifiesHostKey() {
			e.log.Warn("ssh host key is not verified (no fingerprint configured); connection is not protected against MITM")
		}
		cctx, ccancel := context.WithTimeout(context.Background(), ConnectTimeout(up, 20*time.Second))
		err := conn.Connect(cctx)
		ccancel()
		if err != nil {
			_ = conn.Close()
			wrapped := fmt.Errorf("connect upstream %s: %w", up.Name(), err)
			e.fail(wrapped)
			return wrapped
		}
	}

	// Bring up the virtual NIC (global mode) if enabled. Do this before binding
	// the local listener so a failure (not elevated, missing wintun.dll) aborts
	// cleanly without leaving a half-started proxy.
	if inst.Tun.Enabled {
		if err := e.tun.Start(up, inst.Tun, inst.Upstream.BypassHosts()); err != nil {
			if conn, ok := up.(core.Connector); ok {
				_ = conn.Close()
			}
			wrapped := fmt.Errorf("start virtual NIC: %w", err)
			e.fail(wrapped)
			return wrapped
		}
	}

	ln, err := net.Listen("tcp", inst.Listen.Addr())
	if err != nil {
		_ = e.tun.Stop()
		if conn, ok := up.(core.Connector); ok {
			_ = conn.Close()
		}
		wrapped := fmt.Errorf("bind %s: %w", inst.Listen.Addr(), err)
		e.fail(wrapped)
		return wrapped
	}

	st := stats.New(time.Now())
	st.SetUpstreamState("ok")
	prx := httpproxy.New(up, st, e.log, inst.Listen.Auth)
	srv := &http.Server{Handler: prx.Handler()}
	// One port, two protocols: SOCKS5 connections (first byte 0x05) are split
	// off to the SOCKS5 handler; everything else reaches the HTTP server.
	socks := socksproxy.New(up, st, e.log, inst.Listen.Auth)

	// Per-connection detail log. Only a direct line dials the destination from
	// this machine, so only there is the dialed remote address the real target.
	line := inst.Name
	if line == "" {
		line = inst.ID
	}
	directIP := inst.Upstream.Type == config.UpstreamDirect
	prx.SetDetail(e.detail, line, directIP)
	socks.SetDetail(e.detail, line, directIP)
	ml := mixed.Wrap(ln, socks.Handle)

	_, cancel := context.WithCancel(context.Background())

	e.mu.Lock()
	e.upstream = up
	e.listener = ln
	e.httpSrv = srv
	e.proxy = prx
	e.stats = st
	e.cancel = cancel
	e.startedAt = st.Snapshot().Since
	e.listenStr = ln.Addr().String()
	e.serveDone = make(chan struct{})
	e.tickerDon = make(chan struct{})
	e.lastErr = ""
	e.setState(core.StateRunning, nil)
	e.mu.Unlock()

	e.log.Info("proxy listening on " + ln.Addr().String() + " (HTTP + SOCKS5) via upstream " + up.Name())

	go e.serve(srv, ml)
	go e.tick()
	return nil
}

func (e *Engine) serve(srv *http.Server, ln net.Listener) {
	defer close(e.serveDone)
	err := srv.Serve(ln)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		e.log.Error("serve error: " + err.Error())
		e.fail(err)
	}
}

func (e *Engine) tick() {
	t := time.NewTicker(statsInterval)
	defer t.Stop()
	for {
		select {
		case <-e.tickerDon:
			return
		case <-t.C:
			e.events.Stats(e.Snapshot())
		}
	}
}

// Stop gracefully shuts down: it stops accepting, closes all tracked
// connections (unblocking in-flight tunnels), and waits for serve to return.
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	if e.state != core.StateRunning && e.state != core.StateError {
		e.mu.Unlock()
		return nil
	}
	e.setState(core.StateStopping, nil)
	srv := e.httpSrv
	prx := e.proxy
	st := e.stats
	up := e.upstream
	cancel := e.cancel
	tickerDon := e.tickerDon
	serveDone := e.serveDone
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if tickerDon != nil {
		close(tickerDon)
	}

	// Shutdown stops accepting and waits for idle handlers; hijacked CONNECT
	// tunnels are not tracked by http.Server, so force-close them explicitly.
	if srv != nil {
		_ = srv.Shutdown(ctx)
	}
	if st != nil {
		if n := st.CloseAll(); n > 0 {
			e.log.Info(fmt.Sprintf("closed %d active connection(s)", n))
		}
	}
	if prx != nil {
		prx.CloseIdleConnections()
	}
	// Bring the virtual NIC down first (restores routing) before dropping the
	// upstream it depends on.
	_ = e.tun.Stop()
	// Tear down session-based upstreams (e.g. the SSH connection).
	if conn, ok := up.(core.Connector); ok {
		_ = conn.Close()
	}

	if serveDone != nil {
		select {
		case <-serveDone:
		case <-ctx.Done():
		}
	}

	e.mu.Lock()
	e.listener = nil
	e.httpSrv = nil
	e.proxy = nil
	e.upstream = nil
	e.stats = nil
	e.cancel = nil
	e.listenStr = ""
	e.startedAt = time.Time{}
	e.setState(core.StateStopped, nil)
	e.mu.Unlock()

	e.log.Info("proxy stopped")
	return nil
}

// fail transitions to the error state and emits the error.
func (e *Engine) fail(err error) {
	e.mu.Lock()
	e.lastErr = err.Error()
	e.setState(core.StateError, err)
	e.mu.Unlock()
	e.log.Error(err.Error())
}

// LastError returns the most recent error message (empty if none).
func (e *Engine) LastError() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastErr
}

// TunRunning reports whether this instance's virtual NIC is currently up.
func (e *Engine) TunRunning() bool {
	return e.tun.Running()
}

// setState updates state and notifies. Caller must hold e.mu.
func (e *Engine) setState(s core.State, err error) {
	e.state = s
	e.events.StateChanged(s, err)
}
