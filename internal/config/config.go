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
}

// Instance is one upstream + its local HTTP proxy + its optional virtual NIC.
type Instance struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Enabled  bool           `json:"enabled"`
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

	// SSH-specific (Type == "ssh").
	PrivateKey string `json:"privateKey,omitempty"` // PEM private key / certificate contents (or a file path).
	Passphrase string `json:"passphrase,omitempty"` // optional passphrase protecting the private key.
	HostKey    string `json:"hostKey,omitempty"`    // optional SHA256 host fingerprint ("SHA256:..."); empty = accept any (logged).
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

		if err := inst.Validate(); err != nil {
			return fmt.Errorf("instance %s: %w", label, err)
		}
		if !inst.Enabled {
			continue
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

// Validate checks a single upstream configuration.
func (u UpstreamConfig) Validate() error {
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
		return fmt.Errorf("unsupported type %q (expected %q or %q)", u.Type, UpstreamSOCKS5, UpstreamSSH)
	}
	return nil
}

func validatePort(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%d out of range (1-65535)", p)
	}
	return nil
}
