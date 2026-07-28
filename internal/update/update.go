// Package update checks GitHub Releases for a newer SockNet build. It only ever
// reads: it fetches the latest release's metadata and reports it. Downloading or
// installing is left to the user, who follows the release URL in a browser.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/chinadong/socknet/internal/version"
)

// GitHub endpoints for this project.
const (
	// DefaultAPI returns the newest non-draft, non-prerelease release.
	DefaultAPI = "https://api.github.com/repos/chinadongnet/SockNet/releases/latest"
	// ReleasesPage is opened in the user's browser to download a new version.
	ReleasesPage = "https://github.com/chinadongnet/SockNet/releases/latest"
)

// maxBody caps how much of the API response is read; release notes can be long
// and there is no reason to buffer an unbounded body from a remote host.
const maxBody = 512 << 10

// Release is the subset of the GitHub release payload the UI shows.
type Release struct {
	Tag         string    `json:"tag_name"`
	Name        string    `json:"name"`
	URL         string    `json:"html_url"`
	Notes       string    `json:"body"`
	PublishedAt time.Time `json:"published_at"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
}

// Checker fetches release metadata. The zero value is usable and talks to
// DefaultAPI with a 15s timeout; tests substitute API and Client.
type Checker struct {
	API    string
	Client *http.Client
}

// Latest returns the newest published release.
func (c Checker) Latest(ctx context.Context) (Release, error) {
	api := c.API
	if api == "" {
		api = DefaultAPI
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "SockNet/"+version.Version)

	resp, err := client.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Release{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Release{}, statusError(resp, body)
	}
	var rel Release
	if err := json.Unmarshal(body, &rel); err != nil {
		return Release{}, fmt.Errorf("解析 GitHub 响应失败: %w", err)
	}
	if strings.TrimSpace(rel.Tag) == "" {
		return Release{}, fmt.Errorf("GitHub 未返回版本号")
	}
	return rel, nil
}

// statusError turns a non-200 response into a message worth showing a user: the
// two cases they can act on are "no release published yet" and "rate limited".
func statusError(resp *http.Response, body []byte) error {
	switch resp.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("仓库还没有发布任何版本")
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return fmt.Errorf("GitHub API 访问频率超限，请稍后再试")
		}
	}
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Message != "" {
		return fmt.Errorf("GitHub 返回 %d: %s", resp.StatusCode, e.Message)
	}
	return fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
}
