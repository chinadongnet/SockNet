package upstream

import (
	"context"
	"net"
	"time"

	"github.com/chinadong/socknet/internal/core"
)

// Direct dials targets straight from the local machine with no upstream proxy.
// It exists for testing the HTTP proxy in isolation and as a Phase 2 "bypass"
// route. Note: unlike SOCKS5, this resolves domain names locally.
type Direct struct {
	dialer *net.Dialer
}

// NewDirect returns a Direct upstream with the given dial timeout.
func NewDirect(dialTimeout time.Duration) *Direct {
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	return &Direct{dialer: &net.Dialer{Timeout: dialTimeout}}
}

func (d *Direct) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialer.DialContext(ctx, network, address)
}

func (d *Direct) Name() string { return "direct" }
func (d *Direct) Type() string { return "direct" }

// Check for Direct is a no-op success: there is no upstream to probe.
func (d *Direct) Check(ctx context.Context) error { return nil }

// ListenPacket opens a local UDP socket (implements core.PacketDialer); the
// address parameter is the flow destination and needs no pre-binding here.
func (d *Direct) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	var lc net.ListenConfig
	return lc.ListenPacket(ctx, network, "")
}

var (
	_ core.Upstream     = (*Direct)(nil)
	_ core.PacketDialer = (*Direct)(nil)
)
