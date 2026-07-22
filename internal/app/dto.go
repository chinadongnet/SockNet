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

// ExportResult reports the outcome of writing the config to a chosen file.
// Cancelled = the user dismissed the save dialog (Exported false, no Error).
type ExportResult struct {
	Exported bool   `json:"exported"`
	Path     string `json:"path,omitempty"`
	Error    string `json:"error,omitempty"`
}
