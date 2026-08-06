package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// newVaultNamespace returns a short random namespace for scoping credential-vault
// entries to one config file.
func newVaultNamespace() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

const configFileName = "config.json"

// Store loads and persists the configuration file atomically. Sensitive values
// are moved to the OS credential vault when the config enables it.
type Store struct {
	path  string
	vault Vault
	// mu serializes access to the file. The Wails binding layer can invoke
	// several config methods concurrently, so an unsynchronized read-modify-write
	// could persist a stale snapshot over newer changes. Use Update for any
	// read-modify-write instead of Load+Save.
	mu sync.Mutex
}

// SetVault replaces the credential vault backend (tests use an in-memory one).
func (s *Store) SetVault(v Vault) { s.vault = v }

// NewStore creates a Store pointing at config.json in the executable's own
// directory (portable: the config travels with the exe). Falls back to the
// working directory if the executable path cannot be determined.
func NewStore() (*Store, error) {
	dir := "."
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	return &Store{path: filepath.Join(dir, configFileName), vault: systemVault{}}, nil
}

// NewStoreAt creates a Store backed by an explicit file path (used in tests).
func NewStoreAt(path string) *Store {
	return &Store{path: path, vault: systemVault{}}
}

// Path returns the config file path.
func (s *Store) Path() string {
	return s.path
}

// Load reads and validates the config file. If the file does not exist it
// returns Default() and no error, so first-run just works.
func (s *Store) Load() (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// Update applies fn to the persisted config and writes the result back, holding
// the store lock across the whole read-modify-write so a concurrent Save cannot
// be lost. It returns the config as persisted.
func (s *Store) Update(fn func(*Config)) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := s.load()
	if err != nil {
		return Config{}, err
	}
	fn(&cfg)
	if err := s.save(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// load is Load without the lock; callers must hold s.mu.
func (s *Store) load() (Config, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	// Migrate a v1 (single-instance) config into the v2 instance model.
	if len(cfg.Instances) == 0 {
		if migrated, ok := migrateV1(data); ok {
			cfg.Instances = migrated
		} else {
			cfg.Instances = Default().Instances
		}
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = DefaultLogLevel
	}
	cfg.Version = CurrentVersion
	// Resolve credential-vault placeholders back into memory so the engine and
	// the UI see real values.
	if err := unsealSecrets(&cfg, s.vault); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// migrateV1 converts the old top-level {listen, upstreams[0], tun} shape into a
// single instance. Returns ok=false if there is nothing meaningful to migrate.
func migrateV1(data []byte) ([]Instance, bool) {
	var legacy struct {
		Listen    ListenConfig     `json:"listen"`
		Upstreams []UpstreamConfig `json:"upstreams"`
		Tun       TunConfig        `json:"tun"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, false
	}
	if len(legacy.Upstreams) == 0 && legacy.Listen.Port == 0 {
		return nil, false
	}
	inst := DefaultInstance(0)
	if legacy.Listen.Port != 0 {
		inst.Listen = legacy.Listen
	}
	if len(legacy.Upstreams) > 0 {
		inst.Upstream = legacy.Upstreams[0]
	}
	if legacy.Tun.Name != "" || legacy.Tun.Enabled {
		inst.Tun = legacy.Tun
	}
	return []Instance{inst}, true
}

// Save validates then atomically writes the config: it writes to a temp file in
// the same directory and renames it over the target, so a crash mid-write can
// never corrupt the existing config.
func (s *Store) Save(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(cfg)
}

// stripMembers clears the derived Members tree of a composite upstream at every
// depth, so no resolved (possibly plaintext) member credential is ever persisted.
func stripMembers(u *UpstreamConfig) {
	for i := range u.Members {
		stripMembers(&u.Members[i])
	}
	u.Members = nil
}

// save is Save without the lock; callers must hold s.mu.
func (s *Store) save(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	// Work on a copy: sealing and stripping below must not mutate the caller's
	// in-memory config (the UI and supervisor keep using the plaintext values).
	cfg = cfg.clone()
	cfg.Version = CurrentVersion

	// Composite members (group / chain) are a derived/resolved field, never a
	// persisted one: they are rebuilt from MemberIDs at start time. Always strip
	// them — at every nesting depth — so their (possibly unsealed) credentials
	// never reach disk (sealSecrets does not traverse nested Members, so
	// persisting them would leak plaintext keys/passwords).
	for i := range cfg.Instances {
		stripMembers(&cfg.Instances[i].Upstream)
	}

	// Move secrets into the OS credential vault, or restore plaintext storage
	// (clearing this config's vault entries) when the option is off. All vault
	// operations are scoped to this config's namespace so other configs/profiles
	// are never read, overwritten, or pruned.
	if cfg.EncryptCredentials && s.vault.Supported() {
		if cfg.VaultNamespace == "" {
			ns, err := newVaultNamespace()
			if err != nil {
				return fmt.Errorf("allocate credential namespace: %w", err)
			}
			cfg.VaultNamespace = ns
		}
		if err := sealSecrets(&cfg, s.vault); err != nil {
			return err
		}
	} else if s.vault.Supported() {
		pruneVault(s.vault, nil, cfg.VaultNamespace)
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	tmp, err := os.CreateTemp(dir, configFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	// Best-effort cleanup if we bail before the rename.
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("replace config file: %w", err)
	}
	return nil
}
