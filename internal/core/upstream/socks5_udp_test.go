package upstream

import (
	"context"
	"net"
	"testing"
	"time"

	socks5 "github.com/things-go/go-socks5"

	"github.com/chinadong/socknet/internal/config"
)

// startUDPEcho starts a UDP echo server and returns its address.
func startUDPEcho(t *testing.T) *net.UDPAddr {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("udp echo listen: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:n], from)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr)
}

// startSOCKS5UDP starts an in-process SOCKS5 server (supports UDP ASSOCIATE).
func startSOCKS5UDP(t *testing.T, creds map[string]string) string {
	t.Helper()
	var opts []socks5.Option
	if len(creds) > 0 {
		opts = append(opts, socks5.WithCredential(socks5.StaticCredentials(creds)))
	}
	srv := socks5.NewServer(opts...)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen socks5: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String()
}

func socksCfg(t *testing.T, addr, user, pass string) config.UpstreamConfig {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := net.LookupPort("tcp", portStr)
	return config.UpstreamConfig{ID: "s", Type: "socks5", Host: host, Port: port, Username: user, Password: pass}
}

func testUDPRoundTrip(t *testing.T, creds map[string]string, user, pass string) {
	echo := startUDPEcho(t)
	sAddr := startSOCKS5UDP(t, creds)
	up, err := NewSOCKS5(socksCfg(t, sAddr, user, pass), 5*time.Second)
	if err != nil {
		t.Fatalf("NewSOCKS5: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pc, err := up.ListenPacket(ctx, "udp", echo.String())
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer pc.Close()

	const payload = "ping-through-socks"
	if _, err := pc.WriteTo([]byte(payload), echo); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	n, from, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if string(buf[:n]) != payload {
		t.Fatalf("payload = %q, want %q", buf[:n], payload)
	}
	// tun2socks' symmetric-NAT filter compares this string against the flow
	// destination, so it must round-trip exactly.
	if from.String() != echo.String() {
		t.Fatalf("from = %v, want %v", from, echo)
	}
}

func TestSOCKS5UDPAssociateNoAuth(t *testing.T) {
	testUDPRoundTrip(t, nil, "", "")
}

func TestSOCKS5UDPAssociateWithAuth(t *testing.T) {
	testUDPRoundTrip(t, map[string]string{"u": "p"}, "u", "p")
}

func TestGroupUDPDelegatesToCapableMember(t *testing.T) {
	echo := startUDPEcho(t)
	sAddr := startSOCKS5UDP(t, nil)
	member, err := NewSOCKS5(socksCfg(t, sAddr, "", ""), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// First member has no UDP support at all; the group must skip it.
	noUDP := &fakeUp{name: "no-udp"}
	g := mustGroup(t, config.StrategyFailover, noUDP, member)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pc, err := g.ListenPacket(ctx, "udp", echo.String())
	if err != nil {
		t.Fatalf("group ListenPacket: %v", err)
	}
	defer pc.Close()

	if _, err := pc.WriteTo([]byte("hi"), echo); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	n, _, err := pc.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "hi" {
		t.Fatalf("echo through group failed: n=%d err=%v", n, err)
	}
}

func TestGroupUDPNoCapableMember(t *testing.T) {
	g := mustGroup(t, config.StrategyFailover, &fakeUp{name: "a"})
	if _, err := g.ListenPacket(context.Background(), "udp", "1.1.1.1:53"); err == nil {
		t.Fatal("expected error when no member supports UDP")
	}
}
