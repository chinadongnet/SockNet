package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// memVault is an in-memory Vault for store tests.
type memVault struct {
	data map[string][]byte
}

func newMemVault() *memVault { return &memVault{data: map[string][]byte{}} }

func (v *memVault) Supported() bool { return true }
func (v *memVault) Set(name string, d []byte) error {
	v.data[name] = append([]byte(nil), d...)
	return nil
}
func (v *memVault) Get(name string) ([]byte, error) {
	d, ok := v.data[name]
	if !ok {
		return nil, errors.New("secret not found")
	}
	return d, nil
}
func (v *memVault) Delete(name string) error { delete(v.data, name); return nil }
func (v *memVault) List() ([]string, error) {
	names := make([]string, 0, len(v.data))
	for n := range v.data {
		names = append(names, n)
	}
	return names, nil
}

func encryptedStore(t *testing.T) (*Store, *memVault) {
	t.Helper()
	s := NewStoreAt(filepath.Join(t.TempDir(), "config.json"))
	v := newMemVault()
	s.SetVault(v)
	return s, v
}

func TestEncryptCredentials_SealAndUnseal(t *testing.T) {
	s, v := encryptedStore(t)
	cfg := validCfg()
	cfg.EncryptCredentials = true
	cfg.Instances[0].Upstream.Password = "topsecret"
	cfg.Instances[0].Listen.Auth = &BasicAuth{Username: "local", Password: "localsecret"}

	if err := s.Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}

	// The caller's in-memory config must keep its plaintext values.
	if cfg.Instances[0].Upstream.Password != "topsecret" {
		t.Fatalf("caller's config was mutated: %q", cfg.Instances[0].Upstream.Password)
	}

	// On disk: placeholders only.
	raw, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "topsecret") || strings.Contains(string(raw), "localsecret") {
		t.Fatalf("plaintext secret leaked to disk: %s", raw)
	}
	var onDisk Config
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	if got := onDisk.Instances[0].Upstream.Password; got != SecretPlaceholder {
		t.Fatalf("on-disk password = %q, want placeholder", got)
	}

	// Vault holds the real values.
	if d, _ := v.Get(cfg.Instances[0].ID + "/upstream.password"); string(d) != "topsecret" {
		t.Fatalf("vault value = %q", d)
	}

	// Load resolves the placeholders back to plaintext.
	got, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Instances[0].Upstream.Password != "topsecret" {
		t.Fatalf("loaded password = %q, want topsecret", got.Instances[0].Upstream.Password)
	}
	if got.Instances[0].Listen.Auth.Password != "localsecret" {
		t.Fatalf("loaded local auth = %q, want localsecret", got.Instances[0].Listen.Auth.Password)
	}
}

func TestEncryptCredentials_RoundTripResaveKeepsVault(t *testing.T) {
	s, v := encryptedStore(t)
	cfg := validCfg()
	cfg.EncryptCredentials = true
	cfg.Instances[0].Upstream.Password = "pw1"
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	// Re-save a config that still carries placeholders (not resolved through
	// Load): the vault entry must survive.
	var onDisk Config
	raw, _ := os.ReadFile(s.Path())
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(onDisk); err != nil {
		t.Fatalf("resave with placeholders: %v", err)
	}
	if d, _ := v.Get(cfg.Instances[0].ID + "/upstream.password"); string(d) != "pw1" {
		t.Fatalf("vault entry lost on resave: %q", d)
	}
}

func TestEncryptCredentials_DeletedInstancePruned(t *testing.T) {
	s, v := encryptedStore(t)
	cfg := validCfg()
	cfg.EncryptCredentials = true
	second := validInstance()
	second.ID = "u2"
	second.Listen.Port = 19191
	second.Upstream.Password = "second-pw"
	cfg.Instances = append(cfg.Instances, second)
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("u2/upstream.password"); err != nil {
		t.Fatalf("expected u2 secret stored: %v", err)
	}

	// Remove the second instance and save again: its secrets must be pruned.
	cfg.Instances = cfg.Instances[:1]
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("u2/upstream.password"); err == nil {
		t.Fatal("expected u2 secret pruned after instance deletion")
	}
}

func TestEncryptCredentials_ToggleOffRestoresPlaintext(t *testing.T) {
	s, v := encryptedStore(t)
	cfg := validCfg()
	cfg.EncryptCredentials = true
	cfg.Instances[0].Upstream.Password = "pw"
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}

	// User toggles encryption off; the UI still holds plaintext.
	cfg.EncryptCredentials = false
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.Path())
	if !strings.Contains(string(raw), `"pw"`) {
		t.Fatalf("expected plaintext back on disk, got %s", raw)
	}
	if len(v.data) != 0 {
		t.Fatalf("expected vault cleared, still has %v", v.data)
	}
}

func TestEncryptCredentials_MissingVaultEntryFailsLoad(t *testing.T) {
	s, _ := encryptedStore(t)
	cfg := validCfg()
	cfg.EncryptCredentials = true
	cfg.Instances[0].Upstream.Password = "pw"
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	// Simulate a lost vault (new machine / different user profile).
	s.SetVault(newMemVault())
	if _, err := s.Load(); err == nil {
		t.Fatal("expected load to fail when the vault entry is missing")
	}
}
