package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The README points users at examples/config.example.json as the format
// reference, so it must stay loadable and valid against the real schema. This
// guards it from drifting as fields are added.
func TestExampleConfigIsValid(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "config.example.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read example config: %v", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("example config is not valid JSON for the schema: %v", err)
	}

	// The example ships every line disabled (they are illustrative drafts), which
	// Validate deliberately skips. Enable them so the example is checked as if it
	// were really being run — that is what a user copying it will do.
	for i := range cfg.Instances {
		cfg.Instances[i].Enabled = true
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("example config does not validate: %v", err)
	}

	// It should demonstrate every upstream type the docs advertise.
	seen := map[string]bool{}
	for _, inst := range cfg.Instances {
		seen[inst.Upstream.Type] = true
	}
	for _, want := range []string{UpstreamSSH, UpstreamSOCKS5, UpstreamDirect, UpstreamGroup, UpstreamChain} {
		if !seen[want] {
			t.Errorf("example config has no %q line; the docs advertise it", want)
		}
	}
}
