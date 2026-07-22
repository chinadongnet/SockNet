package stats

import (
	"net"
	"sync/atomic"
)

// Direction distinguishes which byte counter a Conn feeds.
type Direction int

const (
	// DirUp counts bytes read from the client (destined for the upstream).
	DirUp Direction = iota
	// DirDown counts bytes read from the upstream (destined for the client).
	DirDown
)

// Conn wraps a net.Conn and adds the bytes it transfers to the Stats counters.
// A single Conn attributes Read bytes to one direction; wrap the client side as
// DirUp and the upstream side as DirDown so a copy in either direction lands in
// the right bucket.
type Conn struct {
	net.Conn
	stats *Stats
	dir   Direction
	// extra is an optional second counter fed the same bytes, used by the
	// detail log to attribute traffic to a single connection. A Conn carries
	// exactly one direction, so one counter suffices. nil when not recording.
	extra *atomic.Int64
}

// WrapConn returns a counting wrapper around c. Reads are attributed to dir.
func WrapConn(c net.Conn, s *Stats, dir Direction) *Conn {
	return &Conn{Conn: c, stats: s, dir: dir}
}

// WrapConnCounted is WrapConn plus a per-connection counter (may be nil).
func WrapConnCounted(c net.Conn, s *Stats, dir Direction, extra *atomic.Int64) *Conn {
	return &Conn{Conn: c, stats: s, dir: dir, extra: extra}
}

// SetExtra attaches the per-connection counter after construction, for protocols
// (SOCKS5) whose target — and therefore detail record — is only known once the
// handshake has been read off the connection. Call it before the connection is
// handed to concurrent copiers; the goroutine start orders this write ahead of
// their reads. Handshake bytes read before this call are deliberately excluded.
func (c *Conn) SetExtra(extra *atomic.Int64) { c.extra = extra }

func (c *Conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		if c.dir == DirUp {
			c.stats.AddUp(int64(n))
		} else {
			c.stats.AddDown(int64(n))
		}
		if c.extra != nil {
			c.extra.Add(int64(n))
		}
	}
	return n, err
}

// CloseWrite exposes half-close when the underlying conn supports it (TCP does),
// letting the proxy signal EOF to one side while still reading the other.
func (c *Conn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
