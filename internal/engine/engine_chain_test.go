package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// TestChainCascadesThroughBothHops proves traffic really traverses every hop:
// hop 2's SOCKS5 control connection is dialed through hop 1, so both listeners
// must see accepts.
func TestChainCascadesThroughBothHops(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "via-chain")
	}))
	defer target.Close()

	addr1, ln1 := startSOCKS5(t, nil)
	addr2, ln2 := startSOCKS5(t, nil)
	hop1 := socksUpstream(addr1, "", "")
	hop1.ID = "hop1"
	hop2 := socksUpstream(addr2, "", "")
	hop2.ID = "hop2"

	chain := config.UpstreamConfig{
		ID:      "chain",
		Type:    config.UpstreamChain,
		Members: []config.UpstreamConfig{hop1, hop2},
	}
	_, proxyURL := startEngine(t, chain, nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via chain proxy: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "via-chain" {
		t.Fatalf("body = %q, want via-chain", body)
	}
	if ln1.accepts.Load() == 0 {
		t.Error("hop 1 saw no traffic; the chain did not cascade through it")
	}
	if ln2.accepts.Load() == 0 {
		t.Error("hop 2 saw no traffic; the chain did not reach the exit hop")
	}
}

// TestChainEgressNICBindsFirstHop: a chain-level egress IP is applied to the
// first hop's outbound bind. Binding to 127.0.0.1 (where the hops live) must
// still work end to end, proving the override is wired and valid.
func TestChainEgressNICBindsFirstHop(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "via-chain-nic")
	}))
	defer target.Close()

	addr1, ln1 := startSOCKS5(t, nil)
	addr2, _ := startSOCKS5(t, nil)
	hop1 := socksUpstream(addr1, "", "")
	hop1.ID = "hop1"
	hop2 := socksUpstream(addr2, "", "")
	hop2.ID = "hop2"

	chain := config.UpstreamConfig{
		ID:      "chain",
		Type:    config.UpstreamChain,
		LocalIP: "127.0.0.1", // chain-level egress NIC → pins hop 1's bind
		Members: []config.UpstreamConfig{hop1, hop2},
	}
	_, proxyURL := startEngine(t, chain, nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via chain proxy with egress NIC: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "via-chain-nic" {
		t.Fatalf("body = %q, want via-chain-nic", body)
	}
	if ln1.accepts.Load() == 0 {
		t.Error("first hop saw no traffic; egress bind may have broken the chain")
	}
}

// TestChainSingleHopPrefix builds a one-hop chain and dials directly through it,
// exactly as a hop-0 cumulative speed probe does (BuildUpstream + dial, bypassing
// the ≥2-hop config validation that a saved chain requires).
func TestChainSingleHopPrefix(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "one-hop")
	}))
	defer target.Close()

	addr1, ln1 := startSOCKS5(t, nil)
	hop1 := socksUpstream(addr1, "", "")
	hop1.ID = "hop1"
	chain := config.UpstreamConfig{
		ID:      "chain",
		Type:    config.UpstreamChain,
		Members: []config.UpstreamConfig{hop1}, // single-member prefix
	}
	up, err := BuildUpstream(chain)
	if err != nil {
		t.Fatalf("BuildUpstream one-hop chain: %v", err)
	}
	if conn, ok := up.(core.Connector); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := conn.Connect(ctx); err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer conn.Close()
	}
	client := &http.Client{Transport: &http.Transport{DialContext: up.DialContext}, Timeout: 5 * time.Second}
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET through one-hop chain: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "one-hop" {
		t.Fatalf("body = %q, want one-hop", body)
	}
	if ln1.accepts.Load() == 0 {
		t.Error("hop saw no traffic")
	}
}

// TestChainFirstHopDownFails: with the first hop unreachable the whole chain is
// unusable (串联 fail-fast), unlike a group.
func TestChainFirstHopDownFails(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer target.Close()

	dead := freePort(t)
	addr2, _ := startSOCKS5(t, nil)
	hop1 := config.UpstreamConfig{ID: "dead", Type: "socks5", Host: "127.0.0.1", Port: dead}
	hop2 := socksUpstream(addr2, "", "")
	hop2.ID = "hop2"

	chain := config.UpstreamConfig{
		ID:      "chain",
		Type:    config.UpstreamChain,
		Members: []config.UpstreamConfig{hop1, hop2},
	}
	_, proxyURL := startEngine(t, chain, nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL) // plain HTTP -> 502 response
	if err != nil {
		return // some clients surface the failure as an error; acceptable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 when the first hop is down", resp.StatusCode)
	}
}

// TestChainEgressNICPropagatesIntoFirstHopGroup: when the first hop is a line
// group, the chain-level egress IP must reach the group's locally-dialed
// members (the group config itself has no dialer). Binding to 127.0.0.1 must
// work end to end, and the override must not mutate the stored config.
func TestChainEgressNICPropagatesIntoFirstHopGroup(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "via-group-nic")
	}))
	defer target.Close()

	addr1, ln1 := startSOCKS5(t, nil)
	addr2, _ := startSOCKS5(t, nil)
	member := socksUpstream(addr1, "", "")
	member.ID = "g-member"
	hop2 := socksUpstream(addr2, "", "")
	hop2.ID = "hop2"

	chain := config.UpstreamConfig{
		ID:      "chain",
		Type:    config.UpstreamChain,
		LocalIP: "127.0.0.1", // must reach g-member's outbound bind
		Members: []config.UpstreamConfig{
			{ID: "g1", Type: config.UpstreamGroup, Members: []config.UpstreamConfig{member}},
			hop2,
		},
	}
	_, proxyURL := startEngine(t, chain, nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via chain with grouped first hop: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "via-group-nic" {
		t.Fatalf("body = %q, want via-group-nic", body)
	}
	if ln1.accepts.Load() == 0 {
		t.Error("group member saw no traffic; NIC override may have broken the chain")
	}
	if got := chain.Members[0].Members[0].LocalIP; got != "" {
		t.Errorf("stored member config mutated: LocalIP = %q, want empty", got)
	}
}
