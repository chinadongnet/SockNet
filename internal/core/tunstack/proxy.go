// Package tunstack implements SockNet's global "virtual NIC" (TUN) mode: it
// creates a userspace network adapter, runs a gVisor netstack over it, and
// forwards every TCP flow through the configured core.Upstream (SOCKS5 or SSH).
// This turns SockNet into a system-wide proxy — the machine's traffic is routed
// into the adapter and out through the upstream.
//
// The heavy lifting (netstack, Wintun device) is done by
// github.com/xjasonlyu/tun2socks/v2; this package adapts our Upstream to its
// proxy interface and drives the device/stack lifecycle with proper error
// handling (unlike tun2socks' engine package, which calls log.Fatal).
package tunstack

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	M "github.com/xjasonlyu/tun2socks/v2/metadata"

	"github.com/chinadong/socknet/internal/core"
)

// upstreamProxy adapts a core.Upstream to the tun2socks proxy.Proxy interface.
// TCP flows dial straight through the upstream. UDP flows go through the
// upstream too when it supports packets (core.PacketDialer — SOCKS5 via UDP
// ASSOCIATE); otherwise only DNS (port 53) works, tunneled as DNS-over-TCP so
// name resolution keeps working behind TCP-only upstreams like SSH.
type upstreamProxy struct {
	up core.Upstream
}

func newUpstreamProxy(up core.Upstream) *upstreamProxy {
	return &upstreamProxy{up: up}
}

// DialContext handles a TCP flow: dial the original destination through the
// upstream. The destination is already an IP:port (the app resolved DNS first),
// which every upstream can dial.
func (p *upstreamProxy) DialContext(ctx context.Context, m *M.Metadata) (net.Conn, error) {
	return p.up.DialContext(ctx, "tcp", m.DestinationAddress())
}

// DialUDP handles a UDP flow. Upstreams that support packets (core.PacketDialer)
// carry all UDP; otherwise only DNS (destination port 53) works, via DNS-over-TCP
// through the upstream, and other UDP is refused (QUIC/HTTP3 falls back to TCP).
func (p *upstreamProxy) DialUDP(m *M.Metadata) (net.PacketConn, error) {
	if pd, ok := p.up.(core.PacketDialer); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		pc, err := pd.ListenPacket(ctx, "udp", m.DestinationAddress())
		if err == nil {
			return pc, nil
		}
		if m.DstPort != 53 {
			return nil, err
		}
		// DNS still has the DNS-over-TCP fallback below.
	}
	if m.DstPort != 53 {
		return nil, errors.New("udp is not supported by this upstream (only DNS)")
	}
	return newDNSOverTCP(p.up, m.DestinationAddress()), nil
}

// dnsOverTCPConn is a net.PacketConn that answers each written DNS query by
// tunneling it to the DNS server as DNS-over-TCP (RFC 7766) through the upstream.
type dnsOverTCPConn struct {
	up     core.Upstream
	server string // "ip:53" the app targeted

	respCh chan []byte
	closed chan struct{}
	once   sync.Once

	mu       sync.Mutex
	deadline time.Time
}

func newDNSOverTCP(up core.Upstream, server string) *dnsOverTCPConn {
	return &dnsOverTCPConn{
		up:     up,
		server: server,
		respCh: make(chan []byte, 4),
		closed: make(chan struct{}),
	}
}

// WriteTo treats p as a DNS query datagram and performs the DNS-over-TCP round
// trip asynchronously; the answer is delivered to a subsequent ReadFrom.
func (c *dnsOverTCPConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	query := make([]byte, len(p))
	copy(query, p)
	go func() {
		resp, err := c.roundTrip(query)
		if err != nil {
			return
		}
		select {
		case c.respCh <- resp:
		case <-c.closed:
		}
	}()
	return len(p), nil
}

// ReadFrom returns the next DNS answer.
func (c *dnsOverTCPConn) ReadFrom(p []byte) (int, net.Addr, error) {
	var timer *time.Timer
	var timeout <-chan time.Time
	c.mu.Lock()
	dl := c.deadline
	c.mu.Unlock()
	if !dl.IsZero() {
		d := time.Until(dl)
		if d <= 0 {
			return 0, nil, timeoutError{}
		}
		timer = time.NewTimer(d)
		timeout = timer.C
		defer timer.Stop()
	}

	select {
	case resp := <-c.respCh:
		n := copy(p, resp)
		return n, srvAddr(c.server), nil
	case <-timeout:
		return 0, nil, timeoutError{}
	case <-c.closed:
		return 0, nil, net.ErrClosed
	}
}

func (c *dnsOverTCPConn) roundTrip(query []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	conn, err := c.up.DialContext(ctx, "tcp", c.server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))

	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(query)))
	if _, err := conn.Write(lenBuf[:]); err != nil {
		return nil, err
	}
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return nil, err
	}
	resp := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *dnsOverTCPConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *dnsOverTCPConn) LocalAddr() net.Addr { return srvAddr(c.server) }

func (c *dnsOverTCPConn) SetDeadline(t time.Time) error {
	return c.SetReadDeadline(t)
}

func (c *dnsOverTCPConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *dnsOverTCPConn) SetWriteDeadline(time.Time) error { return nil }

// srvAddr parses "ip:port" into a *net.UDPAddr (best-effort).
func srvAddr(s string) net.Addr {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return &net.UDPAddr{IP: net.IPv4zero, Port: 53}
	}
	p := 53
	if n, err := net.LookupPort("udp", port); err == nil {
		p = n
	}
	return &net.UDPAddr{IP: net.ParseIP(host), Port: p}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }
