package engine

import (
	"testing"
	"time"

	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/core/upstream"
)

// TestConnectTimeoutScalesByHopCount: a chain connects its session hops
// serially, so its connect budget is per-hop × hops; anything else keeps the
// single-upstream budget.
func TestConnectTimeoutScalesByHopCount(t *testing.T) {
	d := upstream.NewDirect("", time.Second)
	if got := ConnectTimeout(d, 20*time.Second); got != 20*time.Second {
		t.Errorf("plain upstream: got %v, want 20s", got)
	}
	chain, err := upstream.NewChain("c", []core.Upstream{d, upstream.NewDirect("", time.Second), upstream.NewDirect("", time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if got := ConnectTimeout(chain, 20*time.Second); got != 60*time.Second {
		t.Errorf("3-hop chain: got %v, want 60s", got)
	}
}
