package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// credCfg builds a config with one auth account and an enabled SSH line that
// references it (no inline credentials on the line).
func credCfg() Config {
	c := Config{
		Version:  CurrentVersion,
		LogLevel: "info",
		Credentials: []Credential{
			{ID: "acct-root", Name: "root（密钥）", Username: "root", PrivateKey: "KEYDATA"},
		},
		DefaultCredentialID: "acct-root",
	}
	inst := DefaultInstance(0)
	inst.ID = "line1"
	inst.Upstream = UpstreamConfig{ID: "line1", Type: "ssh", Host: "srv.example.com", Port: 22, CredentialID: "acct-root"}
	c.Instances = []Instance{inst}
	return c
}

func TestValidate_CredentialLineOK(t *testing.T) {
	if err := credCfg().Validate(); err != nil {
		t.Fatalf("account-backed line should validate, got %v", err)
	}
}

func TestValidate_CredentialErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing account", func(c *Config) { c.Instances[0].Upstream.CredentialID = "nope" }},
		{"account has no secret", func(c *Config) { c.Credentials[0].PrivateKey = "" }}, // ssh needs pw or key
		{"duplicate account id", func(c *Config) {
			c.Credentials = append(c.Credentials, Credential{ID: "acct-root", Name: "dup"})
		}},
		{"default points nowhere", func(c *Config) { c.DefaultCredentialID = "ghost" }},
		{"empty account id", func(c *Config) { c.Credentials[0].ID = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := credCfg()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestValidate_CredentialDraftLineAllowed(t *testing.T) {
	// A disabled line referencing an incomplete account must still save.
	c := credCfg()
	c.Credentials[0].PrivateKey = "" // account not filled in yet
	c.Instances[0].Enabled = false
	if err := c.Validate(); err != nil {
		t.Fatalf("disabled account-backed draft should be allowed, got %v", err)
	}
}

func TestResolveUpstream_AppliesCredential(t *testing.T) {
	c := credCfg()
	up, err := c.ResolveUpstream(c.Instances[0].Upstream)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if up.Username != "root" {
		t.Errorf("username = %q, want root (from account)", up.Username)
	}
	if up.PrivateKey != "KEYDATA" {
		t.Errorf("private key not applied from account: %q", up.PrivateKey)
	}
}

func TestResolveUpstream_CredentialKeepsLineUsername(t *testing.T) {
	// A key-only account (no username) lets the line keep its own username.
	c := credCfg()
	c.Credentials[0].Username = ""
	c.Instances[0].Upstream.Username = "ubuntu"
	up, err := c.ResolveUpstream(c.Instances[0].Upstream)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if up.Username != "ubuntu" {
		t.Errorf("username = %q, want ubuntu (line keeps its own when account has none)", up.Username)
	}
	if up.PrivateKey != "KEYDATA" {
		t.Errorf("private key not applied: %q", up.PrivateKey)
	}
}

func TestGroupMemberUsesCredential(t *testing.T) {
	c := credCfg()
	// Add a second account-backed line and a group over both.
	line2 := DefaultInstance(1)
	line2.ID = "line2"
	line2.Listen.Port = 19090
	line2.Upstream = UpstreamConfig{ID: "line2", Type: "ssh", Host: "srv2.example.com", Port: 22, CredentialID: "acct-root"}
	group := DefaultInstance(2)
	group.ID = "grp"
	group.Listen.Port = 19091
	group.Upstream = UpstreamConfig{ID: "grp", Type: UpstreamGroup, Strategy: StrategyRace, MemberIDs: []string{"line1", "line2"}}
	c.Instances = append(c.Instances, line2, group)

	if err := c.Validate(); err != nil {
		t.Fatalf("group of account-backed lines should validate, got %v", err)
	}
	up, err := c.ResolveUpstream(group.Upstream)
	if err != nil {
		t.Fatalf("resolve group: %v", err)
	}
	if len(up.Members) != 2 {
		t.Fatalf("members = %d, want 2", len(up.Members))
	}
	for _, m := range up.Members {
		if m.PrivateKey != "KEYDATA" {
			t.Errorf("group member did not inherit account key: %+v", m)
		}
	}
}

func TestEncryptCredentials_SealsAccountSecrets(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	v := newMemVault()
	s.SetVault(v)

	c := credCfg()
	c.EncryptCredentials = true
	c.VaultNamespace = "ns"
	c.Credentials[0].Password = "acctpw"
	if err := s.Save(c); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, _ := os.ReadFile(s.Path())
	if strings.Contains(string(raw), "acctpw") || strings.Contains(string(raw), "KEYDATA") {
		t.Fatalf("account secret leaked to disk: %s", raw)
	}
	if d, _ := v.Get("ns/cred/acct-root/privateKey"); string(d) != "KEYDATA" {
		t.Fatalf("account key not in vault: %q", d)
	}
	// Caller's config keeps plaintext.
	if c.Credentials[0].PrivateKey != "KEYDATA" {
		t.Fatalf("caller account mutated: %q", c.Credentials[0].PrivateKey)
	}
	// Load resolves it back.
	got, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Credentials[0].PrivateKey != "KEYDATA" || got.Credentials[0].Password != "acctpw" {
		t.Fatalf("account not unsealed: %+v", got.Credentials[0])
	}
}

func TestEncryptCredentials_DeletedAccountPruned(t *testing.T) {
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	v := newMemVault()
	s.SetVault(v)

	c := credCfg()
	c.EncryptCredentials = true
	c.VaultNamespace = "ns"
	c.Credentials[0].Password = "pw"
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("ns/cred/acct-root/privateKey"); err != nil {
		t.Fatalf("account expected in vault: %v", err)
	}
	// Remove the account (and the line's reference) then save again.
	c.Credentials = nil
	c.DefaultCredentialID = ""
	c.Instances[0].Enabled = false
	c.Instances[0].Upstream.CredentialID = ""
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("ns/cred/acct-root/privateKey"); err == nil {
		t.Fatal("expected account secret pruned after deletion")
	}
}
