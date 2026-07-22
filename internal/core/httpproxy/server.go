// Package httpproxy implements a local HTTP forward proxy that tunnels HTTPS via
// CONNECT and forwards plain HTTP requests, dialing all outbound connections
// through a pluggable core.Dialer (a SOCKS5 upstream in Phase 1). It is
// deliberately hand-rolled on net/http to keep first-class control over dialer
// injection, byte accounting, proxy authentication, and graceful shutdown.
package httpproxy

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/core/stats"
)

// Dialer is the minimal outbound capability the proxy needs. It is declared
// locally (rather than imported from core) so this package has no dependency on
// core, avoiding an import cycle with the engine. core.Dialer satisfies it
// structurally.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Logger is the subset of the logging ring the proxy needs.
type Logger interface {
	Debug(string)
	Info(string)
	Warn(string)
	Error(string)
}

// Server is the local HTTP proxy handler.
type Server struct {
	dialer    Dialer
	stats     *stats.Stats
	log       Logger
	auth      *config.BasicAuth // nil = local auth disabled
	transport *http.Transport   // for plain-HTTP forwarding

	// Optional per-connection detail log (off unless the user enables it).
	detail   *flowlog.Recorder
	line     string // line name stamped on each detail record
	directIP bool   // upstream dials the target locally, so its RemoteAddr is the real destination
}

// SetDetail attaches the shared detail-log recorder. line names this instance in
// the records; directIP must be true only for a direct upstream, where the
// dialed connection's remote address really is the destination (through a
// SOCKS5/SSH tunnel it is the tunnel endpoint, so the IP is left unknown).
func (s *Server) SetDetail(rec *flowlog.Recorder, line string, directIP bool) {
	s.detail, s.line, s.directIP = rec, line, directIP
}

// logURL renders a request URL for the shared log ring. The path and query carry
// the most sensitive detail (search terms, tokens, document ids) and are not
// needed to diagnose a proxy, so they are only logged once the user has opted
// into detail statistics; otherwise just the scheme and host are recorded.
func (s *Server) logURL(u *url.URL) string {
	if s.detail.Enabled() {
		return u.String()
	}
	if u.Scheme == "" {
		return u.Host
	}
	return u.Scheme + "://" + u.Host
}

// New builds a Server dialing through d, counting into st, logging to log, and
// optionally requiring local proxy auth.
func New(d Dialer, st *stats.Stats, log Logger, auth *config.BasicAuth) *Server {
	s := &Server{dialer: d, stats: st, log: log, auth: auth}
	s.transport = &http.Transport{
		// CRITICAL: never fall back to environment proxies — that would loop
		// this proxy back onto itself.
		Proxy:                 nil,
		DialContext:           d.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return s
}

// Handler returns an http.Handler dispatching CONNECT vs plain requests. It also
// enforces local proxy authentication when configured.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.checkAuth(w, r) {
			return
		}
		if r.Method == http.MethodConnect {
			s.handleConnect(w, r)
			return
		}
		s.handleForward(w, r)
	})
}

// CloseIdleConnections releases pooled upstream connections on shutdown.
func (s *Server) CloseIdleConnections() {
	s.transport.CloseIdleConnections()
}

// dial is a small helper that applies a per-dial timeout derived from the
// request context.
func (s *Server) dial(ctx context.Context, address string) (net.Conn, error) {
	return s.dialer.DialContext(ctx, "tcp", address)
}
