package httpproxy

import (
	"io"
	"net"
	"net/http"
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

	upConn, err := s.dial(r.Context(), target)
	if err != nil {
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		s.log.Warn("CONNECT " + target + " failed: " + err.Error())
		return
	}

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
	client := stats.WrapConn(clientConn, s.stats, stats.DirUp)
	up := stats.WrapConn(upConn, s.stats, stats.DirDown)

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

func copyBuf(dst io.Writer, src io.Reader) {
	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	_, _ = io.CopyBuffer(dst, src, *bp)
}
