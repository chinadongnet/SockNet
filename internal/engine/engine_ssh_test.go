package engine

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/chinadong/socknet/internal/config"
)

// directTCPIPMsg is the "direct-tcpip" channel open payload (RFC 4254 §7.2).
type directTCPIPMsg struct {
	DestAddr string
	DestPort uint32
	SrcAddr  string
	SrcPort  uint32
}

// sshTestServer is an in-process SSH server that forwards direct-tcpip channels,
// exactly like a real server servicing `ssh -D`.
type sshTestServer struct {
	addr     string
	hostFP   string
	forwards atomic.Int64
}

func generateSigner(t *testing.T) ssh.Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("host signer: %v", err)
	}
	return signer
}

// generateClientKey returns a PEM-encoded private key and its ssh.PublicKey.
func generateClientKey(t *testing.T) (string, ssh.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("gen client key: %v", err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("client signer: %v", err)
	}
	return string(pemBytes), signer.PublicKey()
}

// startSSHServer starts an SSH server requiring the given password and/or public
// key. Pass empty pass / nil key to disable that method.
func startSSHServer(t *testing.T, user, pass string, authKey ssh.PublicKey) *sshTestServer {
	t.Helper()
	srv := &sshTestServer{}
	host := generateSigner(t)
	srv.hostFP = ssh.FingerprintSHA256(host.PublicKey())

	cfg := &ssh.ServerConfig{}
	if pass != "" {
		cfg.PasswordCallback = func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if c.User() == user && string(p) == pass {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("password rejected")
		}
	}
	if authKey != nil {
		cfg.PublicKeyCallback = func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == user && bytes.Equal(key.Marshal(), authKey.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("key rejected")
		}
	}
	cfg.AddHostKey(host)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ssh listen: %v", err)
	}
	srv.addr = ln.Addr().String()
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConn(c, cfg)
		}
	}()
	return srv
}

func (s *sshTestServer) handleConn(nConn net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(nConn, cfg)
	if err != nil {
		return
	}
	defer sconn.Close()
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "direct-tcpip" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only direct-tcpip supported")
			continue
		}
		var msg directTCPIPMsg
		if err := ssh.Unmarshal(newCh.ExtraData(), &msg); err != nil {
			_ = newCh.Reject(ssh.ConnectionFailed, "bad payload")
			continue
		}
		target := net.JoinHostPort(msg.DestAddr, fmt.Sprint(msg.DestPort))
		dst, err := net.DialTimeout("tcp", target, 5*time.Second)
		if err != nil {
			_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			_ = dst.Close()
			continue
		}
		s.forwards.Add(1)
		go ssh.DiscardRequests(chReqs)
		go func() { _, _ = io.Copy(ch, dst); _ = ch.Close() }()
		go func() { _, _ = io.Copy(dst, ch); _ = dst.Close() }()
	}
}

func sshUpstream(addr, user, pass, privateKey, hostFP string) config.UpstreamConfig {
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)
	return config.UpstreamConfig{
		ID: "ssh", Type: config.UpstreamSSH, Host: host, Port: port,
		Username: user, Password: pass, PrivateKey: privateKey, HostKey: hostFP,
	}
}

func TestSSHUpstreamPasswordDialsThrough(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "via-ssh-password")
	}))
	defer target.Close()

	ssrv := startSSHServer(t, "alice", "s3cret", nil)
	_, proxyURL := startEngine(t, sshUpstream(ssrv.addr, "alice", "s3cret", "", ""), nil)

	client := proxyClient(t, proxyURL, nil)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET via ssh proxy: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "via-ssh-password" {
		t.Fatalf("body = %q", body)
	}
	if ssrv.forwards.Load() == 0 {
		t.Fatal("expected traffic to traverse the SSH tunnel")
	}
}

func TestSSHUpstreamPrivateKeyHTTPSConnect(t *testing.T) {
	const payload = "via-ssh-key-tunnel"
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, payload)
	}))
	defer target.Close()

	pemKey, pub := generateClientKey(t)
	ssrv := startSSHServer(t, "bob", "", pub)
	// Verify host key too, using the server's real fingerprint.
	up := sshUpstream(ssrv.addr, "bob", "", pemKey, ssrv.hostFP)
	_, proxyURL := startEngine(t, up, nil)

	client := proxyClient(t, proxyURL, target)
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("HTTPS via ssh CONNECT: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != payload {
		t.Fatalf("body = %q, want %q", body, payload)
	}
	if ssrv.forwards.Load() == 0 {
		t.Fatal("expected tunnel to traverse SSH")
	}
}

func TestSSHUpstreamBadPasswordFailsStart(t *testing.T) {
	ssrv := startSSHServer(t, "alice", "s3cret", nil)
	port := freePort(t)
	inst := config.Instance{
		ID: "t", Name: "t", Enabled: true,
		Upstream: sshUpstream(ssrv.addr, "alice", "WRONG", "", ""),
		Listen:   config.ListenConfig{Host: "127.0.0.1", Port: port},
	}
	eng := New(nil, nil)
	if err := eng.Start(inst); err == nil {
		t.Fatal("expected start to fail on bad ssh password")
	}
}

func TestSSHUpstreamHostKeyMismatchFailsStart(t *testing.T) {
	ssrv := startSSHServer(t, "alice", "s3cret", nil)
	port := freePort(t)
	// Provide a wrong fingerprint.
	up := sshUpstream(ssrv.addr, "alice", "s3cret", "", "SHA256:AAAAwrongfingerprintAAAA")
	inst := config.Instance{
		ID: "t", Name: "t", Enabled: true,
		Upstream: up,
		Listen:   config.ListenConfig{Host: "127.0.0.1", Port: port},
	}
	eng := New(nil, nil)
	if err := eng.Start(inst); err == nil {
		t.Fatal("expected start to fail on host key mismatch")
	}
}
