package upstream

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// fakeUp is a scriptable member upstream for group tests.
type fakeUp struct {
	name  string
	fail  atomic.Bool
	delay time.Duration
	dials atomic.Int64

	connectErr  error
	connects    atomic.Int64
	closes      atomic.Int64
	cancelled   atomic.Bool
	isConnector bool
}

func (f *fakeUp) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	f.dials.Add(1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			f.cancelled.Store(true)
			return nil, ctx.Err()
		}
	}
	if f.fail.Load() {
		return nil, errors.New(f.name + " down")
	}
	c1, c2 := net.Pipe()
	go func() { _, _ = c2.Read(make([]byte, 1)) }()
	return c1, nil
}

func (f *fakeUp) Name() string { return f.name }
func (f *fakeUp) Type() string { return "fake" }
func (f *fakeUp) Check(ctx context.Context) error {
	_, err := f.DialContext(ctx, "tcp", "x")
	return err
}

// fakeConnector adds core.Connector to fakeUp.
type fakeConnector struct{ *fakeUp }

func (f fakeConnector) Connect(ctx context.Context) error { f.connects.Add(1); return f.connectErr }
func (f fakeConnector) Close() error                      { f.closes.Add(1); return nil }

func mustGroup(t *testing.T, strategy string, members ...core.Upstream) *Group {
	t.Helper()
	g, err := NewGroup("g", strategy, members)
	if err != nil {
		t.Fatalf("NewGroup: %v", err)
	}
	return g
}

func TestGroupFailover(t *testing.T) {
	a := &fakeUp{name: "a"}
	b := &fakeUp{name: "b"}
	a.fail.Store(true)
	g := mustGroup(t, config.StrategyFailover, a, b)

	conn, err := g.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.Close()
	if a.dials.Load() != 1 || b.dials.Load() != 1 {
		t.Fatalf("dials a=%d b=%d, want 1/1", a.dials.Load(), b.dials.Load())
	}

	// a is now in cooldown: the next dial should go straight to b.
	conn, err = g.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	conn.Close()
	if a.dials.Load() != 1 {
		t.Fatalf("a redialed during cooldown (dials=%d)", a.dials.Load())
	}
}

func TestGroupFailoverAllDown(t *testing.T) {
	a := &fakeUp{name: "a"}
	b := &fakeUp{name: "b"}
	a.fail.Store(true)
	b.fail.Store(true)
	g := mustGroup(t, config.StrategyFailover, a, b)

	_, err := g.DialContext(context.Background(), "tcp", "example.com:80")
	if err == nil {
		t.Fatal("expected error when all members are down")
	}
}

func TestGroupRoundRobinRotates(t *testing.T) {
	a := &fakeUp{name: "a"}
	b := &fakeUp{name: "b"}
	g := mustGroup(t, config.StrategyRoundRobin, a, b)

	for i := 0; i < 4; i++ {
		conn, err := g.DialContext(context.Background(), "tcp", "example.com:80")
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		conn.Close()
	}
	if a.dials.Load() != 2 || b.dials.Load() != 2 {
		t.Fatalf("dials a=%d b=%d, want 2/2", a.dials.Load(), b.dials.Load())
	}
}

func TestGroupRaceFastestWins(t *testing.T) {
	slow := &fakeUp{name: "slow", delay: 2 * time.Second}
	fast := &fakeUp{name: "fast", delay: 10 * time.Millisecond}
	// slow is first, so it gets the stagger head start — fast must still win.
	g := mustGroup(t, config.StrategyRace, slow, fast)

	start := time.Now()
	conn, err := g.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("race dial: %v", err)
	}
	conn.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("race took %v, want well under the slow member's 2s", elapsed)
	}
}

func TestGroupRaceCancelsLosers(t *testing.T) {
	// Both members are launched (winner's delay exceeds the stagger), then the
	// winner returns first. The still-in-flight loser must be cancelled promptly,
	// not left running to its own long timeout.
	winner := &fakeUp{name: "winner", delay: 300 * time.Millisecond}
	loser := &fakeUp{name: "loser", delay: 5 * time.Second}
	g := mustGroup(t, config.StrategyRace, winner, loser)

	conn, err := g.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("race dial: %v", err)
	}
	conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !loser.cancelled.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !loser.cancelled.Load() {
		t.Fatal("losing dial was not cancelled promptly after the winner returned")
	}
}

func TestGroupRaceFailedMemberLaunchesNext(t *testing.T) {
	a := &fakeUp{name: "a"}
	a.fail.Store(true)
	b := &fakeUp{name: "b"}
	g := mustGroup(t, config.StrategyRace, a, b)

	conn, err := g.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("race dial: %v", err)
	}
	conn.Close()
}

func TestGroupConnectPartialFailureIsOK(t *testing.T) {
	okUp := &fakeUp{name: "ok", isConnector: true}
	badUp := &fakeUp{name: "bad", isConnector: true, connectErr: errors.New("auth failed")}
	g := mustGroup(t, config.StrategyFailover, fakeConnector{badUp}, fakeConnector{okUp})

	if err := g.Connect(context.Background()); err != nil {
		t.Fatalf("connect with one healthy member should succeed, got %v", err)
	}
	// The failed member starts in cooldown, so dials go to the healthy one.
	conn, err := g.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.Close()
	if badUp.dials.Load() != 0 {
		t.Fatalf("dialed the member whose Connect failed")
	}
}

func TestGroupConnectAllFail(t *testing.T) {
	a := &fakeUp{name: "a", isConnector: true, connectErr: errors.New("down")}
	b := &fakeUp{name: "b", isConnector: true, connectErr: errors.New("down")}
	g := mustGroup(t, config.StrategyFailover, fakeConnector{a}, fakeConnector{b})
	if err := g.Connect(context.Background()); err == nil {
		t.Fatal("expected error when every connector member fails")
	}
}

func TestGroupCloseClosesAllConnectors(t *testing.T) {
	a := &fakeUp{name: "a", isConnector: true}
	b := &fakeUp{name: "b", isConnector: true}
	g := mustGroup(t, config.StrategyFailover, fakeConnector{a}, fakeConnector{b})
	_ = g.Close()
	if a.closes.Load() != 1 || b.closes.Load() != 1 {
		t.Fatalf("closes a=%d b=%d, want 1/1", a.closes.Load(), b.closes.Load())
	}
}

func TestGroupCheckAnySuccess(t *testing.T) {
	a := &fakeUp{name: "a"}
	b := &fakeUp{name: "b"}
	a.fail.Store(true)
	g := mustGroup(t, config.StrategyFailover, a, b)
	if err := g.Check(context.Background()); err != nil {
		t.Fatalf("check should succeed with one healthy member: %v", err)
	}
	a.fail.Store(true)
	b.fail.Store(true)
	g2 := mustGroup(t, config.StrategyFailover, a, b)
	if err := g2.Check(context.Background()); err == nil {
		t.Fatal("check should fail when every member fails")
	}
}
