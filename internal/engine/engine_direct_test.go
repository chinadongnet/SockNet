package engine

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/chinadong/socknet/internal/config"
)

// TestDirectUpstreamServesHTTPAndSOCKS5 proves a direct-egress line (no remote
// server) publishes the local network as both an HTTP and a SOCKS5 proxy.
func TestDirectUpstreamServesHTTPAndSOCKS5(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "hello-direct")
	}))
	defer target.Close()

	up := config.UpstreamConfig{ID: "direct-line", Type: config.UpstreamDirect}
	_, proxyURL := startEngine(t, up, nil)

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
		if string(body) != "hello-direct" {
			t.Fatalf("%s: unexpected body %q", name, body)
		}
	}
}

// TestDirectUpstreamBoundToLoopback verifies the egress bind address is honored:
// bound to 127.0.0.1 the proxy reaches loopback targets, and the connection to
// the target originates from the bound address.
func TestDirectUpstreamBoundToLoopback(t *testing.T) {
	var remoteAddr string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteAddr = r.RemoteAddr
		fmt.Fprint(w, "bound")
	}))
	defer target.Close()

	up := config.UpstreamConfig{ID: "direct-bound", Type: config.UpstreamDirect, LocalIP: "127.0.0.1"}
	_, proxyURL := startEngine(t, up, nil)

	resp, err := proxyClient(t, proxyURL, nil).Get(target.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if remoteAddr == "" || remoteAddr[:len("127.0.0.1")] != "127.0.0.1" {
		t.Fatalf("expected connection from 127.0.0.1, got %q", remoteAddr)
	}
}
