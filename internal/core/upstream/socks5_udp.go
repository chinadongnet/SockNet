package upstream

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// ListenPacket implements core.PacketDialer via SOCKS5 UDP ASSOCIATE (RFC 1928
// §7): it opens a control TCP connection to the proxy, requests a UDP relay,
// and returns a net.PacketConn whose datagrams are encapsulated with the SOCKS5
// UDP header. This is what gives global (TUN) mode full UDP support.
//
// The address parameter is the flow's destination; the association itself is
// requested with an unspecified address so one relay serves the whole flow.
func (s *SOCKS5) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	switch network {
	case "udp", "udp4", "udp6":
	default:
		return nil, fmt.Errorf("socks5: unsupported packet network %q", network)
	}
	// Inside a proxy chain the UDP relay (a raw net.DialUDP to the relay IP) would
	// bypass every earlier hop and leak the real egress, so UDP is not offered on
	// a chained SOCKS5 hop. The Chain upstream itself omits PacketDialer; this
	// guards the case where a chained hop is used directly.
	if s.base != nil {
		return nil, errors.New("socks5: UDP ASSOCIATE 不可经代理链转发")
	}

	d := net.Dialer{Timeout: s.dialTimeout, LocalAddr: localTCPAddr(s.localIP)}
	tcp, err := d.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return nil, fmt.Errorf("socks5 udp associate: dial %s: %w", s.addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = tcp.SetDeadline(dl)
	} else {
		_ = tcp.SetDeadline(time.Now().Add(s.dialTimeout))
	}

	relay, err := s.associate(tcp)
	if err != nil {
		_ = tcp.Close()
		return nil, fmt.Errorf("socks5 udp associate via %s: %w", s.addr, err)
	}
	_ = tcp.SetDeadline(time.Time{}) // association lives as long as the TCP conn

	udp, err := net.DialUDP("udp", localUDPAddr(s.localIP), relay)
	if err != nil {
		_ = tcp.Close()
		return nil, fmt.Errorf("socks5 udp relay %s: %w", relay, err)
	}

	pc := &socksUDPConn{UDPConn: udp, tcp: tcp}
	// RFC 1928: the association terminates when the control connection does.
	// Detect that (or any spurious data) and tear the packet conn down.
	go func() {
		_, _ = io.Copy(io.Discard, tcp)
		_ = pc.Close()
	}()
	return pc, nil
}

// associate performs the SOCKS5 greeting, optional RFC 1929 auth, and the UDP
// ASSOCIATE request on the control connection, returning the relay address.
func (s *SOCKS5) associate(tcp net.Conn) (*net.UDPAddr, error) {
	methods := []byte{0x00} // no auth
	if s.user != "" || s.pass != "" {
		methods = append(methods, 0x02) // username/password
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := tcp.Write(greeting); err != nil {
		return nil, err
	}
	var choice [2]byte
	if _, err := io.ReadFull(tcp, choice[:]); err != nil {
		return nil, err
	}
	if choice[0] != 0x05 {
		return nil, fmt.Errorf("not a SOCKS5 server (version %d)", choice[0])
	}
	switch choice[1] {
	case 0x00:
	case 0x02:
		if err := s.authUserPass(tcp); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("no acceptable auth method (server chose %#x)", choice[1])
	}

	// UDP ASSOCIATE with DST.ADDR/DST.PORT = 0.0.0.0:0 (we don't know our
	// NAT-visible source; servers treat this as "accept from the client's IP").
	req := []byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
	if _, err := tcp.Write(req); err != nil {
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(tcp, head[:]); err != nil {
		return nil, err
	}
	if head[1] != 0x00 {
		return nil, fmt.Errorf("server refused UDP associate (reply %#x)", head[1])
	}
	bndIP, bndPort, err := readSocksAddr(tcp, head[3])
	if err != nil {
		return nil, err
	}
	// An unspecified bind address means "same host as the proxy".
	if bndIP == nil || bndIP.IsUnspecified() {
		if ta, ok := tcp.RemoteAddr().(*net.TCPAddr); ok {
			bndIP = ta.IP
		}
	}
	if bndIP == nil {
		return nil, errors.New("server returned no usable relay address")
	}
	return &net.UDPAddr{IP: bndIP, Port: bndPort}, nil
}

// authUserPass runs the RFC 1929 username/password subnegotiation.
func (s *SOCKS5) authUserPass(tcp net.Conn) error {
	if len(s.user) > 255 || len(s.pass) > 255 {
		return errors.New("username/password too long")
	}
	msg := []byte{0x01, byte(len(s.user))}
	msg = append(msg, s.user...)
	msg = append(msg, byte(len(s.pass)))
	msg = append(msg, s.pass...)
	if _, err := tcp.Write(msg); err != nil {
		return err
	}
	var resp [2]byte
	if _, err := io.ReadFull(tcp, resp[:]); err != nil {
		return err
	}
	if resp[1] != 0x00 {
		return errors.New("username/password rejected")
	}
	return nil
}

// readSocksAddr reads a BND.ADDR/BND.PORT of the given ATYP from r.
func readSocksAddr(r io.Reader, atyp byte) (net.IP, int, error) {
	var ip net.IP
	switch atyp {
	case 0x01:
		var b [4]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, 0, err
		}
		ip = net.IP(b[:])
	case 0x04:
		var b [16]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, 0, err
		}
		ip = net.IP(b[:])
	case 0x03:
		var n [1]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return nil, 0, err
		}
		host := make([]byte, n[0])
		if _, err := io.ReadFull(r, host); err != nil {
			return nil, 0, err
		}
		ips, err := net.LookupIP(string(host))
		if err != nil || len(ips) == 0 {
			return nil, 0, fmt.Errorf("resolve relay host %q: %w", host, err)
		}
		ip = ips[0]
	default:
		return nil, 0, fmt.Errorf("unsupported address type %#x", atyp)
	}
	var p [2]byte
	if _, err := io.ReadFull(r, p[:]); err != nil {
		return nil, 0, err
	}
	return ip, int(binary.BigEndian.Uint16(p[:])), nil
}

// socksUDPConn is a net.PacketConn speaking the SOCKS5 UDP encapsulation to the
// relay. The embedded UDPConn is connected to the relay, so deadlines and
// LocalAddr come for free; WriteTo/ReadFrom translate the SOCKS5 header.
type socksUDPConn struct {
	*net.UDPConn
	tcp  net.Conn
	once sync.Once
}

// WriteTo encapsulates p with the SOCKS5 UDP header for addr and sends it to
// the relay.
func (c *socksUDPConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	header, err := socksUDPHeader(addr)
	if err != nil {
		return 0, err
	}
	buf := make([]byte, 0, len(header)+len(p))
	buf = append(buf, header...)
	buf = append(buf, p...)
	if _, err := c.UDPConn.Write(buf); err != nil {
		return 0, err
	}
	return len(p), nil
}

// ReadFrom receives a datagram from the relay, strips the SOCKS5 header, and
// reports the original remote address it came from.
func (c *socksUDPConn) ReadFrom(p []byte) (int, net.Addr, error) {
	buf := make([]byte, 65535)
	for {
		n, err := c.UDPConn.Read(buf)
		if err != nil {
			return 0, nil, err
		}
		payload, from, err := parseSocksUDP(buf[:n])
		if err != nil {
			continue // not a valid encapsulated datagram; ignore
		}
		return copy(p, payload), from, nil
	}
}

func (c *socksUDPConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.UDPConn.Close()
		_ = c.tcp.Close()
	})
	return err
}

// socksUDPHeader builds the RSV/FRAG/ATYP/DST.ADDR/DST.PORT prefix for addr.
func socksUDPHeader(addr net.Addr) ([]byte, error) {
	var host string
	var port int
	switch a := addr.(type) {
	case *net.UDPAddr:
		if ip4 := a.IP.To4(); ip4 != nil {
			return append(append([]byte{0, 0, 0, 0x01}, ip4...), byte(a.Port>>8), byte(a.Port)), nil
		}
		if ip16 := a.IP.To16(); ip16 != nil {
			return append(append([]byte{0, 0, 0, 0x04}, ip16...), byte(a.Port>>8), byte(a.Port)), nil
		}
		return nil, fmt.Errorf("invalid UDP address %v", a)
	default:
		h, ps, err := net.SplitHostPort(addr.String())
		if err != nil {
			return nil, fmt.Errorf("bad packet address %q: %w", addr, err)
		}
		host = h
		if port, err = strconv.Atoi(ps); err != nil {
			return nil, fmt.Errorf("bad packet port %q: %w", ps, err)
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return append(append([]byte{0, 0, 0, 0x01}, ip4...), byte(port>>8), byte(port)), nil
		}
		return append(append([]byte{0, 0, 0, 0x04}, ip.To16()...), byte(port>>8), byte(port)), nil
	}
	if len(host) > 255 {
		return nil, fmt.Errorf("hostname too long: %q", host)
	}
	hdr := append([]byte{0, 0, 0, 0x03, byte(len(host))}, host...)
	return append(hdr, byte(port>>8), byte(port)), nil
}

// parseSocksUDP splits an encapsulated datagram into payload and source addr.
func parseSocksUDP(b []byte) ([]byte, *net.UDPAddr, error) {
	if len(b) < 4 {
		return nil, nil, errors.New("short datagram")
	}
	if b[2] != 0 {
		return nil, nil, errors.New("fragmented datagrams are not supported")
	}
	var ip net.IP
	var off int
	switch b[3] {
	case 0x01:
		off = 4 + 4
		if len(b) < off+2 {
			return nil, nil, errors.New("short IPv4 datagram")
		}
		ip = net.IP(b[4:off])
	case 0x04:
		off = 4 + 16
		if len(b) < off+2 {
			return nil, nil, errors.New("short IPv6 datagram")
		}
		ip = net.IP(b[4:off])
	case 0x03:
		if len(b) < 5 {
			return nil, nil, errors.New("short domain datagram")
		}
		n := int(b[4])
		off = 5 + n
		if len(b) < off+2 {
			return nil, nil, errors.New("short domain datagram")
		}
		// Reply headers should carry IPs; a domain here can't be represented in
		// a net.UDPAddr, so treat it as unusable.
		return nil, nil, errors.New("domain source address in reply")
	default:
		return nil, nil, errors.New("unknown address type")
	}
	port := int(binary.BigEndian.Uint16(b[off : off+2]))
	return b[off+2:], &net.UDPAddr{IP: ip, Port: port}, nil
}
