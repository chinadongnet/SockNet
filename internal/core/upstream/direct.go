package upstream

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/chinadong/socknet/internal/core"
)

// Direct dials targets straight from the local machine with no upstream proxy,
// optionally binding to a specific local NIC address — which lets a multi-homed
// host publish each interface's network as its own proxy line. Note: unlike
// SOCKS5, this resolves domain names locally.
type Direct struct {
	dialer  *net.Dialer
	localIP net.IP // optional egress bind address (nil = OS default)
}

// NewDirect returns a Direct upstream with the given egress bind IP ("" = let
// the OS choose) and dial timeout.
func NewDirect(localIP string, dialTimeout time.Duration) *Direct {
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	ip := net.ParseIP(localIP) // nil when unset/invalid; Validate rejects invalid earlier
	return &Direct{
		dialer:  &net.Dialer{Timeout: dialTimeout, LocalAddr: localTCPAddr(ip)},
		localIP: ip,
	}
}

func (d *Direct) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialer.DialContext(ctx, network, address)
}

func (d *Direct) Name() string { return "direct" }
func (d *Direct) Type() string { return "direct" }

// Check proves the (optionally NIC-bound) egress actually reaches the internet
// by dialing a well-known target — meaningful when LocalIP pins an interface.
func (d *Direct) Check(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.dialer.Timeout)
		defer cancel()
	}
	conn, err := d.DialContext(ctx, "tcp", checkTarget)
	if err != nil {
		return fmt.Errorf("direct egress: %w", err)
	}
	_ = conn.Close()
	return nil
}

// ListenPacket opens a local UDP socket (implements core.PacketDialer), bound to
// the egress IP when one is configured; the address parameter is the flow
// destination and needs no pre-binding here.
func (d *Direct) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	var lc net.ListenConfig
	local := ""
	if d.localIP != nil {
		local = net.JoinHostPort(d.localIP.String(), "0")
	}
	return lc.ListenPacket(ctx, network, local)
}

var (
	_ core.Upstream     = (*Direct)(nil)
	_ core.PacketDialer = (*Direct)(nil)
)
