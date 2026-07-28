package app

// TestResult is returned by TestUpstream after probing an upstream.
type TestResult struct {
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

// PlatformInfo tells the UI what the current OS supports, so it can gate and
// annotate the virtual-NIC feature.
type PlatformInfo struct {
	OS             string `json:"os"`
	TunSupported   bool   `json:"tunSupported"`
	IsAdmin        bool   `json:"isAdmin"`
	VaultSupported bool   `json:"vaultSupported"` // OS credential vault available (Windows)
}

// IPResult is the public (exit) IP as seen through the upstream.
type IPResult struct {
	IP    string `json:"ip"`
	Error string `json:"error,omitempty"`
}

// SpeedResult reports a proxied speed test.
type SpeedResult struct {
	DownloadMbps float64 `json:"downloadMbps"`
	LatencyMs    int64   `json:"latencyMs"`
	Bytes        int64   `json:"bytes"`
	Error        string  `json:"error,omitempty"`
}

// NetInterface is one local NIC address offered as an upstream egress bind IP.
type NetInterface struct {
	Name string `json:"name"` // adapter name, e.g. "以太网"
	IP   string `json:"ip"`   // address literal, e.g. "192.168.21.150"
}

// NetAdapter is one local network adapter with all of its addresses, as shown on
// the dashboard. Unlike NetInterface (which lists only usable egress addresses),
// this includes down and loopback adapters so the view mirrors the OS.
type NetAdapter struct {
	Name     string   `json:"name"`
	Index    int      `json:"index"`
	MAC      string   `json:"mac"`
	MTU      int      `json:"mtu"`
	Up       bool     `json:"up"`
	Loopback bool     `json:"loopback"`
	IPv4     []string `json:"ipv4"` // CIDR form, e.g. "192.168.21.150/24"
	IPv6     []string `json:"ipv6"`
}

// UpdateInfo is the result of a GitHub release check. Current is always filled
// (even on error) so the UI can show the running version from this one call.
// Latest/URL/Notes are empty until a check has succeeded.
type UpdateInfo struct {
	Current     string `json:"current"`               // this build, e.g. "0.3.0"
	Latest      string `json:"latest,omitempty"`      // newest published tag, e.g. "v0.4.0"
	HasUpdate   bool   `json:"hasUpdate"`             // Latest is strictly newer than Current
	URL         string `json:"url,omitempty"`         // release page to open in a browser
	Notes       string `json:"notes,omitempty"`       // release body (markdown, truncated)
	PublishedAt string `json:"publishedAt,omitempty"` // RFC3339
	CheckedAt   string `json:"checkedAt,omitempty"`   // RFC3339; empty = never checked
	Error       string `json:"error,omitempty"`
}

// ExportResult reports the outcome of writing the config to a chosen file.
// Cancelled = the user dismissed the save dialog (Exported false, no Error).
type ExportResult struct {
	Exported bool   `json:"exported"`
	Path     string `json:"path,omitempty"`
	Error    string `json:"error,omitempty"`
}
