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

	// DetailSummaryMax caps how many distinct destinations (host:port) the
	// detail-statistics summary accumulates. 0 = flowlog.DefaultSummaryGroups;
	// the recorder clamps to flowlog.MaxSummaryGroups, sized to keep the
	// summary map well under 500 MB even with maximal-length hostnames. Once
	// the cap is reached new destinations fold into a single "other" bucket —
	// collected totals are never evicted.
	DetailSummaryMax int `json:"detailSummaryMax,omitempty"`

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

	// SpeedTestURL overrides the download endpoint the speed test fetches through
	// the proxy. Empty = built-in defaults (tried in order). Users behind the GFW
	// whose proxy exits domestically can point this at a large domestic file; the
	// probe caps the download at ~20MB via a Range request, so any large file works.
	SpeedTestURL string `json:"speedTestURL,omitempty"`
	// IPCheckURL overrides the endpoint queried (through the proxy) to report the
	// exit IP. Empty = built-in defaults (tried in order). It must return the IP
	// as plain text.
	IPCheckURL string `json:"ipCheckURL,omitempty"`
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
	UpstreamChain  = "chain"
)

// IsComposite reports whether an upstream type aggregates other lines by ID
// (via MemberIDs / Members): a group (parallel) or a chain (cascaded).
func IsComposite(t string) bool {
	return t == UpstreamGroup || t == UpstreamChain
}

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

	// Composite-specific (Type == "group" or "chain"): a virtual upstream built
	// from several other lines' upstreams.
	//   - group: dials through one member (failover / racing / load balancing).
	//   - chain: cascades through every member in order (hop 1 → hop 2 → …); the
	//     Nth hop's transport is carried by the (N-1)th, so MemberIDs order is the
	//     jump order. Strategy is unused for chains.
	Strategy  string           `json:"strategy,omitempty"`  // group only: "failover" | "race" | "roundrobin"; empty = failover.
	MemberIDs []string         `json:"memberIds,omitempty"` // instance IDs; group members (any order) or chain hops (ordered).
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
		// Validate the effective instance: resolve its credential + composite
		// members first, so an account-backed line is checked as it will run.
		// ResolveInstance seeds cycle detection with the instance's own ID.
		effective, err := c.ResolveInstance(inst)
		if err != nil {
			return fmt.Errorf("instance %s: %w", label, err)
		}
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
		// A TUN default route would capture a direct-egress upstream's own
		// outbound traffic (it dials the real target from the local NIC) and loop
		// it back into the stack. Reject only when the *terminal* egress can be
		// direct: a plain direct upstream, a group with a direct member, or a
		// chain whose last hop is direct. A direct *first hop* of a chain only
		// binds the outbound NIC for the next hop's server (a bypassed host), so
		// it carries no target traffic and is allowed.
		if egressMayBeDirect(inst.Upstream) {
			return errors.New("virtual NIC (global mode) cannot be combined with a direct-egress upstream")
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
// group / chain member references resolved into concrete upstream configs, ready
// to hand to the engine. The instance's own ID seeds the cycle-detection path so
// a line that (directly or indirectly) references itself is rejected.
func (c Config) ResolveInstance(inst Instance) (Instance, error) {
	up, err := c.resolveUpstream(inst.Upstream, []string{inst.ID})
	if err != nil {
		return inst, err
	}
	inst.Upstream = up
	return inst, nil
}

// ResolveUpstream produces the effective upstream: it applies a referenced auth
// account, and for a composite (group / chain) fills Members from its MemberIDs
// (each member resolved recursively). Plain upstreams are returned unchanged.
func (c Config) ResolveUpstream(u UpstreamConfig) (UpstreamConfig, error) {
	return c.resolveUpstream(u, nil)
}

// resolveUpstream recursively resolves a composite upstream. path holds the
// instance IDs currently being expanded on this branch; revisiting one signals a
// reference cycle (chain ↔ group nesting can form loops, so a real check is
// needed — the old "no nesting" rule no longer suffices).
func (c Config) resolveUpstream(u UpstreamConfig, path []string) (UpstreamConfig, error) {
	u, err := c.applyCredential(u)
	if err != nil {
		return u, err
	}
	if !IsComposite(u.Type) {
		return u, nil
	}
	byID := map[string]Instance{}
	for _, inst := range c.Instances {
		byID[inst.ID] = inst
	}
	members := make([]UpstreamConfig, 0, len(u.MemberIDs))
	for i, mid := range u.MemberIDs {
		for _, p := range path {
			if p == mid {
				return u, fmt.Errorf("检测到线路引用环（%q 间接引用了自身）", mid)
			}
		}
		inst, ok := byID[mid]
		if !ok {
			return u, fmt.Errorf("%s %q 不存在", memberNoun(u.Type, i), mid)
		}
		if err := memberTypeAllowed(u.Type, inst.Upstream.Type, i); err != nil {
			return u, err
		}
		// Descend with mid appended to a fresh copy of path (never share the
		// backing array across sibling iterations).
		next := append(append([]string(nil), path...), mid)
		m, err := c.resolveUpstream(inst.Upstream, next)
		if err != nil {
			return u, err
		}
		// memberTypeAllowed only sees the member's own type; a group at hop 2+
		// could still smuggle in a direct line, which the builder rejects at
		// startup. Catch it here, where the member is fully resolved.
		if u.Type == UpstreamChain && i != 0 && egressMayBeDirect(m) {
			return u, fmt.Errorf("第 %d 跳不能包含直连线路（直连只能出现在链的第一跳）", i+1)
		}
		if inst.Name != "" {
			m.ID = inst.Name
		}
		members = append(members, m)
	}
	u.Members = members
	return u, nil
}

// memberNoun labels a composite member for error messages.
func memberNoun(parentType string, idx int) string {
	if parentType == UpstreamChain {
		return fmt.Sprintf("第 %d 跳线路", idx+1)
	}
	return "线路组成员"
}

// memberTypeAllowed enforces the nesting matrix: a group may contain anything but
// another group; a chain may contain a group but not another chain, and a direct
// egress only as its first hop.
func memberTypeAllowed(parentType, childType string, idx int) error {
	switch parentType {
	case UpstreamGroup:
		if childType == UpstreamGroup {
			return errors.New("线路组成员不能是线路组")
		}
	case UpstreamChain:
		if childType == UpstreamChain {
			return fmt.Errorf("第 %d 跳不能是另一条链式代理", idx+1)
		}
		if childType == UpstreamDirect && idx != 0 {
			return fmt.Errorf("第 %d 跳不能是直连线路（直连只能作为链的第一跳）", idx+1)
		}
	}
	return nil
}

// BypassHosts returns the upstream server hosts that must be excluded from a TUN
// default route to avoid a routing loop — i.e. the hosts the local machine dials
// directly. Plain upstream: its own host. Group: every member's hosts (any could
// be dialed locally). Chain: only the hosts reached from the local machine, which
// is every hop that could be reached from the local machine: hop 1 always, and
// each later hop whose predecessors could all pass through directly (a direct
// line, or a group containing one, binds the local NIC instead of tunnelling, so
// the next hop's server is then dialed locally too). The first hop that always
// tunnels ends the walk; hops beyond it are reached inside the tunnel and must
// not be bypassed.
func (u UpstreamConfig) BypassHosts() []string {
	switch u.Type {
	case UpstreamGroup:
		hosts := make([]string, 0, len(u.Members))
		for _, m := range u.Members {
			hosts = append(hosts, m.BypassHosts()...)
		}
		return hosts
	case UpstreamChain:
		var hosts []string
		for _, m := range u.Members {
			hosts = append(hosts, m.BypassHosts()...)
			if !egressMayBeDirect(m) {
				break // this hop always tunnels; later hops are dialed inside it
			}
		}
		return hosts
	default:
		if u.Host == "" { // direct egress: no server to bypass
			return nil
		}
		return []string{u.Host}
	}
}

// egressMayBeDirect reports whether the upstream's terminal egress could be a
// direct (local-NIC) exit — the case a TUN default route must reject. Only the
// last hop of a chain is an egress; any group member can be.
func egressMayBeDirect(u UpstreamConfig) bool {
	switch u.Type {
	case UpstreamDirect:
		return true
	case UpstreamGroup:
		for _, m := range u.Members {
			if egressMayBeDirect(m) {
				return true
			}
		}
		return false
	case UpstreamChain:
		if len(u.Members) == 0 {
			return false
		}
		return egressMayBeDirect(u.Members[len(u.Members)-1])
	default:
		return false
	}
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
	if u.Type == UpstreamChain {
		if u.Strategy != "" {
			return errors.New("链式代理不使用线路组策略")
		}
		if len(u.MemberIDs) < 2 && len(u.Members) < 2 {
			return errors.New("链式代理至少需要两跳线路")
		}
		for i, m := range u.Members {
			if m.Type == UpstreamChain {
				return fmt.Errorf("第 %d 跳不能是另一条链式代理", i+1)
			}
			if m.Type == UpstreamDirect && i != 0 {
				return fmt.Errorf("第 %d 跳不能是直连线路（直连只能作为链的第一跳）", i+1)
			}
			if err := m.Validate(); err != nil {
				return fmt.Errorf("第 %d 跳: %w", i+1, err)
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
		return fmt.Errorf("unsupported type %q (expected %q, %q, %q, %q or %q)", u.Type, UpstreamSOCKS5, UpstreamSSH, UpstreamDirect, UpstreamGroup, UpstreamChain)
	}
	return nil
}

func validatePort(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%d out of range (1-65535)", p)
	}
	return nil
}
