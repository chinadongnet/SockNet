package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLatestParsesRelease(t *testing.T) {
	var gotAccept, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept, gotUA = r.Header.Get("Accept"), r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"tag_name": "v0.4.0",
			"name": "v0.4.0 — 更新检查",
			"html_url": "https://github.com/chinadongnet/SockNet/releases/tag/v0.4.0",
			"body": "### 新增\n- 版本检查",
			"published_at": "2026-08-01T10:00:00Z",
			"prerelease": false,
			"draft": false
		}`))
	}))
	defer srv.Close()

	rel, err := Checker{API: srv.URL, Client: srv.Client()}.Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel.Tag != "v0.4.0" {
		t.Errorf("tag = %q, want v0.4.0", rel.Tag)
	}
	if rel.URL == "" || rel.Notes == "" {
		t.Errorf("url/notes not parsed: %+v", rel)
	}
	if rel.PublishedAt.Year() != 2026 {
		t.Errorf("publishedAt = %v", rel.PublishedAt)
	}
	if !strings.Contains(gotAccept, "github") || !strings.HasPrefix(gotUA, "SockNet/") {
		t.Errorf("headers not set: accept=%q ua=%q", gotAccept, gotUA)
	}
}

func TestLatestErrors(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{"no releases", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"Not Found"}`))
		}, "还没有发布"},
		{"rate limited", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		}, "频率超限"},
		{"empty tag", func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"tag_name":""}`))
		}, "未返回版本号"},
		{"malformed", func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`not json`))
		}, "解析"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(c.handler)
			defer srv.Close()
			_, err := Checker{API: srv.URL, Client: srv.Client()}.Latest(context.Background())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to mention %q", err, c.want)
			}
		})
	}
}
