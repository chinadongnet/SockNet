package upstream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// chainDialTimeout bounds a whole-chain dial when the caller passes no deadline.
// A chain performs one handshake per hop, so its ceiling is larger than a single
// upstream's.
const chainDialTimeout = 30 * time.Second

// Chain cascades several upstreams into a single tunnel: traffic exits through
// hop 1, then hop 2, … then hop N. Each hop was built at construction time with
// the previous hop as its forward dialer (see engine.buildUpstreamVia), so the
// cascade is already wired and DialContext only needs to delegate to the last
// hop. Being a串联 (series) link, a Chain fails as a whole if any hop is down —
// the opposite of a Group's tolerant, parallel semantics.
type Chain struct {
	name string
	hops []core.Upstream // ordered hop 1..N; hops[len-1] is the exit
}

// NewChain builds a chain from its already-wired hops (hop[i] dials through
// hop[i-1]). It needs at least one hop.
func NewChain(name string, hops []core.Upstream) (*Chain, error) {
	if len(hops) == 0 {
		return nil, errors.New("chain needs at least one hop")
	}
	return &Chain{name: name, hops: hops}, nil
}

func (c *Chain) Name() string { return c.name }
func (c *Chain) Type() string { return config.UpstreamChain }

// Hops exposes the ordered hops (read-only use; do not mutate).
func (c *Chain) Hops() []core.Upstream { return c.hops }

// DialContext dials through the whole chain by delegating to the exit hop, whose
// transport already runs over every earlier hop.
func (c *Chain) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, chainDialTimeout)
		defer cancel()
	}
	return c.hops[len(c.hops)-1].DialContext(ctx, network, address)
}

// Check proves the whole chain reaches the internet end to end.
func (c *Chain) Check(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, chainDialTimeout)
		defer cancel()
	}
	conn, err := c.DialContext(ctx, "tcp", checkTarget)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// Connect establishes each session-based hop in order (hop 1 first, since later
// hops handshake through it). If any hop fails, the already-established hops are
// torn down in reverse and the failure is returned — a chain is only usable when
// every link is up.
func (c *Chain) Connect(ctx context.Context) error {
	for i, h := range c.hops {
		conn, ok := h.(core.Connector)
		if !ok {
			continue // stateless hop (e.g. SOCKS5): nothing to establish
		}
		if err := conn.Connect(ctx); err != nil {
			c.closeUpTo(i)
			return fmt.Errorf("第%d跳 %s: %w", i+1, h.Name(), err)
		}
	}
	return nil
}

// Close tears down every connector hop in reverse order.
func (c *Chain) Close() error {
	return c.closeUpTo(len(c.hops))
}

// closeUpTo closes hops[0:n) in reverse order.
func (c *Chain) closeUpTo(n int) error {
	var errs []error
	for i := n - 1; i >= 0; i-- {
		if conn, ok := c.hops[i].(core.Connector); ok {
			if err := conn.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// VerifiesHostKey reports whether every SSH hop verifies its host key, so the
// engine's MITM warning fires if any hop skips verification.
func (c *Chain) VerifiesHostKey() bool {
	for _, h := range c.hops {
		if hv, ok := h.(interface{ VerifiesHostKey() bool }); ok && !hv.VerifiesHostKey() {
			return false
		}
	}
	return true
}

// Hop wraps an upstream as the labelled forward dialer for the next hop, so a
// dial failure deep in the chain reports which hop broke.
func Hop(idx int, up core.Upstream) core.Dialer {
	return hopDialer{idx: idx, up: up}
}

type hopDialer struct {
	idx int // 1-based hop position
	up  core.Upstream
}

func (h hopDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := h.up.DialContext(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("第%d跳 %s: %w", h.idx, h.up.Name(), err)
	}
	return conn, nil
}

var (
	_ core.Upstream  = (*Chain)(nil)
	_ core.Connector = (*Chain)(nil)
	// Chain intentionally does NOT implement core.PacketDialer: UDP cannot be
	// carried across a proxy chain (see socks5_udp.go). TUN mode falls back to
	// DNS-over-TCP for a chain upstream.
)
