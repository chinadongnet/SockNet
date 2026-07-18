package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	socks5 "github.com/things-go/go-socks5"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/logging"
)

// countingListener counts accepted connections so tests can prove traffic
// actually traversed the SOCKS5 upstream.
type countingListener struct {
	net.Listener
	accepts atomic.Int64
}

func (l *countingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.accepts.Add(1)
	}
	return c, err
}

// startSOCKS5 starts an in-process SOCKS5 server on an ephemeral port. If creds
// is non-empty it requires username/password auth. It returns the host:port and
// the counting listener.
func startSOCKS5(t *testing.T, creds map[string]string) (string, *countingListener) {
	t.Helper()
	var opts []socks5.Option
	if len(creds) > 0 {
		opts = append(opts, socks5.WithCredential(socks5.StaticCredentials(creds)))
	}
	srv := socks5.NewServer(opts...)

	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen socks5: %v", err)
	}
	ln := &countingListener{Listener: raw}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), ln
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startEngine starts an engine with the given upstream config on an ephemeral
// local port and returns the engine and the local proxy URL.
func startEngine(t *testing.T, up config.UpstreamConfig, localAuth *config.BasicAuth) (*Engine, string) {
	t.Helper()
	port := freePort(t)
	inst := config.Instance{
		ID: "test", Name: "test", Enabled: true,
		Upstream: up,
		Listen:   config.ListenConfig{Host: "127.0.0.1", Port: port, Auth: localAuth},
	}
	eng := New(core.NopEvents{}, logging.NewRing(200))
	if err := eng.Start(inst); err != nil {
		t.Fatalf("engine start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = eng.Stop(ctx)
	})
	return eng, fmt.Sprintf("http://127.0.0.1:%d", port)
}

// proxyClient builds an http.Client routed through proxyURL, optionally trusting
// the given TLS server's certificate for CONNECT/HTTPS tests.
func proxyClient(t *testing.T, proxyURL string, trust *httptest.Server) *http.Client {
	t.Helper()
	pu, err := url.Parse(proxyURL)
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}
	tr := &http.Transport{Proxy: http.ProxyURL(pu)}
	if trust != nil {
		pool := x509.NewCertPool()
		pool.AddCert(trust.Certificate())
		tr.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

func socksUpstream(addr, user, pass string) config.UpstreamConfig {
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)
	return config.UpstreamConfig{ID: "test", Type: "socks5", Host: host, Port: port, Username: user, Password: pass}
}

func TestPlainHTTPForwardThroughSOCKS5(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "hello-http")
	}))
	defer target.Close()

	sAddr, sLn := startSOCKS5(t, map[string]string{"u": "p"})
	_, proxyURL := startEngine(t, socksUpstream(sAddr, "u", "p"), nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via proxy: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "hello-http" {
		t.Fatalf("body = %q, want hello-http", body)
	}
	if sLn.accepts.Load() == 0 {
		t.Fatal("expected the request to traverse the SOCKS5 upstream")
	}
}

func TestHTTPSConnectTunnelThroughSOCKS5(t *testing.T) {
	const payload = "hello-https-tunnel"
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, payload)
	}))
	defer target.Close()

	sAddr, sLn := startSOCKS5(t, map[string]string{"u": "p"})
	eng, proxyURL := startEngine(t, socksUpstream(sAddr, "u", "p"), nil)

	client := proxyClient(t, proxyURL, target)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("HTTPS GET via CONNECT: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != payload {
		t.Fatalf("body = %q, want %q", body, payload)
	}
	if sLn.accepts.Load() == 0 {
		t.Fatal("expected the tunnel to traverse the SOCKS5 upstream")
	}
	// Stats: the tunnel should have accounted downstream bytes for the payload.
	snap := eng.Snapshot()
	if snap.BytesDown < int64(len(payload)) {
		t.Errorf("BytesDown = %d, want >= %d", snap.BytesDown, len(payload))
	}
	if snap.TotalConns == 0 {
		t.Errorf("TotalConns = 0, want > 0")
	}
}

func TestWrongUpstreamPasswordReturns502(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer target.Close()

	sAddr, _ := startSOCKS5(t, map[string]string{"u": "p"})
	_, proxyURL := startEngine(t, socksUpstream(sAddr, "u", "WRONG"), nil)

	client := proxyClient(t, proxyURL, target)
	_, err := client.Get(target.URL)
	// The CONNECT gets a 502 from our proxy; the client surfaces it as an error.
	if err == nil {
		t.Fatal("expected error when upstream auth fails")
	}
	if !strings.Contains(err.Error(), "502") && !strings.Contains(err.Error(), "Bad Gateway") {
		t.Fatalf("expected 502/Bad Gateway, got %v", err)
	}
}

func TestUpstreamUnreachableReturns502(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer target.Close()

	// Point the upstream at a closed port.
	dead := freePort(t)
	up := config.UpstreamConfig{ID: "dead", Type: "socks5", Host: "127.0.0.1", Port: dead}
	_, proxyURL := startEngine(t, up, nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL) // plain HTTP -> 502 response object
	if err != nil {
		// Some clients surface it as an error; either is acceptable.
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
}

func TestLocalProxyAuthChallenge(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok")
	}))
	defer target.Close()

	sAddr, _ := startSOCKS5(t, nil)
	auth := &config.BasicAuth{Username: "local", Password: "secret"}
	_, proxyURL := startEngine(t, socksUpstream(sAddr, "", ""), auth)

	// No credentials -> expect 407 with challenge (plain HTTP so we can read it).
	noCreds := proxyClient(t, proxyURL, nil)
	resp, err := noCreds.Get(target.URL)
	if err != nil {
		t.Fatalf("GET without creds: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("status = %d, want 407", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Proxy-Authenticate"), "Basic") {
		t.Fatalf("missing Proxy-Authenticate challenge: %v", resp.Header)
	}

	// Correct credentials -> success.
	pu, _ := url.Parse(proxyURL)
	pu.User = url.UserPassword("local", "secret")
	withCreds := proxyClient(t, pu.String(), nil)
	resp2, err := withCreds.Get(target.URL)
	if err != nil {
		t.Fatalf("GET with creds: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("authed status = %d, want 200", resp2.StatusCode)
	}
}

func TestGroupFailoverThroughDeadMember(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "via-group")
	}))
	defer target.Close()

	// Member 1 is a closed port; member 2 is a live SOCKS5 server.
	dead := freePort(t)
	sAddr, sLn := startSOCKS5(t, nil)
	live := socksUpstream(sAddr, "", "")
	live.ID = "live"
	group := config.UpstreamConfig{
		ID: "grp", Type: config.UpstreamGroup, Strategy: config.StrategyFailover,
		Members: []config.UpstreamConfig{
			{ID: "dead", Type: "socks5", Host: "127.0.0.1", Port: dead},
			live,
		},
	}
	_, proxyURL := startEngine(t, group, nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via group proxy: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "via-group" {
		t.Fatalf("body = %q, want via-group", body)
	}
	if sLn.accepts.Load() == 0 {
		t.Fatal("expected traffic to fail over to the live member")
	}
}

func TestStopReleasesPort(t *testing.T) {
	sAddr, _ := startSOCKS5(t, nil)
	port := freePort(t)
	inst := config.Instance{
		ID: "t", Name: "t", Enabled: true,
		Upstream: socksUpstream(sAddr, "", ""),
		Listen:   config.ListenConfig{Host: "127.0.0.1", Port: port},
	}
	eng := New(core.NopEvents{}, logging.NewRing(50))
	if err := eng.Start(inst); err != nil {
		t.Fatalf("start: %v", err)
	}
	if eng.State() != core.StateRunning {
		t.Fatalf("state = %v, want running", eng.State())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := eng.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if eng.State() != core.StateStopped {
		t.Fatalf("state = %v, want stopped", eng.State())
	}

	// The port must be immediately reusable.
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("port not released: %v", err)
	}
	_ = l.Close()
}

func TestStartPortConflict(t *testing.T) {
	sAddr, _ := startSOCKS5(t, nil)
	port := freePort(t)
	// Occupy the port.
	blocker, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer blocker.Close()

	inst := config.Instance{
		ID: "t", Name: "t", Enabled: true,
		Upstream: socksUpstream(sAddr, "", ""),
		Listen:   config.ListenConfig{Host: "127.0.0.1", Port: port},
	}
	eng := New(core.NopEvents{}, logging.NewRing(50))
	err = eng.Start(inst)
	if err == nil {
		t.Fatal("expected bind error on port conflict")
	}
	if eng.State() != core.StateError {
		t.Fatalf("state = %v, want error", eng.State())
	}
}
