package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// chainCfg builds a config with two plain lines (ssh + socks5) and a chain line
// that cascades through them.
func chainCfg() Config {
	c := validCfg() // instance 0: socks5 "u1"
	ssh := validInstance()
	ssh.ID = "u-ssh"
	ssh.Name = "ssh-hop"
	ssh.Listen.Port = 19100
	ssh.Upstream = UpstreamConfig{ID: "u-ssh", Type: UpstreamSSH, Host: "server", Port: 22, Username: "root", Password: "pw"}

	chain := DefaultInstance(2)
	chain.ID = "c1"
	chain.Name = "chain"
	chain.Listen.Port = 19101
	chain.Upstream = UpstreamConfig{ID: "c1", Type: UpstreamChain, MemberIDs: []string{"u-ssh", c.Instances[0].ID}}

	c.Instances = append(c.Instances, ssh, chain)
	return c
}

func TestValidate_Chain_OK(t *testing.T) {
	if err := chainCfg().Validate(); err != nil {
		t.Fatalf("expected valid chain config, got %v", err)
	}
}

func TestValidate_Chain_Errors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"single hop", func(c *Config) { c.Instances[2].Upstream.MemberIDs = []string{"u-ssh"} }},
		{"no hops", func(c *Config) { c.Instances[2].Upstream.MemberIDs = nil }},
		{"unknown hop", func(c *Config) { c.Instances[2].Upstream.MemberIDs = []string{"u-ssh", "nope"} }},
		{"self reference", func(c *Config) { c.Instances[2].Upstream.MemberIDs = []string{"u-ssh", "c1"} }},
		{"leftover strategy", func(c *Config) { c.Instances[2].Upstream.Strategy = "race" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := chainCfg()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestValidate_Chain_DirectOnlyFirstHop(t *testing.T) {
	c := chainCfg()
	direct := DefaultInstance(3)
	direct.ID = "u-direct"
	direct.Listen.Port = 19102
	direct.Upstream = UpstreamConfig{ID: "u-direct", Type: UpstreamDirect}
	c.Instances = append(c.Instances, direct)

	// direct as the first hop is fine (binds the egress NIC).
	c.Instances[2].Upstream.MemberIDs = []string{"u-direct", "u-ssh"}
	if err := c.Validate(); err != nil {
		t.Fatalf("direct as first hop should be valid, got %v", err)
	}
	// direct as a later hop is rejected.
	c.Instances[2].Upstream.MemberIDs = []string{"u-ssh", "u-direct"}
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for direct as a non-first hop")
	}
}

func TestValidate_Chain_NestedChainRejected(t *testing.T) {
	c := chainCfg()
	// A second chain that lists the first chain as a hop must be rejected.
	c2 := DefaultInstance(3)
	c2.ID = "c2"
	c2.Listen.Port = 19103
	c2.Upstream = UpstreamConfig{ID: "c2", Type: UpstreamChain, MemberIDs: []string{"u-ssh", "c1"}}
	c.Instances = append(c.Instances, c2)
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for a chain hop that is itself a chain")
	}
}

// A chain that references a group that references the chain forms a cycle across
// types; the old "no direct nesting" rule cannot catch this, so a real cycle
// check must.
func TestValidate_Chain_CycleAcrossGroup(t *testing.T) {
	c := chainCfg()
	grp := DefaultInstance(3)
	grp.ID = "g1"
	grp.Listen.Port = 19104
	grp.Upstream = UpstreamConfig{ID: "g1", Type: UpstreamGroup, MemberIDs: []string{"c1"}}
	c.Instances = append(c.Instances, grp)
	// Make the chain route through the group → chain → group → … cycle.
	c.Instances[2].Upstream.MemberIDs = []string{"u-ssh", "g1"}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected a cycle to be detected")
	}
	if !strings.Contains(err.Error(), "环") {
		t.Errorf("error should mention a cycle, got %v", err)
	}
}

func TestResolveInstance_Chain_OrderPreservedAndBypassFirstServer(t *testing.T) {
	c := chainCfg()
	resolved, err := c.ResolveInstance(c.Instances[2])
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	hops := resolved.Upstream.Members
	if len(hops) != 2 {
		t.Fatalf("hops = %d, want 2", len(hops))
	}
	// Order must match MemberIDs: ssh first, then socks5.
	if hops[0].Type != UpstreamSSH || hops[1].Type != UpstreamSOCKS5 {
		t.Errorf("hop order wrong: %s, %s", hops[0].Type, hops[1].Type)
	}
	// Only the first hop's server is dialed from the local machine, so it is the
	// only host that must bypass a TUN route.
	bypass := resolved.Upstream.BypassHosts()
	if len(bypass) != 1 || bypass[0] != "server" {
		t.Errorf("bypass = %v, want [server] (first hop only)", bypass)
	}
}

func TestResolveInstance_Chain_DirectFirstHopBypassesNextServer(t *testing.T) {
	c := chainCfg()
	direct := DefaultInstance(3)
	direct.ID = "u-direct"
	direct.Listen.Port = 19102
	direct.Upstream = UpstreamConfig{ID: "u-direct", Type: UpstreamDirect}
	c.Instances = append(c.Instances, direct)
	c.Instances[2].Upstream.MemberIDs = []string{"u-direct", "u-ssh"}

	resolved, err := c.ResolveInstance(c.Instances[2])
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	// A direct first hop contributes no host; the locally-dialed server is the
	// ssh hop's, so that is what must be bypassed.
	bypass := resolved.Upstream.BypassHosts()
	if len(bypass) != 1 || bypass[0] != "server" {
		t.Errorf("bypass = %v, want [server]", bypass)
	}
}

func TestValidate_Chain_TunAllowedWithNonDirectTerminal(t *testing.T) {
	c := chainCfg()
	direct := DefaultInstance(3)
	direct.ID = "u-direct"
	direct.Listen.Port = 19102
	direct.Upstream = UpstreamConfig{ID: "u-direct", Type: UpstreamDirect}
	c.Instances = append(c.Instances, direct)
	// direct → ssh, terminal is ssh (not direct), so TUN is allowed.
	c.Instances[2].Upstream.MemberIDs = []string{"u-direct", "u-ssh"}
	c.Instances[2].Tun.Enabled = true
	if err := c.Validate(); err != nil {
		t.Fatalf("TUN with a non-direct chain terminal should be valid, got %v", err)
	}
}

// Chain hop credentials must never reach disk: save strips the resolved Members
// tree at every depth.
func TestStore_SaveStripsChainMembers(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	c := chainCfg()
	resolved, err := c.ResolveUpstream(c.Instances[2].Upstream)
	if err != nil {
		t.Fatal(err)
	}
	c.Instances[2].Upstream = resolved
	if len(resolved.Members) == 0 {
		t.Fatal("precondition: members should be resolved before save")
	}
	if err := s.Save(c); err != nil {
		t.Fatalf("save: %v", err)
	}
	// The resolved members array must never reach disk: sealSecrets does not
	// traverse it, so persisting it would write plaintext hop credentials. (The
	// standalone u-ssh line legitimately stores its own secret; the guarantee
	// here is that the chain does not carry a second, unsealed copy.)
	raw, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "\"members\"") {
		t.Error("resolved members array persisted to disk")
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Instances[2].Upstream.Members) != 0 {
		t.Errorf("members reloaded from disk: %+v", got.Instances[2].Upstream.Members)
	}
	if len(got.Instances[2].Upstream.MemberIDs) != 2 {
		t.Errorf("memberIds not persisted: %+v", got.Instances[2].Upstream.MemberIDs)
	}
}
