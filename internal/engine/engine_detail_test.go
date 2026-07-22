package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/logging"
)

// startEngineDetail starts an engine wired to rec, so the proxies record
// per-connection detail. Mirrors startEngine otherwise.
func startEngineDetail(t *testing.T, up config.UpstreamConfig, rec *flowlog.Recorder) string {
	url, _ := startEngineDetailRing(t, up, rec)
	return url
}

// startEngineDetailRing also returns the log ring, so tests can assert what the
// proxy retains in the shared log.
func startEngineDetailRing(t *testing.T, up config.UpstreamConfig, rec *flowlog.Recorder) (string, *logging.Ring) {
	t.Helper()
	port := freePort(t)
	inst := config.Instance{
		ID: "test", Name: "线路A", Enabled: true,
		Upstream: up,
		Listen:   config.ListenConfig{Host: "127.0.0.1", Port: port},
	}
	ring := logging.NewRing(200)
	eng := New(core.NopEvents{}, ring)
	eng.SetDetailRecorder(rec)
	if err := eng.Start(inst); err != nil {
		t.Fatalf("engine start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = eng.Stop(ctx)
	})
	return fmt.Sprintf("http://127.0.0.1:%d", port), ring
}

// TestDetailLogRecordsPlainHTTP checks a forwarded HTTP request lands in the
// detail log with its URL, port, status and byte counts.
func TestDetailLogRecordsPlainHTTP(t *testing.T) {
	body := "detail-body"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer target.Close()

	rec := flowlog.New()
	rec.SetEnabled(true)
	upAddr, _ := startSOCKS5(t, nil)
	proxyURL := startEngineDetail(t, socksUpstream(upAddr, "", ""), rec)

	resp, err := proxyClient(t, proxyURL, nil).Get(target.URL + "/some/path")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	recs := rec.Records(0)
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Proto != "HTTP" {
		t.Errorf("proto = %q, want HTTP", r.Proto)
	}
	if r.Line != "线路A" {
		t.Errorf("line = %q, want 线路A", r.Line)
	}
	if r.Method != "GET" || r.URL != target.URL+"/some/path" {
		t.Errorf("method/url = %q %q", r.Method, r.URL)
	}
	if r.Status != http.StatusOK {
		t.Errorf("status = %d, want 200", r.Status)
	}
	// httptest listens on 127.0.0.1, so the host is an IP literal and the port
	// is the target's — both are known locally.
	wantHost, wantPortStr, _ := net.SplitHostPort(target.Listener.Addr().String())
	wantPort, _ := strconv.Atoi(wantPortStr)
	if r.Host != wantHost || r.Port != wantPort {
		t.Errorf("host:port = %s:%d, want %s:%d", r.Host, r.Port, wantHost, wantPort)
	}
	// The host was already an IP literal, so IP is known even through a tunnel.
	if r.IP != wantHost {
		t.Errorf("ip = %q, want %q", r.IP, wantHost)
	}
	if r.BytesDown < int64(len(body)) {
		t.Errorf("bytesDown = %d, want >= %d", r.BytesDown, len(body))
	}
	if r.Active {
		t.Error("completed request should not be Active")
	}
}

// TestDetailLogRecordsCONNECT checks a CONNECT tunnel is recorded with its
// target port and tunnelled byte counts.
func TestDetailLogRecordsCONNECT(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "tls-body")
	}))
	defer target.Close()

	rec := flowlog.New()
	rec.SetEnabled(true)
	upAddr, _ := startSOCKS5(t, nil)
	proxyURL := startEngineDetail(t, socksUpstream(upAddr, "", ""), rec)

	resp, err := proxyClient(t, proxyURL, target).Get(target.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	var got *flowlog.Record
	for _, r := range rec.Records(0) {
		if r.Proto == "CONNECT" {
			rr := r
			got = &rr
			break
		}
	}
	if got == nil {
		t.Fatalf("no CONNECT record: %+v", rec.Records(0))
	}
	if got.URL != "" {
		t.Errorf("CONNECT must not carry a URL (it is encrypted), got %q", got.URL)
	}
	_, portStr, _ := net.SplitHostPort(target.Listener.Addr().String())
	wantPort, _ := strconv.Atoi(portStr)
	if got.Port != wantPort {
		t.Errorf("port = %d, want %d", got.Port, wantPort)
	}
	if got.BytesUp <= 0 || got.BytesDown <= 0 {
		t.Errorf("tunnel bytes = %d/%d, want both > 0", got.BytesUp, got.BytesDown)
	}
}

// TestDetailLogDisabledRecordsNothing proves the feature is inert when off —
// the default — so no destination metadata is retained.
func TestDetailLogDisabledRecordsNothing(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "x")
	}))
	defer target.Close()

	rec := flowlog.New() // left disabled
	upAddr, _ := startSOCKS5(t, nil)
	proxyURL := startEngineDetail(t, socksUpstream(upAddr, "", ""), rec)

	resp, err := proxyClient(t, proxyURL, nil).Get(target.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	if got := rec.Records(0); len(got) != 0 {
		t.Fatalf("disabled recorder captured %d records: %+v", len(got), got)
	}
}

// TestDetailLogCountsChunkedUpload proves the upload counter measures bytes the
// transport actually reads, not the declared Content-Length: a chunked body has
// ContentLength == -1 and would otherwise be recorded as zero.
func TestDetailLogCountsChunkedUpload(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, "ok")
	}))
	defer target.Close()

	rec := flowlog.New()
	rec.SetEnabled(true)
	upAddr, _ := startSOCKS5(t, nil)
	proxyURL := startEngineDetail(t, socksUpstream(upAddr, "", ""), rec)

	payload := strings.Repeat("x", 4096)
	// An io.Reader that is not a *bytes.Reader/Buffer leaves ContentLength at -1,
	// so the request is sent chunked.
	req, err := http.NewRequest(http.MethodPost, target.URL, struct{ io.Reader }{strings.NewReader(payload)})
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	// For an opaque reader net/http leaves the length unknown (0 or -1) and sends
	// the body chunked — exactly the case where trusting ContentLength counts 0.
	if req.ContentLength > 0 {
		t.Fatalf("precondition: want unknown ContentLength, got %d", req.ContentLength)
	}
	resp, err := proxyClient(t, proxyURL, nil).Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	recs := rec.Records(0)
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1", len(recs))
	}
	if recs[0].BytesUp < int64(len(payload)) {
		t.Errorf("bytesUp = %d, want >= %d (chunked upload undercounted)", recs[0].BytesUp, len(payload))
	}
}

// TestLogRedactsURLPathUnlessDetailEnabled pins the privacy contract: the shared
// log ring keeps the target host for diagnostics, but a URL's path and query are
// only retained once the user opts into detail statistics.
func TestLogRedactsURLPathUnlessDetailEnabled(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok")
	}))
	defer target.Close()

	const secretPath = "/secret-path?token=shhh"

	for _, tc := range []struct{ name string; on, wantPath bool }{
		{"detail off redacts path", false, false},
		{"detail on keeps full url", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := flowlog.New()
			rec.SetEnabled(tc.on)
			upAddr, _ := startSOCKS5(t, nil)
			proxyURL, ring := startEngineDetailRing(t, socksUpstream(upAddr, "", ""), rec)

			resp, err := proxyClient(t, proxyURL, nil).Get(target.URL + secretPath)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()

			var logged string
			for _, e := range ring.Recent(0) {
				logged += e.Msg + "\n"
			}
			if got := strings.Contains(logged, "secret-path"); got != tc.wantPath {
				t.Errorf("path present in log = %v, want %v\nlog:\n%s", got, tc.wantPath, logged)
			}
			if strings.Contains(logged, "token=shhh") != tc.wantPath {
				t.Errorf("query present in log = %v, want %v", !tc.wantPath, tc.wantPath)
			}
			// The host stays either way — it is needed to diagnose the proxy.
			host, _, _ := net.SplitHostPort(target.Listener.Addr().String())
			if !strings.Contains(logged, host) {
				t.Errorf("target host missing from log:\n%s", logged)
			}
		})
	}
}

// TestDetailLogNilRecorderIsSafe proves an engine with no recorder attached (the
// production path when the app never enables it) still proxies normally.
func TestDetailLogNilRecorderIsSafe(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok-nil")
	}))
	defer target.Close()

	upAddr, _ := startSOCKS5(t, nil)
	proxyURL := startEngineDetail(t, socksUpstream(upAddr, "", ""), nil)

	resp, err := proxyClient(t, proxyURL, nil).Get(target.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok-nil" {
		t.Fatalf("body = %q", b)
	}
}
