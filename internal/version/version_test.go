package version

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.3.0", "0.3.0", 0},
		{"v0.3.0", "0.3.0", 0},   // leading v is cosmetic
		{"1.2", "1.2.0", 0},      // missing components are zero
		{"0.4.0", "0.3.9", 1},    // minor beats patch
		{"0.3.0", "0.10.0", -1},  // numeric, not lexical
		{"1.0.0", "0.99.99", 1},  //
		{"1.0.0-rc1", "1.0.0", -1}, // pre-release precedes its release
		{"1.0.0-rc2", "1.0.0-rc1", 1},
		{"1.0.0+build.5", "1.0.0", 0}, // build metadata is ignored
		{"garbage", "0.0.0", 0},       // unparseable degrades to zeros
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
		if got := Compare(c.b, c.a); got != -c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d (antisymmetry)", c.b, c.a, got, -c.want)
		}
	}
}

func TestIsNewer(t *testing.T) {
	if !IsNewer("0.3.0", "v0.4.0") {
		t.Error("v0.4.0 should be newer than 0.3.0")
	}
	if IsNewer("0.3.0", "0.3.0") {
		t.Error("the same version is not newer")
	}
	if IsNewer("0.3.0", "") {
		t.Error("an empty tag is never newer")
	}
	if IsNewer("1.0.0", "1.0.0-rc1") {
		t.Error("a pre-release of the current version is not newer")
	}
}

// TestVersionMatchesWailsJSON keeps the Go constant and the installer/exe
// metadata from drifting apart — they are what the user compares when a release
// looks wrong.
func TestVersionMatchesWailsJSON(t *testing.T) {
	b, err := os.ReadFile("../../wails.json")
	if err != nil {
		t.Fatalf("read wails.json: %v", err)
	}
	var cfg struct {
		Info struct {
			ProductVersion string `json:"productVersion"`
		} `json:"info"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("parse wails.json: %v", err)
	}
	want := strings.TrimPrefix(Version, "v")
	if cfg.Info.ProductVersion != want {
		t.Errorf("wails.json productVersion = %q, but version.Version = %q — update both", cfg.Info.ProductVersion, want)
	}
}
