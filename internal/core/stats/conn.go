package stats

import "net"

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
}

// WrapConn returns a counting wrapper around c. Reads are attributed to dir.
func WrapConn(c net.Conn, s *Stats, dir Direction) *Conn {
	return &Conn{Conn: c, stats: s, dir: dir}
}

func (c *Conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		if c.dir == DirUp {
			c.stats.AddUp(int64(n))
		} else {
			c.stats.AddDown(int64(n))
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
