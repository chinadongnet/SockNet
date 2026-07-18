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

// ExportResult reports the outcome of writing the config to a chosen file.
// Cancelled = the user dismissed the save dialog (Exported false, no Error).
type ExportResult struct {
	Exported bool   `json:"exported"`
	Path     string `json:"path,omitempty"`
	Error    string `json:"error,omitempty"`
}
