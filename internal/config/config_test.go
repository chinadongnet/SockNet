package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func validInstance() Instance {
	inst := DefaultInstance(0)
	inst.Upstream = UpstreamConfig{
		ID: "u1", Type: "socks5", Host: "127.0.0.1", Port: 1080,
		Username: "u", Password: "p",
	}
	return inst
}

func validCfg() Config {
	return Config{Version: CurrentVersion, Instances: []Instance{validInstance()}, LogLevel: "info"}
}

func TestValidate_OK(t *testing.T) {
	if err := validCfg().Validate(); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}
}

func TestValidate_InstanceErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Instance)
	}{
		{"bad listen port", func(i *Instance) { i.Listen.Port = 0 }},
		{"port too high", func(i *Instance) { i.Listen.Port = 70000 }},
		{"empty listen host", func(i *Instance) { i.Listen.Host = "" }},
		{"non-ip listen host", func(i *Instance) { i.Listen.Host = "localhost" }},
		{"bad upstream type", func(i *Instance) { i.Upstream.Type = "http" }},
		{"empty upstream host", func(i *Instance) { i.Upstream.Host = "" }},
		{"bad upstream port", func(i *Instance) { i.Upstream.Port = -1 }},
		{"half auth", func(i *Instance) { i.Upstream.Password = "" }},
		{"local auth no user", func(i *Instance) { i.Listen.Auth = &BasicAuth{Password: "x"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validCfg()
			tc.mutate(&c.Instances[0])
			if err := c.Validate(); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestValidate_DisabledDraftAllowed(t *testing.T) {
	// A disabled instance missing credentials (an imported server not yet
	// configured) must not block saving; enabling it surfaces the error.
	c := validCfg()
	draft := DefaultInstance(1)
	draft.ID = "draft"
	draft.Enabled = false
	draft.Listen.Port = 0                                                                            // would be invalid if enabled
	draft.Upstream = UpstreamConfig{ID: "draft", Type: "ssh", Host: "h", Port: 22, Username: "root"} // no password/key
	c.Instances = append(c.Instances, draft)
	if err := c.Validate(); err != nil {
		t.Fatalf("disabled draft should be allowed, got %v", err)
	}

	// Enabling the same incomplete instance must fail validation.
	c.Instances[1].Enabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("expected error once the incomplete instance is enabled")
	}
}

func TestValidate_DirectUpstream(t *testing.T) {
	// A direct-egress line needs no server, port, or credentials.
	c := validCfg()
	c.Instances[0].Upstream = UpstreamConfig{ID: "d", Type: UpstreamDirect}
	if err := c.Validate(); err != nil {
		t.Fatalf("direct upstream should validate, got %v", err)
	}

	// An optional egress bind IP must be a valid IP when set.
	c.Instances[0].Upstream.LocalIP = "192.168.1.10"
	if err := c.Validate(); err != nil {
		t.Fatalf("direct upstream with localIP should validate, got %v", err)
	}
	c.Instances[0].Upstream.LocalIP = "not-an-ip"
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for invalid localIP")
	}

	// Direct + virtual NIC is a routing loop and must be rejected.
	c.Instances[0].Upstream.LocalIP = ""
	c.Instances[0].Tun.Enabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for direct upstream with TUN enabled")
	}
}

func TestValidate_Group_DirectMemberWithTun(t *testing.T) {
	// A group whose member is a direct-egress line would loop the direct
	// member's own traffic through the TUN default route, just like a top-level
	// direct upstream — so a TUN-enabled group with a direct member is rejected.
	c := groupCfg()
	c.Instances[0].Upstream = UpstreamConfig{ID: "d", Type: UpstreamDirect}
	if err := c.Validate(); err != nil {
		t.Fatalf("group with a direct member (no TUN) should validate, got %v", err)
	}
	c.Instances[2].Tun.Enabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for TUN-enabled group containing a direct member")
	}
}

func TestListenConfig_DialAddr(t *testing.T) {
	cases := []struct{ host, want string }{
		{"127.0.0.1", "127.0.0.1:18080"},
		{"0.0.0.0", "127.0.0.1:18080"},   // unspecified IPv4 → loopback
		{"::", "[::1]:18080"},            // unspecified IPv6 → loopback, bracketed
		{"192.168.1.5", "192.168.1.5:18080"},
		{"::1", "[::1]:18080"},           // IPv6 literal stays bracketed
	}
	for _, tc := range cases {
		l := ListenConfig{Host: tc.host, Port: 18080}
		if got := l.DialAddr(); got != tc.want {
			t.Errorf("DialAddr(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestValidate_NoInstances(t *testing.T) {
	c := Config{Version: CurrentVersion}
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for zero instances")
	}
}

func TestValidate_DuplicatePort(t *testing.T) {
	c := validCfg()
	second := validInstance()
	second.ID = "u2"
	second.Listen.Port = c.Instances[0].Listen.Port // same port
	c.Instances = append(c.Instances, second)
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for duplicate local port")
	}
}

func TestValidate_DuplicateTunName(t *testing.T) {
	c := validCfg()
	c.Instances[0].Tun.Enabled = true
	c.Instances[0].Tun.Name = "SockNet"
	second := validInstance()
	second.ID = "u2"
	second.Listen.Port = 19090
	second.Tun.Enabled = true
	second.Tun.Name = "SockNet" // duplicate
	second.Tun.Address = "10.9.9.1"
	c.Instances = append(c.Instances, second)
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for duplicate virtual NIC name")
	}
}

func TestValidate_SSH_OK(t *testing.T) {
	for _, u := range []UpstreamConfig{
		{ID: "s1", Type: "ssh", Host: "h", Port: 22, Username: "root", Password: "pw"},
		{ID: "s2", Type: "ssh", Host: "h", Port: 22, Username: "root", PrivateKey: "KEY"},
	} {
		if err := u.Validate(); err != nil {
			t.Fatalf("ssh upstream expected valid, got %v", err)
		}
	}
}

func TestValidate_SSH_Errors(t *testing.T) {
	base := UpstreamConfig{Type: "ssh", Host: "h", Port: 22, Username: "root", Password: "pw"}
	cases := []struct {
		name   string
		mutate func(*UpstreamConfig)
	}{
		{"no username", func(u *UpstreamConfig) { u.Username = "" }},
		{"no auth", func(u *UpstreamConfig) { u.Password = ""; u.PrivateKey = "" }},
		{"bad port", func(u *UpstreamConfig) { u.Port = 0 }},
		{"empty host", func(u *UpstreamConfig) { u.Host = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := base
			tc.mutate(&u)
			if err := u.Validate(); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

// groupCfg builds a config with two normal lines plus a group line referencing
// them.
func groupCfg() Config {
	c := validCfg()
	second := validInstance()
	second.ID = "u2"
	second.Listen.Port = 19090
	group := DefaultInstance(2)
	group.ID = "g1"
	group.Listen.Port = 19091
	group.Upstream = UpstreamConfig{
		ID: "g1", Type: UpstreamGroup, Strategy: StrategyFailover,
		MemberIDs: []string{c.Instances[0].ID, "u2"},
	}
	c.Instances = append(c.Instances, second, group)
	return c
}

func TestValidate_Group_OK(t *testing.T) {
	if err := groupCfg().Validate(); err != nil {
		t.Fatalf("expected valid group config, got %v", err)
	}
}

func TestValidate_Group_Errors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"unknown member", func(c *Config) { c.Instances[2].Upstream.MemberIDs = []string{"nope"} }},
		{"self member", func(c *Config) { c.Instances[2].Upstream.MemberIDs = []string{"g1"} }},
		{"no members", func(c *Config) { c.Instances[2].Upstream.MemberIDs = nil }},
		{"bad strategy", func(c *Config) { c.Instances[2].Upstream.Strategy = "fastest" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := groupCfg()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestValidate_Group_NestedRejected(t *testing.T) {
	c := groupCfg()
	// A second group referencing the first group must be rejected.
	nested := DefaultInstance(3)
	nested.ID = "g2"
	nested.Listen.Port = 19092
	nested.Upstream = UpstreamConfig{ID: "g2", Type: UpstreamGroup, MemberIDs: []string{"g1"}}
	c.Instances = append(c.Instances, nested)
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for nested group")
	}
}

func TestResolveInstance_FillsMembers(t *testing.T) {
	c := groupCfg()
	resolved, err := c.ResolveInstance(c.Instances[2])
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(resolved.Upstream.Members) != 2 {
		t.Fatalf("members = %d, want 2", len(resolved.Upstream.Members))
	}
	if resolved.Upstream.Members[0].Host != "127.0.0.1" {
		t.Errorf("member host not copied: %+v", resolved.Upstream.Members[0])
	}
	// Member labels come from the referenced instances' names.
	if resolved.Upstream.Members[0].ID != c.Instances[0].Name {
		t.Errorf("member label = %q, want %q", resolved.Upstream.Members[0].ID, c.Instances[0].Name)
	}
	if len(resolved.Upstream.BypassHosts()) != 2 {
		t.Errorf("bypass hosts = %v, want both member hosts", resolved.Upstream.BypassHosts())
	}
}

func TestStore_SaveStripsResolvedMembers(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	c := groupCfg()
	// Simulate a config that arrives with members resolved.
	resolved, err := c.ResolveUpstream(c.Instances[2].Upstream)
	if err != nil {
		t.Fatal(err)
	}
	c.Instances[2].Upstream = resolved
	if err := s.Save(c); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got.Instances[2].Upstream.Members) != 0 {
		t.Errorf("resolved members persisted to disk: %+v", got.Instances[2].Upstream.Members)
	}
	if len(got.Instances[2].Upstream.MemberIDs) != 2 {
		t.Errorf("memberIds not persisted: %+v", got.Instances[2].Upstream.MemberIDs)
	}
}

// Update must apply on top of the current file under a lock. Concurrent
// read-modify-writes through Load+Save would lose appends; through Update every
// one must survive.
func TestStore_UpdateNoLostWrites(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	s.SetVault(newMemVault())
	if err := s.Save(validCfg()); err != nil {
		t.Fatalf("seed save: %v", err)
	}

	const n = 40
	var wg sync.WaitGroup
	wg.Add(n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			_, err := s.Update(func(c *Config) {
				c.Credentials = append(c.Credentials, Credential{
					ID: fmt.Sprintf("cred-%d", i), Name: fmt.Sprintf("acct %d", i),
				})
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent update: %v", err)
		}
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got.Credentials) != n {
		t.Fatalf("credentials = %d, want %d (lost writes)", len(got.Credentials), n)
	}
	seen := map[string]bool{}
	for _, c := range got.Credentials {
		seen[c.ID] = true
	}
	for i := 0; i < n; i++ {
		if !seen[fmt.Sprintf("cred-%d", i)] {
			t.Fatalf("update %d was lost", i)
		}
	}
}

// A concurrent whole-config Save must not be silently reverted by an in-flight
// Update, and vice versa: both are serialized, so the file stays valid and the
// last writer's view is internally consistent.
func TestStore_UpdateSerializesWithSave(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	s.SetVault(newMemVault())
	if err := s.Save(validCfg()); err != nil {
		t.Fatalf("seed save: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			cfg := validCfg()
			cfg.LogLevel = "debug"
			_ = s.Save(cfg)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _ = s.Update(func(c *Config) { c.DetailStats = true })
		}
	}()
	wg.Wait()

	// Whatever the interleaving, the file must still parse and validate.
	if _, err := s.Load(); err != nil {
		t.Fatalf("config corrupted by concurrent writers: %v", err)
	}
}

func TestStore_LoadMissingReturnsDefault(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "does-not-exist.json"))
	cfg, err := s.Load()
	if err != nil {
		t.Fatalf("load missing: %v", err)
	}
	if len(cfg.Instances) != 1 || cfg.Instances[0].Listen.Port != DefaultListenPort {
		t.Fatalf("expected one default instance, got %+v", cfg.Instances)
	}
}

func TestStore_SaveThenLoad(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "sub", "config.json"))
	want := validCfg()
	want.Instances[0].Listen.Port = 12345
	want.Instances[0].Listen.Auth = &BasicAuth{Username: "local", Password: "secret"}

	if err := s.Save(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Instances[0].Listen.Port != 12345 {
		t.Errorf("port: got %d want 12345", got.Instances[0].Listen.Port)
	}
	if got.Instances[0].Listen.Auth == nil || got.Instances[0].Listen.Auth.Username != "local" {
		t.Errorf("auth not round-tripped: %+v", got.Instances[0].Listen.Auth)
	}
	if got.Instances[0].Upstream.Host != "127.0.0.1" {
		t.Errorf("upstream not round-tripped: %+v", got.Instances[0].Upstream)
	}
}

func TestStore_MigrateV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := `{"version":1,"listen":{"host":"127.0.0.1","port":18080},` +
		`"upstreams":[{"id":"u","type":"ssh","host":"srv","port":22,"username":"root","password":"pw"}],` +
		`"logLevel":"info"}`
	if err := writeFile(path, legacy); err != nil {
		t.Fatal(err)
	}
	s := NewStoreAt(path)
	cfg, err := s.Load()
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	if len(cfg.Instances) != 1 {
		t.Fatalf("expected 1 migrated instance, got %d", len(cfg.Instances))
	}
	if cfg.Instances[0].Upstream.Host != "srv" || cfg.Instances[0].Upstream.Type != "ssh" {
		t.Errorf("v1 upstream not migrated: %+v", cfg.Instances[0].Upstream)
	}
}

func TestStore_SaveInvalidRejected(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	bad := Config{Version: CurrentVersion, Instances: []Instance{DefaultInstance(0)}} // no upstream -> invalid
	if err := s.Save(bad); err == nil {
		t.Fatal("expected save of invalid config to fail")
	}
}
