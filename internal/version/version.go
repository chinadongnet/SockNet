// Package version carries the application version and the semantic-version
// comparison the update check uses. It is pure Go with no dependencies so both
// the Wails layer and tests can use it freely.
package version

import (
	"strconv"
	"strings"
)

// Version is this build's version and the single source of truth for the UI
// badge and the update check. Keep wails.json's productVersion in sync — the
// package test enforces that. A release build may override it without editing
// source:
//
//	go build -ldflags "-X github.com/chinadong/socknet/internal/version.Version=0.4.0"
var Version = "0.3.0"

// Display returns the version as shown in the UI ("v0.3.0").
func Display() string { return "v" + strings.TrimPrefix(Version, "v") }

// Compare orders two semantic versions, tolerating a leading "v" and ignoring
// build metadata ("+build.5"). It returns -1 if a < b, 0 if they are equal, and
// +1 if a > b. Missing components count as 0, so "1.2" == "1.2.0"; non-numeric
// components count as 0 rather than failing, since a malformed tag upstream
// should not make the update check error out.
//
// A pre-release sorts before its release ("1.0.0-rc1" < "1.0.0"), per semver;
// two pre-releases of the same version are compared as plain strings, which is
// not the full semver identifier rule but is enough for tags like "-rc1"/"-rc2".
func Compare(a, b string) int {
	an, ap := split(a)
	bn, bp := split(b)
	for i := 0; i < len(an) || i < len(bn); i++ {
		x, y := at(an, i), at(bn, i)
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case ap == bp:
		return 0
	case ap == "": // a is a release, b is a pre-release of the same version
		return 1
	case bp == "":
		return -1
	case ap < bp:
		return -1
	default:
		return 1
	}
}

// IsNewer reports whether candidate is a strictly newer version than current.
// An empty or unparseable candidate is never newer.
func IsNewer(current, candidate string) bool {
	if strings.TrimSpace(candidate) == "" {
		return false
	}
	return Compare(candidate, current) > 0
}

// split separates a version into its numeric components and its pre-release
// suffix, after stripping a leading "v" and any build metadata.
func split(v string) ([]int, string) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	pre := ""
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre, v = v[i+1:], v[:i]
	}
	parts := strings.Split(v, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, _ := strconv.Atoi(strings.TrimSpace(p)) // non-numeric -> 0
		nums = append(nums, n)
	}
	return nums, pre
}

func at(ns []int, i int) int {
	if i < len(ns) {
		return ns[i]
	}
	return 0
}
