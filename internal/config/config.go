// Package config defines SockNet's persisted configuration schema and defaults.
// It is pure Go with no dependency on the proxy core or the Wails UI, so it can
// be shared freely and validated in isolation.
package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
)

// CurrentVersion is the config schema version. v2 introduced the multi-instance
// model (each upstream has its own local HTTP proxy and optional virtual NIC).
const CurrentVersion = 2

// Default listener values.
const (
	DefaultListenHost = "127.0.0.1"
	DefaultListenPort = 18080
	DefaultLogLevel   = "info"
)

// Config is the root persisted configuration: a list of independent instances,
// each pairing one upstream (SSH/SOCKS5) with its own local HTTP proxy and an
// optional virtual NIC.
type Config struct {
	Version   int        `json:"version"`
	Instances []Instance `json:"instances"`
	LogLevel  string     `json:"logLevel"`

	// Credentials is a reusable library of auth accounts (username + password
	// and/or private key). A line can reference one by ID instead of typing
	// credentials inline, so the same SSH key/password is configured once and
	// shared across many lines.
	Credentials []Credential `json:"credentials,omitempty"`
	// DefaultCredentialID, if set, is the account newly added lines use by
	// default. Must reference an existing credential.
	DefaultCredentialID string `json:"defaultCredentialId,omitempty"`

	// EncryptCredentials moves passwords / private keys / passphrases out of
	// this file into the OS credential vault (Windows Credential Manager) on
	// save, leaving only placeholders on disk. Ignored on unsupported platforms.
	EncryptCredentials bool `json:"encryptCredentials,omitempty"`

	// DetailStats turns on the Stats page's per-connection detail log (target
	// host/port, IP when known locally, URL, and per-connection byte counts).
	// Off by default: those records are sensitive browsing metadata. They are
	// kept only in a bounded in-memory ring and never written to disk.
	DetailStats bool `json:"detailStats,omitempty"`

	// DisableUpdateCheck turns off the automatic "is there a newer release?"
	// check at startup. The check is a single HTTPS GET to the GitHub releases
	// API; it uploads nothing about this machine or its configuration beyond
	// what any HTTP request reveals (source IP, user agent). Stored inverted so
	// the check stays on for configs written before this field existed; the
	// Settings page always offers a manual check regardless.
	DisableUpdateCheck bool `json:"disableUpdateCheck,omitempty"`

	// VaultNamespace scopes this config's credential-vault entries so two
	// portable copies/profiles never collide or prune each other's secrets. It
	// is generated once when encryption is first enabled and travels in the file
	// (it is not itself a secret).
	VaultNamespace string `json:"vaultNamespace,omitempty"`
}

// Credential is a named, reusable auth account. It carries a username plus
// auth material (a password and/or a private key with optional passphrase);
// host-key fingerprints stay per-line since they are per-server, not per-account.
type Credential struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"` // PEM contents or a file path.
	Passphrase string `json:"passphrase,omitempty"`
}

// Instance is one upstream + its local HTTP proxy + its optional virtual NIC.
type Instance struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Enabled  bool           `json:"enabled"`
	Note     string         `json:"note,omitempty"` // free-form server info (OS, services, alt IP); not used by the engine.
	Upstream UpstreamConfig `json:"upstream"`
	Listen   ListenConfig   `json:"listen"`
	Tun      TunConfig      `json:"tun"`
}

// TunConfig controls global mode: a virtual network adapter (TUN) that routes
// the whole machine's traffic through the upstream. Windows-only for now.
type TunConfig struct {
	Enabled bool   `json:"enabled"`
	Name    string `json:"name"`    // adapter name, default "SockNet".
	Address string `json:"address"` // adapter IPv4, default 10.6.7.7.
	Netmask string `json:"netmask"` // default 255.255.255.0.
	DNS     string `json:"dns"`     // DNS server advertised to the OS, default 1.1.1.1.
	MTU     int    `json:"mtu"`     // default 1500.

	// ManualRoute, when true, makes SockNet create the adapter and assign its IP
	// but NOT modify system routing — instead it reports the exact commands for
	// the user to run. Default false = SockNet takes over routing automatically.
	ManualRoute bool `json:"manualRoute"`
}

// Defaults for the TUN adapter.
const (
	DefaultTunName    = "SockNet"
	DefaultTunAddress = "10.6.7.7"
	DefaultTunNetmask = "255.255.255.0"
	DefaultTunDNS     = "1.1.1.1"
	DefaultTunMTU     = 1500
)

// WithDefaults returns a copy of the TUN config with empty fields filled in.
func (t TunConfig) WithDefaults() TunConfig {
	if t.Name == "" {
		t.Name = DefaultTunName
	}
	if t.Address == "" {
		t.Address = DefaultTunAddress
	}
	if t.Netmask == "" {
		t.Netmask = DefaultTunNetmask
	}
	if t.DNS == "" {
		t.DNS = DefaultTunDNS
	}
	if t.MTU == 0 {
		t.MTU = DefaultTunMTU
	}
	return t
}

// ListenConfig describes the local HTTP proxy listener.
type ListenConfig struct {
	Host string     `json:"host"`           // "127.0.0.1" (local only) or "0.0.0.0" (LAN — triggers firewall prompt).
	Port int        `json:"port"`           // 1..65535.
	Auth *BasicAuth `json:"auth,omitempty"` // nil = local proxy authentication disabled.
}

// Upstream type identifiers.
const (
	UpstreamSOCKS5 = "socks5"
	UpstreamSSH    = "ssh"
	UpstreamDirect = "direct"
	UpstreamGroup  = "group"
)

// Group strategies: how a group upstream picks among its member lines.
const (
	StrategyFailover   = "failover"   // try members in order, fall back on failure
	StrategyRace       = "race"       // dial members concurrently, first success wins
	StrategyRoundRobin = "roundrobin" // rotate members per connection (load balancing)
	DefaultStrategy    = StrategyFailover
)

// UpstreamConfig describes a single upstream the local listener dials through.
//
// Two kinds are supported:
//   - "socks5": connect to an existing SOCKS5 proxy (optional user/pass).
//   - "ssh":    establish an SSH connection and dial targets through it
//     (like `ssh -D`). Auth is by password and/or private key.
type UpstreamConfig struct {
	ID       string `json:"id"`
	Type     string `json:"type"` // "socks5" | "ssh"
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`

	// CredentialID, when set, references a reusable auth account (Config.Credentials)
	// that supplies the username + auth material at resolve time; the inline
	// Username/Password/PrivateKey/Passphrase are then left empty in the UI.
	CredentialID string `json:"credentialId,omitempty"`

	// LocalIP, when set, is the local interface address outbound connections to
	// this upstream are bound to (multi-homed hosts: pick which NIC reaches the
	// upstream). Empty = let the OS choose per its routing table.
	LocalIP string `json:"localIP,omitempty"`

	// SSH-specific (Type == "ssh").
	PrivateKey string `json:"privateKey,omitempty"` // PEM private key / certificate contents (or a file path).
	Passphrase string `json:"passphrase,omitempty"` // optional passphrase protecting the private key.
	HostKey    string `json:"hostKey,omitempty"`    // optional SHA256 host fingerprint ("SHA256:..."); empty = accept any (logged).

	// Group-specific (Type == "group"): a virtual upstream that dials through
	// several other lines' upstreams for failover / racing / load balancing.
	Strategy  string           `json:"strategy,omitempty"`  // "failover" | "race" | "roundrobin"; empty = failover.
	MemberIDs []string         `json:"memberIds,omitempty"` // instance IDs whose upstreams are the group members.
	Members   []UpstreamConfig `json:"members,omitempty"`   // resolved member configs; filled at start time, stripped on save.
}

// BasicAuth holds credentials for HTTP Basic authentication.
type BasicAuth struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Addr returns the "host:port" listen address.
func (l ListenConfig) Addr() string {
	return net.JoinHostPort(l.Host, strconv.Itoa(l.Port))
}

// DialAddr returns a connectable "host:port": an unspecified listen host
// (0.0.0.0 or ::) is not a valid destination on Windows, so it is mapped to the
// matching loopback. Used for the proxy's own public-IP/speed-test self-checks.
func (l ListenConfig) DialAddr() string {
	host := l.Host
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if ip.To4() != nil {
			host = "127.0.0.1"
		} else {
			host = "::1"
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(l.Port))
}

// Addr returns the "host:port" address of the upstream.
func (u UpstreamConfig) Addr() string {
	return net.JoinHostPort(u.Host, strconv.Itoa(u.Port))
}

// DefaultInstance returns a ready-to-use instance with sensible defaults and no
// upstream configured yet.
func DefaultInstance(index int) Instance {
	return Instance{
		ID:      fmt.Sprintf("instance-%d", index+1),
		Name:    fmt.Sprintf("线路 %d", index+1),
		Enabled: true,
		Listen:  ListenConfig{Host: DefaultListenHost, Port: DefaultListenPort + index},
		Tun: TunConfig{
			Name:    fmt.Sprintf("SockNet%d", index+1),
			Address: fmt.Sprintf("10.6.%d.1", index+7),
		},
	}
}

// Default returns a configuration with a single default instance.
func Default() Config {
	return Config{
		Version:   CurrentVersion,
		Instances: []Instance{DefaultInstance(0)},
		LogLevel:  DefaultLogLevel,
	}
}

// Validate checks the whole configuration, including cross-instance uniqueness
// of listen ports and virtual-NIC names/addresses among enabled instances.
func (c Config) Validate() error {
	if len(c.Instances) == 0 {
		return errors.New("at least one instance must be configured")
	}
	if err := c.validateCredentials(); err != nil {
		return err
	}
	ports := map[int]string{}
	tunNames := map[string]string{}
	tunAddrs := map[string]string{}
	ids := map[string]bool{}
	for i, inst := range c.Instances {
		label := inst.Name
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		if inst.ID == "" {
			return fmt.Errorf("instance %s: missing id", label)
		}
		if ids[inst.ID] {
			return fmt.Errorf("duplicate instance id %q", inst.ID)
		}
		ids[inst.ID] = true

		// Disabled instances are inert drafts: the engine re-validates before
		// it ever starts one, so a half-configured disabled line (e.g. a server
		// imported without credentials yet) must not block saving the config.
		// Only enabled lines get full validation and uniqueness checks.
		if !inst.Enabled {
			continue
		}
		// Validate the effective instance: resolve its credential + group
		// members first, so an account-backed line is checked as it will run.
		effective := inst
		up, err := c.ResolveUpstream(inst.Upstream)
		if err != nil {
			return fmt.Errorf("instance %s: %w", label, err)
		}
		effective.Upstream = up
		if err := effective.Validate(); err != nil {
			return fmt.Errorf("instance %s: %w", label, err)
		}
		// Cross-instance uniqueness only matters for enabled instances.
		if other, dup := ports[inst.Listen.Port]; dup {
			return fmt.Errorf("instances %s and %s use the same local port %d", other, label, inst.Listen.Port)
		}
		ports[inst.Listen.Port] = label
		if inst.Tun.Enabled {
			t := inst.Tun.WithDefaults()
			if other, dup := tunNames[t.Name]; dup {
				return fmt.Errorf("instances %s and %s use the same virtual NIC name %q", other, label, t.Name)
			}
			tunNames[t.Name] = label
			if other, dup := tunAddrs[t.Address]; dup {
				return fmt.Errorf("instances %s and %s use the same virtual NIC address %q", other, label, t.Address)
			}
			tunAddrs[t.Address] = label
		}
	}
	return nil
}

// validateCredentials checks the auth-account library: unique non-empty IDs and
// a default that references an existing account. Individual account contents are
// checked when an enabled line uses one (via resolve-then-validate), so an
// incomplete draft account does not block saving.
func (c Config) validateCredentials() error {
	seen := map[string]bool{}
	for i, cr := range c.Credentials {
		if cr.ID == "" {
			return fmt.Errorf("credential #%d: missing id", i+1)
		}
		if seen[cr.ID] {
			return fmt.Errorf("duplicate credential id %q", cr.ID)
		}
		seen[cr.ID] = true
	}
	if c.DefaultCredentialID != "" && !seen[c.DefaultCredentialID] {
		return fmt.Errorf("default credential %q does not exist", c.DefaultCredentialID)
	}
	return nil
}

// Validate checks a single instance.
func (inst Instance) Validate() error {
	if err := validatePort(inst.Listen.Port); err != nil {
		return fmt.Errorf("local port: %w", err)
	}
	if inst.Listen.Host == "" {
		return errors.New("local host must not be empty")
	}
	if net.ParseIP(inst.Listen.Host) == nil {
		return fmt.Errorf("local host %q is not a valid IP address", inst.Listen.Host)
	}
	if inst.Listen.Auth != nil {
		if inst.Listen.Auth.Username == "" || inst.Listen.Auth.Password == "" {
			return errors.New("local auth is enabled but username or password is empty")
		}
	}
	if err := inst.Upstream.Validate(); err != nil {
		return fmt.Errorf("upstream: %w", err)
	}
	if inst.Tun.Enabled {
		// A TUN default route would capture a direct upstream's own outbound
		// traffic and loop it back into the stack — reject direct egress whether
		// it is the upstream itself or a resolved member of a group.
		if inst.Upstream.Type == UpstreamDirect {
			return errors.New("virtual NIC (global mode) cannot be combined with a direct-egress upstream")
		}
		for _, m := range inst.Upstream.Members {
			if m.Type == UpstreamDirect {
				return errors.New("virtual NIC (global mode) cannot be combined with a group containing a direct-egress member")
			}
		}
	}
	if inst.Tun.Enabled {
		t := inst.Tun.WithDefaults()
		if net.ParseIP(t.Address) == nil {
			return fmt.Errorf("virtual NIC address %q is not a valid IP", t.Address)
		}
		if net.ParseIP(t.DNS) == nil {
			return fmt.Errorf("virtual NIC dns %q is not a valid IP", t.DNS)
		}
	}
	return nil
}

// credByID returns the credential with the given ID.
func (c Config) credByID(id string) (Credential, bool) {
	for _, cr := range c.Credentials {
		if cr.ID == id {
			return cr, true
		}
	}
	return Credential{}, false
}

// applyCredential fills an upstream's username + auth material from its
// referenced credential (Config.Credentials). The credential's username is used
// only when non-empty, so a key-only account can be shared by lines that log in
// as different users. Upstreams without a CredentialID are returned unchanged.
func (c Config) applyCredential(u UpstreamConfig) (UpstreamConfig, error) {
	if u.CredentialID == "" {
		return u, nil
	}
	cr, ok := c.credByID(u.CredentialID)
	if !ok {
		return u, fmt.Errorf("认证账户 %q 不存在", u.CredentialID)
	}
	if cr.Username != "" {
		u.Username = cr.Username
	}
	u.Password = cr.Password
	u.PrivateKey = cr.PrivateKey
	u.Passphrase = cr.Passphrase
	return u, nil
}

// ResolveInstance returns a copy of inst with its credential reference and any
// group member references resolved into concrete upstream configs, ready to hand
// to the engine.
func (c Config) ResolveInstance(inst Instance) (Instance, error) {
	up, err := c.ResolveUpstream(inst.Upstream)
	if err != nil {
		return inst, err
	}
	inst.Upstream = up
	return inst, nil
}

// ResolveUpstream produces the effective upstream: it applies a referenced auth
// account, and for a group fills Members from its MemberIDs (each member also
// getting its own account applied). Plain upstreams without a credential are
// returned unchanged.
func (c Config) ResolveUpstream(u UpstreamConfig) (UpstreamConfig, error) {
	u, err := c.applyCredential(u)
	if err != nil {
		return u, err
	}
	if u.Type != UpstreamGroup {
		return u, nil
	}
	byID := map[string]Instance{}
	for _, inst := range c.Instances {
		byID[inst.ID] = inst
	}
	members := make([]UpstreamConfig, 0, len(u.MemberIDs))
	for _, mid := range u.MemberIDs {
		inst, ok := byID[mid]
		if !ok {
			return u, fmt.Errorf("group member %q does not exist", mid)
		}
		if inst.Upstream.Type == UpstreamGroup {
			return u, fmt.Errorf("group member %q is itself a group (nesting is not supported)", mid)
		}
		m, err := c.applyCredential(inst.Upstream)
		if err != nil {
			return u, fmt.Errorf("group member %q: %w", mid, err)
		}
		if inst.Name != "" {
			m.ID = inst.Name
		}
		members = append(members, m)
	}
	u.Members = members
	return u, nil
}

// BypassHosts returns the upstream server hosts that must be excluded from a
// TUN default route to avoid a routing loop: the single host for a plain
// upstream, or every member's host for a group.
func (u UpstreamConfig) BypassHosts() []string {
	if u.Type != UpstreamGroup {
		if u.Host == "" { // direct egress: no server to bypass
			return nil
		}
		return []string{u.Host}
	}
	hosts := make([]string, 0, len(u.Members))
	for _, m := range u.Members {
		if m.Host != "" {
			hosts = append(hosts, m.Host)
		}
	}
	return hosts
}

// Validate checks a single upstream configuration.
func (u UpstreamConfig) Validate() error {
	if u.LocalIP != "" && net.ParseIP(u.LocalIP) == nil {
		return fmt.Errorf("egress local IP %q is not a valid IP address", u.LocalIP)
	}
	if u.Type == UpstreamGroup {
		switch u.Strategy {
		case "", StrategyFailover, StrategyRace, StrategyRoundRobin:
		default:
			return fmt.Errorf("unsupported group strategy %q (expected %q, %q or %q)",
				u.Strategy, StrategyFailover, StrategyRace, StrategyRoundRobin)
		}
		if len(u.MemberIDs) == 0 && len(u.Members) == 0 {
			return errors.New("group needs at least one member line")
		}
		for i, m := range u.Members {
			if m.Type == UpstreamGroup {
				return errors.New("group members cannot be groups")
			}
			if err := m.Validate(); err != nil {
				return fmt.Errorf("member %d: %w", i+1, err)
			}
		}
		return nil
	}
	if u.Type == UpstreamDirect {
		// Direct egress has no server or credentials; LocalIP (validated above)
		// optionally pins the outbound NIC.
		return nil
	}
	if u.Host == "" {
		return errors.New("host must not be empty")
	}
	if err := validatePort(u.Port); err != nil {
		return fmt.Errorf("port: %w", err)
	}
	switch u.Type {
	case UpstreamSOCKS5:
		// SOCKS5 username/password auth (RFC 1929): if one is set both must be.
		if (u.Username == "") != (u.Password == "") {
			return errors.New("username and password must both be set or both be empty")
		}
	case UpstreamSSH:
		if u.Username == "" {
			return errors.New("ssh requires a username")
		}
		if u.Password == "" && u.PrivateKey == "" {
			return errors.New("ssh requires a password or a private key")
		}
	default:
		return fmt.Errorf("unsupported type %q (expected %q, %q or %q)", u.Type, UpstreamSOCKS5, UpstreamSSH, UpstreamGroup)
	}
	return nil
}

func validatePort(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%d out of range (1-65535)", p)
	}
	return nil
}
