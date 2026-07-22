// Package socksproxy implements a minimal local SOCKS5 server (RFC 1928) that
// shares the HTTP proxy's port: the engine sniffs the first byte of each
// accepted connection (see internal/core/mixed) and hands SOCKS5 clients here.
// CONNECT is supported and dials through the same pluggable upstream Dialer as
// the HTTP proxy; username/password auth (RFC 1929) reuses the instance's local
// proxy credentials. UDP ASSOCIATE and BIND are answered with "command not
// supported".
package socksproxy

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/core/stats"
)

// Dialer is the outbound capability the proxy needs; declared locally (like
// httpproxy.Dialer) so this package does not depend on core.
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

// handshakeTimeout bounds the greeting/auth/request exchange so a stuck client
// cannot hold a handler goroutine forever.
const handshakeTimeout = 10 * time.Second

// dialTimeout bounds the upstream dial for one CONNECT request.
const dialTimeout = 30 * time.Second

// SOCKS5 reply codes (RFC 1928 §6).
const (
	repSuccess             = 0x00
	repGeneralFailure      = 0x01
	repNetworkUnreachable  = 0x03
	repHostUnreachable     = 0x04
	repConnectionRefused   = 0x05
	repCommandNotSupported = 0x07
	repAddrNotSupported    = 0x08
)

// Server handles SOCKS5 client connections.
type Server struct {
	dialer Dialer
	stats  *stats.Stats
	log    Logger
	auth   *config.BasicAuth // nil = no authentication required

	// Optional per-connection detail log (off unless the user enables it).
	detail   *flowlog.Recorder
	line     string
	directIP bool // upstream dials the target locally, so its RemoteAddr is the real destination
}

// New builds a Server dialing through d, counting into st, logging to log, and
// optionally requiring username/password auth.
func New(d Dialer, st *stats.Stats, log Logger, auth *config.BasicAuth) *Server {
	return &Server{dialer: d, stats: st, log: log, auth: auth}
}

// SetDetail attaches the shared detail-log recorder. See httpproxy.Server.SetDetail
// for the meaning of directIP.
func (s *Server) SetDetail(rec *flowlog.Recorder, line string, directIP bool) {
	s.detail, s.line, s.directIP = rec, line, directIP
}

// Handle serves one SOCKS5 client connection to completion and closes it. The
// connection is tracked in stats for the whole exchange so graceful stop can
// force it closed.
func (s *Server) Handle(conn net.Conn) {
	client := stats.WrapConn(conn, s.stats, stats.DirUp)
	_, untrack := s.stats.Track(client)
	defer untrack()

	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	target, err := s.handshake(client)
	if err != nil {
		_ = client.Close()
		s.log.Warn("SOCKS5 handshake failed: " + err.Error())
		return
	}
	_ = conn.SetDeadline(time.Time{})

	host, portStr, _ := net.SplitHostPort(target)
	port, _ := strconv.Atoi(portStr)
	entry := s.detail.Begin(s.line, "SOCKS5", conn.RemoteAddr().String(), host, port)
	defer entry.End()
	// Count only the tunnelled payload, not the handshake already read above.
	client.SetExtra(entry.Up())

	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	upConn, err := s.dialer.DialContext(ctx, "tcp", target)
	cancel()
	if err != nil {
		entry.Fail(err)
		_ = writeReply(client, replyFor(err))
		_ = client.Close()
		s.log.Warn("SOCKS5 CONNECT " + target + " failed: " + err.Error())
		return
	}
	entry.SetIP(s.targetIP(host, upConn))
	if err := writeReply(client, repSuccess); err != nil {
		_ = client.Close()
		_ = upConn.Close()
		return
	}

	up := stats.WrapConnCounted(upConn, s.stats, stats.DirDown, entry.Down())
	_, untrackUp := s.stats.Track(up)
	defer untrackUp()

	s.log.Info("SOCKS5 CONNECT " + target + " established")
	entry.Fail(pipe(client, up))
}

// targetIP returns the destination IP for the detail log, or "" when it is not
// known locally — see httpproxy.Server.targetIP.
func (s *Server) targetIP(host string, upConn net.Conn) string {
	if net.ParseIP(host) != nil {
		return host
	}
	if !s.directIP || upConn == nil {
		return ""
	}
	if ra := upConn.RemoteAddr(); ra != nil {
		if h, _, err := net.SplitHostPort(ra.String()); err == nil {
			return h
		}
	}
	return ""
}

// handshake performs method negotiation, optional auth, and reads the CONNECT
// request, returning the target "host:port" (domains are NOT resolved locally —
// they are forwarded so the upstream side performs DNS).
func (s *Server) handshake(c net.Conn) (string, error) {
	var head [2]byte // VER, NMETHODS
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return "", fmt.Errorf("read greeting: %w", err)
	}
	if head[0] != 0x05 {
		return "", fmt.Errorf("not SOCKS5 (version %d)", head[0])
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return "", fmt.Errorf("read methods: %w", err)
	}

	want := byte(0x00) // no auth
	if s.auth != nil {
		want = 0x02 // username/password
	}
	if !hasMethod(methods, want) {
		_, _ = c.Write([]byte{0x05, 0xFF}) // no acceptable methods
		if s.auth != nil {
			return "", errors.New("client does not offer username/password auth (required)")
		}
		return "", errors.New("client offers no supported auth method")
	}
	if _, err := c.Write([]byte{0x05, want}); err != nil {
		return "", err
	}
	if s.auth != nil {
		if err := s.checkUserPass(c); err != nil {
			return "", err
		}
	}

	var req [4]byte // VER, CMD, RSV, ATYP
	if _, err := io.ReadFull(c, req[:]); err != nil {
		return "", fmt.Errorf("read request: %w", err)
	}
	if req[0] != 0x05 {
		return "", fmt.Errorf("bad request version %d", req[0])
	}
	if req[1] != 0x01 { // CONNECT
		_ = writeReply(c, repCommandNotSupported)
		return "", fmt.Errorf("unsupported command %#x (only CONNECT)", req[1])
	}

	var host string
	switch req[3] {
	case 0x01: // IPv4
		var b [4]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return "", err
		}
		host = net.IP(b[:]).String()
	case 0x04: // IPv6
		var b [16]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return "", err
		}
		host = net.IP(b[:]).String()
	case 0x03: // domain name
		var n [1]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return "", err
		}
		name := make([]byte, n[0])
		if _, err := io.ReadFull(c, name); err != nil {
			return "", err
		}
		host = string(name)
	default:
		_ = writeReply(c, repAddrNotSupported)
		return "", fmt.Errorf("unsupported address type %#x", req[3])
	}
	var p [2]byte
	if _, err := io.ReadFull(c, p[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(p[:])))), nil
}

// checkUserPass runs the RFC 1929 subnegotiation, comparing in constant time.
func (s *Server) checkUserPass(c net.Conn) error {
	var head [2]byte // VER, ULEN
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return fmt.Errorf("read auth: %w", err)
	}
	if head[0] != 0x01 {
		return fmt.Errorf("bad auth version %d", head[0])
	}
	user := make([]byte, head[1])
	if _, err := io.ReadFull(c, user); err != nil {
		return err
	}
	var plen [1]byte
	if _, err := io.ReadFull(c, plen[:]); err != nil {
		return err
	}
	pass := make([]byte, plen[0])
	if _, err := io.ReadFull(c, pass); err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(user, []byte(s.auth.Username)) == 1 &&
		subtle.ConstantTimeCompare(pass, []byte(s.auth.Password)) == 1 {
		_, err := c.Write([]byte{0x01, 0x00})
		return err
	}
	_, _ = c.Write([]byte{0x01, 0x01})
	return errors.New("rejected connection: bad username/password")
}

// writeReply sends a reply with BND.ADDR/BND.PORT of 0.0.0.0:0 (conventional
// for CONNECT, where the bound address carries no information).
func writeReply(c net.Conn, rep byte) error {
	_, err := c.Write([]byte{0x05, rep, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// replyFor maps a dial error onto the closest SOCKS5 reply code.
func replyFor(err error) byte {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "refused"):
		return repConnectionRefused
	case strings.Contains(msg, "network is unreachable"):
		return repNetworkUnreachable
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "unreachable"),
		errors.Is(err, context.DeadlineExceeded):
		return repHostUnreachable
	default:
		return repGeneralFailure
	}
}

func hasMethod(methods []byte, want byte) bool {
	for _, m := range methods {
		if m == want {
			return true
		}
	}
	return false
}

// bufPool supplies 32 KiB copy buffers for tunnels (mirrors httpproxy).
var bufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// pipe copies bytes in both directions until either side ends, half-closing the
// write side of each peer as its source drains, then fully closing both. It
// returns the first genuine transfer error, or nil for a clean close.
func pipe(a, b *stats.Conn) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	note := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		note(copyBuf(b, a))
		_ = b.CloseWrite()
	}()
	go func() {
		defer wg.Done()
		note(copyBuf(a, b))
		_ = a.CloseWrite()
	}()
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
	return firstErr
}

// copyBuf copies src into dst and reports a genuine transfer failure. A clean
// EOF is not an error, and neither is net.ErrClosed: graceful stop force-closes
// tracked connections, which must not be reported as a tunnel failure.
func copyBuf(dst io.Writer, src io.Reader) error {
	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	_, err := io.CopyBuffer(dst, src, *bp)
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
