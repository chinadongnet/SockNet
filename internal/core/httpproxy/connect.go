package httpproxy

import (
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"

	"github.com/chinadong/socknet/internal/core/stats"
)

// bufPool supplies 32 KiB copy buffers for tunnels.
var bufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// handleConnect establishes a TCP tunnel to r.Host through the upstream and
// splices bytes bidirectionally after hijacking the client connection.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host // authority-form host[:port] for CONNECT
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "443")
	}

	host, portStr, _ := net.SplitHostPort(target)
	port, _ := strconv.Atoi(portStr)
	entry := s.detail.Begin(s.line, "CONNECT", clientAddr(r), host, port)
	defer entry.End()

	upConn, err := s.dial(r.Context(), target)
	if err != nil {
		entry.Fail(err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		s.log.Warn("CONNECT " + target + " failed: " + err.Error())
		return
	}
	entry.SetIP(s.targetIP(host, upConn))

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upConn.Close()
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		s.log.Error("CONNECT: ResponseWriter does not support hijacking")
		return
	}
	clientConn, _, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		s.log.Error("CONNECT: hijack failed: " + err.Error())
		return
	}

	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = clientConn.Close()
		_ = upConn.Close()
		return
	}

	// Track both ends so graceful stop can force them closed, and count bytes:
	// reads from the client are "up", reads from the upstream are "down".
	client := stats.WrapConnCounted(clientConn, s.stats, stats.DirUp, entry.Up())
	up := stats.WrapConnCounted(upConn, s.stats, stats.DirDown, entry.Down())

	_, untrackClient := s.stats.Track(client)
	defer untrackClient()
	_, untrackUp := s.stats.Track(up)
	defer untrackUp()

	s.log.Info("CONNECT " + target + " established")
	s.pipe(client, up)
}

// pipe copies bytes in both directions until either side ends, half-closing the
// write side of each peer as its source drains, then fully closing both.
func (s *Server) pipe(a, b *stats.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		copyBuf(b, a) // a -> b
		_ = b.CloseWrite()
	}()
	go func() {
		defer wg.Done()
		copyBuf(a, b) // b -> a
		_ = a.CloseWrite()
	}()
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
}

// clientAddr reports the requesting client's address for the detail log.
func clientAddr(r *http.Request) string { return r.RemoteAddr }

// targetIP returns the destination IP for the detail log, or "" when it is not
// known locally. It is known only when the requested host is already an IP
// literal, or when a direct upstream resolved and dialed it here — through a
// SOCKS5/SSH tunnel the connection's remote address is the tunnel endpoint, not
// the destination, so reporting it would be wrong.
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

func copyBuf(dst io.Writer, src io.Reader) {
	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	_, _ = io.CopyBuffer(dst, src, *bp)
}
