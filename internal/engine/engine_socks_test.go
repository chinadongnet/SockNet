package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/chinadong/socknet/internal/config"
)

// localCreds is the local-proxy credential pair used by the auth test.
var localCreds = config.BasicAuth{Username: "sockuser", Password: "sockpass"}

// socksClient builds an http.Client whose connections go through the engine's
// local port speaking SOCKS5 (not HTTP proxying).
func socksClient(t *testing.T, proxyURL string, auth *proxy.Auth) *http.Client {
	t.Helper()
	addr := strings.TrimPrefix(proxyURL, "http://")
	d, err := proxy.SOCKS5("tcp", addr, auth, proxy.Direct)
	if err != nil {
		t.Fatalf("build socks5 client: %v", err)
	}
	cd := d.(proxy.ContextDialer)
	return &http.Client{
		Transport: &http.Transport{DialContext: cd.DialContext},
		Timeout:   5 * time.Second,
	}
}

// TestSOCKS5InboundSharesPortWithHTTP proves the same local port serves both an
// HTTP proxy client and a SOCKS5 client, with traffic traversing the upstream.
func TestSOCKS5InboundSharesPortWithHTTP(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "hello-mixed")
	}))
	defer target.Close()

	upAddr, counting := startSOCKS5(t, nil)
	_, proxyURL := startEngine(t, socksUpstream(upAddr, "", ""), nil)

	for name, client := range map[string]*http.Client{
		"http-proxy":   proxyClient(t, proxyURL, nil),
		"socks5-proxy": socksClient(t, proxyURL, nil),
	} {
		resp, err := client.Get(target.URL)
		if err != nil {
			t.Fatalf("%s get: %v", name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "hello-mixed" {
			t.Fatalf("%s: unexpected body %q", name, body)
		}
	}
	if counting.accepts.Load() == 0 {
		t.Fatal("traffic did not traverse the SOCKS5 upstream")
	}
}

// TestSOCKS5InboundAuth verifies the SOCKS5 side enforces the instance's local
// proxy credentials: wrong password rejected, right password accepted.
func TestSOCKS5InboundAuth(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "authed")
	}))
	defer target.Close()

	upAddr, _ := startSOCKS5(t, nil)
	_, proxyURL := startEngine(t, socksUpstream(upAddr, "", ""), &localCreds)

	if _, err := socksClient(t, proxyURL, &proxy.Auth{User: localCreds.Username, Password: "wrong"}).Get(target.URL); err == nil {
		t.Fatal("expected auth failure with wrong password")
	}
	if _, err := socksClient(t, proxyURL, nil).Get(target.URL); err == nil {
		t.Fatal("expected failure with no credentials")
	}

	resp, err := socksClient(t, proxyURL, &proxy.Auth{User: localCreds.Username, Password: localCreds.Password}).Get(target.URL)
	if err != nil {
		t.Fatalf("authed get: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "authed" {
		t.Fatalf("unexpected body %q", body)
	}
}

// TestSOCKS5InboundDomainTarget verifies domain-name targets are forwarded (the
// upstream resolves them), the normal browser/tool case.
func TestSOCKS5InboundDomainTarget(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "domain-ok")
	}))
	defer target.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))

	upAddr, _ := startSOCKS5(t, nil)
	_, proxyURL := startEngine(t, socksUpstream(upAddr, "", ""), nil)

	client := socksClient(t, proxyURL, nil)
	// "localhost" reaches the SOCKS5 handler as an ATYP=domain request; the mock
	// upstream resolves it back to the loopback target.
	resp, err := client.Get("http://localhost:" + port)
	if err != nil {
		t.Fatalf("domain get: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "domain-ok" {
		t.Fatalf("unexpected body %q", body)
	}
}

// TestSOCKS5InboundStopClosesTunnels verifies graceful stop force-closes live
// SOCKS5 tunnels (they are hijacked from http.Server's accounting).
func TestSOCKS5InboundStopClosesTunnels(t *testing.T) {
	hold := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-hold
	}))
	defer func() { close(hold); target.Close() }()

	upAddr, _ := startSOCKS5(t, nil)
	eng, proxyURL := startEngine(t, socksUpstream(upAddr, "", ""), nil)

	addr := strings.TrimPrefix(proxyURL, "http://")
	d, err := proxy.SOCKS5("tcp", addr, nil, proxy.Direct)
	if err != nil {
		t.Fatalf("build socks5 client: %v", err)
	}
	conn, err := d.Dial("tcp", strings.TrimPrefix(target.URL, "http://"))
	if err != nil {
		t.Fatalf("socks dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := eng.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.Copy(io.Discard, conn); err != nil && !strings.Contains(err.Error(), "closed") &&
		!strings.Contains(err.Error(), "reset") && !strings.Contains(err.Error(), "EOF") {
		// The tunnel must end promptly rather than hitting the read deadline.
		t.Fatalf("tunnel not closed by stop: %v", err)
	}
}
