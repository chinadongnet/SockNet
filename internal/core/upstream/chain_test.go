package upstream

import (
	"context"
	"errors"
	"testing"

	"github.com/chinadong/socknet/internal/core"
)

func TestChainDialsThroughLastHop(t *testing.T) {
	h1 := &fakeUp{name: "h1"}
	h2 := &fakeUp{name: "h2"}
	h3 := &fakeUp{name: "h3"}
	c, err := NewChain("c", []core.Upstream{h1, h2, h3})
	if err != nil {
		t.Fatalf("NewChain: %v", err)
	}
	conn, err := c.DialContext(context.Background(), "tcp", "example.com:80")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	_ = conn.Close()
	// The cascade is wired at construction; Chain.DialContext only touches the
	// exit hop (earlier hops carry it via the exit hop's own transport).
	if h3.dials.Load() != 1 {
		t.Errorf("exit hop dials = %d, want 1", h3.dials.Load())
	}
	if h1.dials.Load() != 0 || h2.dials.Load() != 0 {
		t.Errorf("non-exit hops should not be dialed directly (h1=%d h2=%d)", h1.dials.Load(), h2.dials.Load())
	}
}

func TestChainConnectsEveryHopAndClosesReverse(t *testing.T) {
	h1 := fakeConnector{&fakeUp{name: "h1"}}
	h2 := fakeConnector{&fakeUp{name: "h2"}}
	c, _ := NewChain("c", []core.Upstream{h1, h2})
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if h1.connects.Load() != 1 || h2.connects.Load() != 1 {
		t.Errorf("both hops should connect (h1=%d h2=%d)", h1.connects.Load(), h2.connects.Load())
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if h1.closes.Load() != 1 || h2.closes.Load() != 1 {
		t.Errorf("both hops should close (h1=%d h2=%d)", h1.closes.Load(), h2.closes.Load())
	}
}

func TestChainConnectFailureClosesEstablishedHops(t *testing.T) {
	h1 := fakeConnector{&fakeUp{name: "h1"}}
	h2 := fakeConnector{&fakeUp{name: "h2", connectErr: errors.New("boom")}}
	h3 := fakeConnector{&fakeUp{name: "h3"}}
	c, _ := NewChain("c", []core.Upstream{h1, h2, h3})
	err := c.Connect(context.Background())
	if err == nil {
		t.Fatal("expected Connect to fail when a hop fails")
	}
	// hop 1 was established, so it must be torn down; hop 3 was never reached.
	if h1.closes.Load() != 1 {
		t.Errorf("established hop h1 should be closed, closes=%d", h1.closes.Load())
	}
	if h3.connects.Load() != 0 {
		t.Errorf("h3 must not be connected after an earlier hop failed, connects=%d", h3.connects.Load())
	}
}

func TestChainDoesNotImplementPacketDialer(t *testing.T) {
	c, _ := NewChain("c", []core.Upstream{&fakeUp{name: "h1"}, &fakeUp{name: "h2"}})
	if _, ok := any(c).(core.PacketDialer); ok {
		t.Fatal("Chain must not implement PacketDialer (UDP cannot cross a chain)")
	}
}

// verifyHostKeyer is a fakeUp variant reporting host-key verification state.
type verifyHostKeyer struct {
	*fakeUp
	verifies bool
}

func (v verifyHostKeyer) VerifiesHostKey() bool { return v.verifies }

func TestChainVerifiesHostKey(t *testing.T) {
	ok := verifyHostKeyer{&fakeUp{name: "ok"}, true}
	bad := verifyHostKeyer{&fakeUp{name: "bad"}, false}

	c1, _ := NewChain("c", []core.Upstream{ok, ok})
	if !c1.VerifiesHostKey() {
		t.Error("chain of verifying hops should verify")
	}
	c2, _ := NewChain("c", []core.Upstream{ok, bad})
	if c2.VerifiesHostKey() {
		t.Error("chain with an unverified hop should report false")
	}
}

func TestNewChainRejectsEmpty(t *testing.T) {
	if _, err := NewChain("c", nil); err == nil {
		t.Fatal("expected error for a chain with no hops")
	}
}
