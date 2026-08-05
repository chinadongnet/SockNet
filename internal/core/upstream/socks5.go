// Package upstream provides Upstream implementations that the proxy engine dials
// through. Phase 1 ships a SOCKS5 upstream and a direct (no-proxy) upstream.
package upstream

import (
	"context"
	"fmt"
	"net"
	"time"

	"golang.org/x/net/proxy"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// checkTarget is the address dialed by Check to prove the upstream can reach the
// wider internet. It is a well-known, highly available host on plain HTTP port.
const checkTarget = "www.gstatic.com:80"

// SOCKS5 dials outbound connections through an upstream SOCKS5 proxy, optionally
// authenticating with username/password (RFC 1929). Domain names in the target
// address are forwarded to the SOCKS5 server unresolved, so DNS happens on the
// upstream side.
type SOCKS5 struct {
	name        string
	addr        string
	user, pass  string      // kept for the UDP ASSOCIATE control handshake
	localIP     net.IP      // optional egress bind address (nil = OS default)
	base        core.Dialer // when set, TCP to the SOCKS5 server is dialed through this (chain hop); localIP is then ignored
	dialer      proxy.Dialer
	ctxDialer   proxy.ContextDialer
	dialTimeout time.Duration
}

// dialerAdapter lets a core.Dialer serve as an x/net proxy.Dialer (+ContextDialer)
// so it can be the forward dialer of proxy.SOCKS5. proxy.SOCKS5 prefers the
// ContextDialer path, so cancellation propagates.
type dialerAdapter struct{ core.Dialer }

func (d dialerAdapter) Dial(network, addr string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, addr)
}

// NewSOCKS5 builds a SOCKS5 upstream from an UpstreamConfig.
func NewSOCKS5(cfg config.UpstreamConfig, dialTimeout time.Duration) (*SOCKS5, error) {
	return NewSOCKS5Via(cfg, dialTimeout, nil)
}

// NewSOCKS5Via builds a SOCKS5 upstream whose TCP connection to the SOCKS5 server
// is dialed through base (nil = dial directly from the local machine). A non-nil
// base makes this a hop inside a proxy chain, and cfg.LocalIP is ignored (the
// outbound NIC is decided by the chain head).
func NewSOCKS5Via(cfg config.UpstreamConfig, dialTimeout time.Duration, base core.Dialer) (*SOCKS5, error) {
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	var auth *proxy.Auth
	if cfg.Username != "" || cfg.Password != "" {
		auth = &proxy.Auth{User: cfg.Username, Password: cfg.Password}
	}
	localIP := net.ParseIP(cfg.LocalIP) // nil when unset/invalid; Validate rejects invalid earlier
	var fwd proxy.Dialer
	if base != nil {
		fwd = dialerAdapter{base}
		localIP = nil
	} else {
		fwd = &net.Dialer{Timeout: dialTimeout, LocalAddr: localTCPAddr(localIP)}
	}
	d, err := proxy.SOCKS5("tcp", cfg.Addr(), auth, fwd)
	if err != nil {
		return nil, fmt.Errorf("build socks5 dialer: %w", err)
	}
	s := &SOCKS5{
		name:        upstreamName(cfg),
		addr:        cfg.Addr(),
		user:        cfg.Username,
		pass:        cfg.Password,
		localIP:     localIP,
		base:        base,
		dialer:      d,
		dialTimeout: dialTimeout,
	}
	// x/net's SOCKS5 dialer implements ContextDialer; keep it for cancellation.
	if cd, ok := d.(proxy.ContextDialer); ok {
		s.ctxDialer = cd
	}
	return s, nil
}

// DialContext dials address (which may be a domain name) through the upstream.
func (s *SOCKS5) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if s.ctxDialer != nil {
		return s.ctxDialer.DialContext(ctx, network, address)
	}
	// Fallback: honor context cancellation around a blocking dial.
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := s.dialer.Dial(network, address)
		ch <- result{c, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.c, r.err
	}
}

func (s *SOCKS5) Name() string { return s.name }
func (s *SOCKS5) Type() string { return "socks5" }

// Check verifies the upstream is reachable and (if configured) that credentials
// are accepted, by establishing a SOCKS5 tunnel to a well-known target.
func (s *SOCKS5) Check(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.dialTimeout)
		defer cancel()
	}
	conn, err := s.DialContext(ctx, "tcp", checkTarget)
	if err != nil {
		return fmt.Errorf("socks5 %s: %w", s.addr, err)
	}
	_ = conn.Close()
	return nil
}

// localTCPAddr / localUDPAddr convert an optional egress bind IP into dialer
// local addresses (nil = let the OS choose).
func localTCPAddr(ip net.IP) net.Addr {
	if ip == nil {
		return nil
	}
	return &net.TCPAddr{IP: ip}
}

func localUDPAddr(ip net.IP) *net.UDPAddr {
	if ip == nil {
		return nil
	}
	return &net.UDPAddr{IP: ip}
}

func upstreamName(cfg config.UpstreamConfig) string {
	if cfg.ID != "" {
		return cfg.ID
	}
	return cfg.Addr()
}

var (
	_ core.Upstream     = (*SOCKS5)(nil)
	_ core.PacketDialer = (*SOCKS5)(nil)
)
