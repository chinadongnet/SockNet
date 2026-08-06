package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// SSH is an upstream that establishes an SSH connection and dials targets
// through it using "direct-tcpip" channels — the same mechanism as `ssh -D`
// dynamic forwarding. To callers it is just a Dialer, so it slots in wherever a
// SOCKS5 upstream would. Authentication is by password and/or private key
// (certificate). The connection is established lazily and re-established
// automatically if it drops.
type SSH struct {
	name        string
	addr        string
	localAddr   net.Addr    // optional egress bind address (nil = OS default)
	base        core.Dialer // when set, the TCP to the SSH server is dialed through this (chain hop); localAddr is then nil
	sshCfg      *ssh.ClientConfig
	dialTimeout time.Duration
	verifyHost  bool

	mu     sync.Mutex
	client *ssh.Client
}

// NewSSH builds an SSH upstream from an UpstreamConfig. It parses the private
// key (if any) and prepares auth methods, but does not connect yet.
func NewSSH(cfg config.UpstreamConfig, dialTimeout time.Duration) (*SSH, error) {
	return NewSSHVia(cfg, dialTimeout, nil)
}

// NewSSHVia builds an SSH upstream whose TCP connection to the SSH server is
// dialed through base (nil = dial directly from the local machine). A non-nil
// base makes this a hop inside a proxy chain, and cfg.LocalIP is ignored.
func NewSSHVia(cfg config.UpstreamConfig, dialTimeout time.Duration, base core.Dialer) (*SSH, error) {
	if dialTimeout <= 0 {
		dialTimeout = 15 * time.Second
	}

	var auth []ssh.AuthMethod
	if cfg.PrivateKey != "" {
		signer, err := parsePrivateKey(cfg.PrivateKey, cfg.Passphrase)
		if err != nil {
			return nil, err
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auth = append(auth, ssh.Password(cfg.Password))
	}
	if len(auth) == 0 {
		return nil, errors.New("ssh: no authentication method (need a password or a private key)")
	}

	hostCb, verify, err := hostKeyCallback(cfg.HostKey)
	if err != nil {
		return nil, err
	}

	localAddr := localTCPAddr(net.ParseIP(cfg.LocalIP))
	if base != nil {
		localAddr = nil // egress NIC is decided by the chain head
	}
	return &SSH{
		name:      upstreamName(cfg),
		addr:      cfg.Addr(),
		localAddr: localAddr,
		base:      base,
		sshCfg: &ssh.ClientConfig{
			User:            cfg.Username,
			Auth:            auth,
			HostKeyCallback: hostCb,
			Timeout:         dialTimeout,
			// Present a conventional client version rather than the default
			// "SSH-2.0-Go"; some firewalls / IPS and hardened sshd drop unknown
			// client banners, and a familiar one improves connection reliability.
			ClientVersion: "SSH-2.0-OpenSSH_9.6",
		},
		dialTimeout: dialTimeout,
		verifyHost:  verify,
	}, nil
}

func (s *SSH) Name() string { return s.name }
func (s *SSH) Type() string { return config.UpstreamSSH }

// VerifiesHostKey reports whether a host-key fingerprint was configured. When
// false, the connection accepts any host key (convenient but not verified).
func (s *SSH) VerifiesHostKey() bool { return s.verifyHost }

// Connect establishes and validates the SSH session (implements core.Connector).
func (s *SSH) Connect(ctx context.Context) error {
	_, err := s.getClient(ctx)
	return err
}

// Close tears down the SSH session (implements core.Connector).
func (s *SSH) Close() error {
	s.mu.Lock()
	c := s.client
	s.client = nil
	s.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

// DialContext dials address through the SSH connection, reconnecting once if the
// existing session has gone stale.
func (s *SSH) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	client, err := s.getClient(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := s.dialThrough(ctx, client, network, address)
	if err != nil && isSessionDead(err) {
		s.drop(client)
		client, err = s.getClient(ctx)
		if err != nil {
			return nil, err
		}
		conn, err = s.dialThrough(ctx, client, network, address)
	}
	return conn, err
}

// Check validates connectivity + auth by opening the SSH session and forwarding
// a probe channel to a well-known host.
func (s *SSH) Check(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.dialTimeout)
		defer cancel()
	}
	if err := s.Connect(ctx); err != nil {
		return err
	}
	conn, err := s.DialContext(ctx, "tcp", checkTarget)
	if err != nil {
		return fmt.Errorf("ssh %s connected but could not forward to %s (port forwarding may be disabled): %w", s.addr, checkTarget, err)
	}
	_ = conn.Close()
	return nil
}

// getClient returns a live SSH client, dialing and handshaking if necessary. It
// retries a few times when the server drops the connection during the handshake
// (e.g. sshd MaxStartups throttling or transient network resets).
func (s *SSH) getClient(ctx context.Context) (*ssh.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}

	const maxAttempts = 3
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		client, err := s.connectOnce(ctx)
		if err == nil {
			s.client = client
			go s.keepalive(client)
			return client, nil
		}
		lastErr = err
		// Only retry transient handshake/connection drops, not auth or host-key
		// rejections (those are deterministic and won't improve on retry).
		if attempt == maxAttempts || !isTransient(err) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 700 * time.Millisecond):
		}
	}
	return nil, lastErr
}

// connectOnce performs a single TCP dial + SSH handshake. When s.base is set the
// TCP connection to the SSH server is dialed through the previous chain hop.
func (s *SSH) connectOnce(ctx context.Context) (*ssh.Client, error) {
	var (
		tcp net.Conn
		err error
	)
	if s.base != nil {
		tcp, err = s.base.DialContext(ctx, "tcp", s.addr)
	} else {
		d := net.Dialer{Timeout: s.dialTimeout, LocalAddr: s.localAddr}
		tcp, err = d.DialContext(ctx, "tcp", s.addr)
	}
	if err != nil {
		return nil, fmt.Errorf("ssh dial %s: %w", s.addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = tcp.SetDeadline(dl)
	}
	sc, chans, reqs, err := ssh.NewClientConn(tcp, s.addr, s.sshCfg)
	if err != nil {
		_ = tcp.Close()
		return nil, fmt.Errorf("ssh handshake/auth %s: %w", s.addr, err)
	}
	_ = tcp.SetDeadline(time.Time{}) // clear handshake deadline for the session lifetime
	return ssh.NewClient(sc, chans, reqs), nil
}

// isTransient reports whether a connect error is worth retrying. Handshake EOF /
// connection resets are transient; authentication and host-key errors are not.
func isTransient(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if strings.Contains(msg, "unable to authenticate") ||
		strings.Contains(msg, "no supported methods") ||
		strings.Contains(msg, "host key") ||
		strings.Contains(msg, "password rejected") {
		return false
	}
	return strings.Contains(msg, "EOF") ||
		strings.Contains(msg, "reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "handshake failed") ||
		errors.Is(err, io.EOF)
}

// drop clears the client if it is the one that failed, so the next dial reconnects.
func (s *SSH) drop(client *ssh.Client) {
	s.mu.Lock()
	if s.client == client {
		s.client = nil
	}
	s.mu.Unlock()
	_ = client.Close()
}

// keepalive pings the server periodically and clears the client when the
// connection ends, so a later dial transparently reconnects.
func (s *SSH) keepalive(client *ssh.Client) {
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if _, _, err := client.SendRequest("keepalive@socknet", true, nil); err != nil {
					return
				}
			}
		}
	}()
	client.Wait() // blocks until the connection is closed
	close(stop)
	s.mu.Lock()
	if s.client == client {
		s.client = nil
	}
	s.mu.Unlock()
}

// dialThrough opens a channel through the SSH connection, honoring ctx.
func (s *SSH) dialThrough(ctx context.Context, client *ssh.Client, network, address string) (net.Conn, error) {
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := client.Dial(network, address)
		ch <- result{c, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.c, r.err
	}
}

// parsePrivateKey accepts either raw PEM content or a filesystem path to the key.
func parsePrivateKey(keyOrPath, passphrase string) (ssh.Signer, error) {
	pem := []byte(keyOrPath)
	if !strings.Contains(keyOrPath, "-----BEGIN") {
		data, err := os.ReadFile(strings.TrimSpace(keyOrPath))
		if err != nil {
			return nil, fmt.Errorf("read private key file: %w", err)
		}
		pem = data
	}
	if passphrase != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("parse private key (with passphrase): %w", err)
		}
		return signer, nil
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		if _, ok := err.(*ssh.PassphraseMissingError); ok {
			return nil, errors.New("private key is passphrase-protected; please provide the passphrase")
		}
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	return signer, nil
}

// hostKeyCallback returns a verification callback. An empty fingerprint accepts
// any host key (verify=false); a non-empty "SHA256:..." fingerprint is enforced.
func hostKeyCallback(fingerprint string) (ssh.HostKeyCallback, bool, error) {
	fp := strings.TrimSpace(fingerprint)
	if fp == "" {
		return ssh.InsecureIgnoreHostKey(), false, nil
	}
	want := normalizeFingerprint(fp)
	cb := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		got := normalizeFingerprint(ssh.FingerprintSHA256(key))
		if got == want {
			return nil
		}
		return fmt.Errorf("host key mismatch: server presented %s, expected %s", ssh.FingerprintSHA256(key), fingerprint)
	}
	return cb, true, nil
}

func normalizeFingerprint(fp string) string {
	return strings.TrimPrefix(strings.TrimSpace(fp), "SHA256:")
}

// isSessionDead reports whether an error means the SSH session is gone and a
// reconnect should be attempted.
func isSessionDead(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "use of closed") ||
		strings.Contains(msg, "connection lost") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "EOF")
}

var (
	_ core.Upstream  = (*SSH)(nil)
	_ core.Connector = (*SSH)(nil)
)
