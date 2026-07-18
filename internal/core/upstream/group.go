package upstream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// memberCooldown is how long a member is deprioritized after a failed dial, so
// failover/round-robin stop hammering a dead line while still retrying it as a
// last resort.
const memberCooldown = 15 * time.Second

// raceStagger is the head start each earlier member gets in race mode before
// the next one is launched (happy-eyeballs style: prefer earlier members, but
// don't wait for them to time out).
const raceStagger = 250 * time.Millisecond

// Group is an upstream backed by several member upstreams. Depending on the
// strategy it fails over between them, races them per connection, or rotates
// them round-robin for load balancing. To callers it is just another Dialer,
// so it slots into the HTTP proxy and the TUN stack unchanged.
type Group struct {
	name     string
	strategy string
	members  []core.Upstream

	rr atomic.Uint64 // round-robin counter

	mu        sync.Mutex
	downUntil []time.Time // per-member cooldown expiry after a failure
}

// NewGroup builds a Group over the given members. strategy is one of the
// config.Strategy* constants; empty means failover.
func NewGroup(name, strategy string, members []core.Upstream) (*Group, error) {
	if len(members) == 0 {
		return nil, errors.New("group: needs at least one member")
	}
	if strategy == "" {
		strategy = config.DefaultStrategy
	}
	switch strategy {
	case config.StrategyFailover, config.StrategyRace, config.StrategyRoundRobin:
	default:
		return nil, fmt.Errorf("group: unsupported strategy %q", strategy)
	}
	return &Group{
		name:      name,
		strategy:  strategy,
		members:   members,
		downUntil: make([]time.Time, len(members)),
	}, nil
}

func (g *Group) Name() string { return g.name }
func (g *Group) Type() string { return config.UpstreamGroup }

// Strategy returns the group's configured strategy.
func (g *Group) Strategy() string { return g.strategy }

// DialContext dials through the members according to the strategy.
func (g *Group) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	switch g.strategy {
	case config.StrategyRace:
		return g.dialRace(ctx, network, address)
	case config.StrategyRoundRobin:
		start := int(g.rr.Add(1) % uint64(len(g.members)))
		return g.dialSequential(ctx, network, address, start)
	default: // failover
		return g.dialSequential(ctx, network, address, 0)
	}
}

// dialSequential tries members one at a time in health-aware order starting at
// start, marking failures down and returning the first success.
func (g *Group) dialSequential(ctx context.Context, network, address string, start int) (net.Conn, error) {
	var errs []error
	for _, i := range g.order(start) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn, err := g.members[i].DialContext(ctx, network, address)
		if err == nil {
			g.markUp(i)
			return conn, nil
		}
		g.markDown(i)
		errs = append(errs, fmt.Errorf("%s: %w", g.members[i].Name(), err))
	}
	return nil, fmt.Errorf("group %s: all members failed: %w", g.name, errors.Join(errs...))
}

// dialRace launches dials through the members with a small stagger between
// launches and returns the first connection that succeeds; late winners are
// closed. Member order still matters: earlier (healthy) members get a head
// start, so a fast primary wins without paying for a full fan-out.
func (g *Group) dialRace(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	order := g.order(0)

	type result struct {
		conn net.Conn
		err  error
		idx  int
	}
	ch := make(chan result, len(order))
	launch := func(i int) {
		go func() {
			conn, err := g.members[i].DialContext(ctx, network, address)
			ch <- result{conn, err, i}
		}()
	}
	// drain collects and closes any late-established connections in the
	// background so they are not leaked. The caller cancels the context FIRST so
	// the losing dials unwind immediately (rather than hanging to their own
	// timeout) instead of only after this loop has received them all.
	drain := func(remaining int) {
		go func() {
			for j := 0; j < remaining; j++ {
				if late := <-ch; late.conn != nil {
					_ = late.conn.Close()
				}
			}
		}()
	}

	launched, finished := 0, 0
	var errs []error
	stagger := time.NewTimer(0) // fires immediately: launch the first member now
	defer stagger.Stop()
	for {
		var timerC <-chan time.Time
		if launched < len(order) {
			timerC = stagger.C
		}
		select {
		case <-timerC:
			launch(order[launched])
			launched++
			stagger.Reset(raceStagger)
		case r := <-ch:
			finished++
			if r.err == nil {
				g.markUp(r.idx)
				cancel() // cancel the losing dials now; the winner is already established
				drain(launched - finished)
				return r.conn, nil
			}
			g.markDown(r.idx)
			errs = append(errs, fmt.Errorf("%s: %w", g.members[r.idx].Name(), r.err))
			if finished == len(order) {
				cancel()
				return nil, fmt.Errorf("group %s: all members failed: %w", g.name, errors.Join(errs...))
			}
			// A member just failed: launch the next one immediately instead of
			// waiting out the stagger.
			if launched < len(order) {
				stagger.Reset(0)
			}
		case <-ctx.Done():
			// Caller cancelled; propagate cancellation and drain what was launched.
			cancel()
			drain(launched - finished)
			return nil, ctx.Err()
		}
	}
}

// order returns member indices rotated to begin at start, with members in
// failure cooldown moved to the back (still tried as a last resort).
func (g *Group) order(start int) []int {
	n := len(g.members)
	now := time.Now()
	g.mu.Lock()
	healthy := make([]int, 0, n)
	var cooling []int
	for k := 0; k < n; k++ {
		i := (start + k) % n
		if now.Before(g.downUntil[i]) {
			cooling = append(cooling, i)
		} else {
			healthy = append(healthy, i)
		}
	}
	g.mu.Unlock()
	return append(healthy, cooling...)
}

func (g *Group) markDown(i int) {
	g.mu.Lock()
	g.downUntil[i] = time.Now().Add(memberCooldown)
	g.mu.Unlock()
}

func (g *Group) markUp(i int) {
	g.mu.Lock()
	g.downUntil[i] = time.Time{}
	g.mu.Unlock()
}

// Check probes all members concurrently and succeeds if any member is usable.
func (g *Group) Check(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan error, len(g.members))
	for i, m := range g.members {
		go func(i int, m core.Upstream) {
			err := m.Check(ctx)
			if err == nil {
				g.markUp(i)
			} else {
				g.markDown(i)
				err = fmt.Errorf("%s: %w", m.Name(), err)
			}
			ch <- err
		}(i, m)
	}
	var errs []error
	for range g.members {
		err := <-ch
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	return fmt.Errorf("group %s: no usable member: %w", g.name, errors.Join(errs...))
}

// Connect establishes the sessions of all connector members (e.g. SSH)
// concurrently. It succeeds if at least one member is usable — a dead member
// only degrades the group, it must not prevent startup (that is the point of
// failover). Members whose Connect fails start in cooldown.
func (g *Group) Connect(ctx context.Context) error {
	type outcome struct {
		idx int
		err error
	}
	ch := make(chan outcome)
	connectors := 0
	for i, m := range g.members {
		if conn, ok := m.(core.Connector); ok {
			connectors++
			go func(i int, conn core.Connector) {
				ch <- outcome{i, conn.Connect(ctx)}
			}(i, conn)
		}
	}
	if connectors == 0 {
		return nil // all members are stateless (e.g. SOCKS5); nothing to establish
	}
	var errs []error
	for j := 0; j < connectors; j++ {
		o := <-ch
		if o.err != nil {
			g.markDown(o.idx)
			errs = append(errs, fmt.Errorf("%s: %w", g.members[o.idx].Name(), o.err))
		}
	}
	// Only fail startup if every member is a connector and all of them failed.
	if len(errs) == connectors && connectors == len(g.members) {
		return fmt.Errorf("group %s: all members failed to connect: %w", g.name, errors.Join(errs...))
	}
	return nil
}

// Close tears down all connector members.
func (g *Group) Close() error {
	var errs []error
	for _, m := range g.members {
		if conn, ok := m.(core.Connector); ok {
			if err := conn.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// ListenPacket provides UDP through the first member (in strategy order) that
// supports it, so global-mode UDP keeps working behind a group.
func (g *Group) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	start := 0
	if g.strategy == config.StrategyRoundRobin {
		start = int(g.rr.Add(1) % uint64(len(g.members)))
	}
	var errs []error
	supported := false
	for _, i := range g.order(start) {
		pd, ok := g.members[i].(core.PacketDialer)
		if !ok {
			continue
		}
		supported = true
		pc, err := pd.ListenPacket(ctx, network, address)
		if err == nil {
			return pc, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", g.members[i].Name(), err))
	}
	if !supported {
		return nil, errors.New("group: no member supports UDP")
	}
	return nil, fmt.Errorf("group %s: udp failed on all capable members: %w", g.name, errors.Join(errs...))
}

// VerifiesHostKey reports whether every SSH member verifies its host key, so
// the engine's MITM warning fires if any member skips verification.
func (g *Group) VerifiesHostKey() bool {
	for _, m := range g.members {
		if hv, ok := m.(interface{ VerifiesHostKey() bool }); ok && !hv.VerifiesHostKey() {
			return false
		}
	}
	return true
}

var (
	_ core.Upstream  = (*Group)(nil)
	_ core.Connector = (*Group)(nil)
)
