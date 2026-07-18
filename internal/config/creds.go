package config

import (
	"fmt"

	"github.com/chinadong/socknet/internal/secrets"
)

// SecretPlaceholder is written to disk in place of a secret value that has been
// moved into the OS credential vault.
const SecretPlaceholder = "@wincred"

// Vault abstracts the OS credential store so the Store can be tested with an
// in-memory implementation. The default is the real system vault.
type Vault interface {
	Supported() bool
	Set(name string, data []byte) error
	Get(name string) ([]byte, error)
	Delete(name string) error
	List() ([]string, error)
}

// systemVault adapts internal/secrets (Windows Credential Manager).
type systemVault struct{}

func (systemVault) Supported() bool                 { return secrets.Supported() }
func (systemVault) Set(name string, d []byte) error { return secrets.Set(name, d) }
func (systemVault) Get(name string) ([]byte, error) { return secrets.Get(name) }
func (systemVault) Delete(name string) error        { return secrets.Delete(name) }
func (systemVault) List() ([]string, error)         { return secrets.List() }

// VaultSupported reports whether this platform can encrypt credentials (used by
// the UI to gate the setting).
func VaultSupported() bool { return secrets.Supported() }

// secretField is one sensitive config value: its vault name and where it lives
// in the instance.
type secretField struct {
	name string
	val  *string
}

// instanceSecretFields enumerates the sensitive fields of an instance. The vault
// name is "<instanceID>/<field>", stable across renames.
func instanceSecretFields(inst *Instance) []secretField {
	fields := []secretField{
		{inst.ID + "/upstream.password", &inst.Upstream.Password},
		{inst.ID + "/upstream.privateKey", &inst.Upstream.PrivateKey},
		{inst.ID + "/upstream.passphrase", &inst.Upstream.Passphrase},
	}
	if inst.Listen.Auth != nil {
		fields = append(fields, secretField{inst.ID + "/listen.password", &inst.Listen.Auth.Password})
	}
	return fields
}

// credentialSecretFields enumerates the sensitive fields of a reusable auth
// account. The "cred/" prefix keeps its names distinct from instance names.
func credentialSecretFields(cr *Credential) []secretField {
	return []secretField{
		{"cred/" + cr.ID + "/password", &cr.Password},
		{"cred/" + cr.ID + "/privateKey", &cr.PrivateKey},
		{"cred/" + cr.ID + "/passphrase", &cr.Passphrase},
	}
}

// allSecretFields gathers every sealable field across instances and the auth
// account library, so seal/unseal walk them uniformly.
func allSecretFields(cfg *Config) []secretField {
	var fields []secretField
	for i := range cfg.Instances {
		fields = append(fields, instanceSecretFields(&cfg.Instances[i])...)
	}
	for i := range cfg.Credentials {
		fields = append(fields, credentialSecretFields(&cfg.Credentials[i])...)
	}
	return fields
}

// sealSecrets moves every sensitive value of cfg into the vault, replacing it
// with SecretPlaceholder, and prunes vault entries that no longer correspond to
// any current field (deleted lines/accounts, cleared passwords).
func sealSecrets(cfg *Config, vault Vault) error {
	expected := map[string]bool{}
	for _, f := range allSecretFields(cfg) {
		switch *f.val {
		case "":
			// nothing to store; any stale vault entry is pruned below
		case SecretPlaceholder:
			// Already sealed (config round-tripped without being resolved);
			// keep the existing vault entry.
			if _, err := vault.Get(f.name); err != nil {
				return fmt.Errorf("credential %q is missing from the credential vault; please re-enter it", f.name)
			}
			expected[f.name] = true
		default:
			if err := vault.Set(f.name, []byte(*f.val)); err != nil {
				return fmt.Errorf("store credential %q: %w", f.name, err)
			}
			*f.val = SecretPlaceholder
			expected[f.name] = true
		}
	}
	pruneVault(vault, expected)
	return nil
}

// unsealSecrets resolves every SecretPlaceholder in cfg from the vault. A
// missing credential is an error — silently loading an empty password could be
// re-saved and destroy the stored value.
func unsealSecrets(cfg *Config, vault Vault) error {
	for _, f := range allSecretFields(cfg) {
		if *f.val != SecretPlaceholder {
			continue
		}
		if !vault.Supported() {
			return fmt.Errorf("config references encrypted credential %q but this platform has no credential vault", f.name)
		}
		data, err := vault.Get(f.name)
		if err != nil {
			return fmt.Errorf("read credential %q from the credential vault: %w", f.name, err)
		}
		*f.val = string(data)
	}
	return nil
}

// pruneVault best-effort deletes every SockNet vault entry not in keep. Passing
// an empty keep set clears everything (encryption switched off).
func pruneVault(vault Vault, keep map[string]bool) {
	names, err := vault.List()
	if err != nil {
		return
	}
	for _, n := range names {
		if !keep[n] {
			_ = vault.Delete(n)
		}
	}
}

// clone returns a deep-enough copy of cfg that sealing/stripping can mutate
// without affecting the caller's instances (shared backing array / Auth
// pointers).
func (c Config) clone() Config {
	out := c
	out.Instances = make([]Instance, len(c.Instances))
	copy(out.Instances, c.Instances)
	for i := range out.Instances {
		if a := out.Instances[i].Listen.Auth; a != nil {
			cp := *a
			out.Instances[i].Listen.Auth = &cp
		}
	}
	if len(c.Credentials) > 0 {
		out.Credentials = make([]Credential, len(c.Credentials))
		copy(out.Credentials, c.Credentials)
	}
	return out
}
