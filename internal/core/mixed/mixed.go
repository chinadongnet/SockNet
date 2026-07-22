// Package mixed multiplexes one TCP listener between the HTTP proxy and the
// SOCKS5 handler by sniffing the first byte of each accepted connection: 0x05
// (the SOCKS5 version byte, never the first byte of an HTTP method) routes to
// the SOCKS5 handler, everything else is surfaced through Accept for the HTTP
// server. This gives one local port that serves both protocols.
package mixed

import (
	"bufio"
	"net"
	"sync"
	"time"
)

// Listener wraps an inner listener. It satisfies net.Listener for the HTTP
// server; SOCKS5 connections never come out of Accept — they are dispatched to
// the socks handler on their own goroutine.
type Listener struct {
	inner net.Listener
	socks func(net.Conn)
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once

	mu      sync.Mutex
	pending map[net.Conn]struct{} // accepted but not yet sniffed/handed off
}

// Wrap starts the accept/sniff loop around inner. socks receives each SOCKS5
// connection (already positioned at byte 0) and must close it when done.
func Wrap(inner net.Listener, socks func(net.Conn)) *Listener {
	l := &Listener{
		inner:   inner,
		socks:   socks,
		conns:   make(chan net.Conn),
		done:    make(chan struct{}),
		pending: make(map[net.Conn]struct{}),
	}
	go l.acceptLoop()
	return l
}

func (l *Listener) acceptLoop() {
	var delay time.Duration // backoff after a temporary Accept error
	for {
		c, err := l.inner.Accept()
		if err != nil {
			// Temporary errors (e.g. EMFILE/ENFILE — out of file descriptors)
			// are transient: back off and keep serving, mirroring the retry
			// http.Server.Serve does, instead of taking the whole line offline.
			if ne, ok := err.(net.Error); ok && ne.Temporary() { //nolint:staticcheck // Temporary() is the accept-retry signal
				if delay == 0 {
					delay = 5 * time.Millisecond
				} else if delay *= 2; delay > time.Second {
					delay = time.Second
				}
				select {
				case <-time.After(delay):
					continue
				case <-l.done:
					return
				}
			}
			// Inner listener is gone (closed or fatal error): unblock Accept.
			_ = l.Close()
			return
		}
		delay = 0
		go l.sniff(c)
	}
}

// sniff peeks the first byte and routes the connection. A client that connects
// and never sends is held here (as it would be inside http.Server) until it
// sends, disconnects, or the listener closes.
func (l *Listener) sniff(c net.Conn) {
	if !l.track(c) {
		_ = c.Close()
		return
	}
	br := bufio.NewReader(c)
	b, err := br.Peek(1)
	l.untrack(c)
	if err != nil {
		_ = c.Close()
		return
	}
	sc := &conn{Conn: c, r: br}
	if b[0] == 0x05 {
		l.socks(sc)
		return
	}
	select {
	case l.conns <- sc:
	case <-l.done:
		_ = c.Close()
	}
}

// Accept returns the next non-SOCKS5 connection (net.Listener).
func (l *Listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close closes the inner listener and any connections still being sniffed.
// Safe to call more than once (http.Server.Shutdown and engine cleanup both do).
func (l *Listener) Close() error {
	var err error
	l.once.Do(func() {
		close(l.done)
		err = l.inner.Close()
		l.mu.Lock()
		for c := range l.pending {
			_ = c.Close()
		}
		l.pending = nil
		l.mu.Unlock()
	})
	return err
}

// Addr returns the inner listener's address (net.Listener).
func (l *Listener) Addr() net.Addr { return l.inner.Addr() }

// track registers c for cleanup on Close; false if the listener already closed.
func (l *Listener) track(c net.Conn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending == nil {
		return false
	}
	l.pending[c] = struct{}{}
	return true
}

func (l *Listener) untrack(c net.Conn) {
	l.mu.Lock()
	if l.pending != nil {
		delete(l.pending, c)
	}
	l.mu.Unlock()
}

// conn replays the sniffed byte(s) before reading from the socket, and
// preserves TCP half-close for tunnel piping.
type conn struct {
	net.Conn
	r *bufio.Reader
}

func (c *conn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *conn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
