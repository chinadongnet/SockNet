package httpproxy

import (
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"

	"github.com/chinadong/socknet/internal/core/flowlog"
)

// hopHeaders are hop-by-hop headers that must not be forwarded end-to-end.
var hopHeaders = []string{
	"Connection",
	"Proxy-Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

// handleForward proxies a plain (non-CONNECT) HTTP request through the upstream
// transport and copies the response back to the client.
func (s *Server) handleForward(w http.ResponseWriter, r *http.Request) {
	if !r.URL.IsAbs() || r.URL.Host == "" {
		http.Error(w, "Bad Request: absolute-form URI required for proxy", http.StatusBadRequest)
		s.log.Warn("rejected non-absolute request URI")
		return
	}

	host, port := hostPort(r.URL)
	entry := s.detail.Begin(s.line, "HTTP", clientAddr(r), host, port)
	defer entry.End()
	entry.SetRequest(r.Method, r.URL.String())
	if ip := s.targetIP(host, nil); ip != "" {
		entry.SetIP(ip)
	}

	outReq := r.Clone(r.Context())
	outReq.RequestURI = "" // must be empty for client requests
	removeHopHeaders(outReq.Header)

	if entry != nil {
		// Count what is actually uploaded: ContentLength is only a declaration
		// (-1 for chunked bodies) and does not reflect truncated or rejected
		// sends, so meter the body as RoundTrip reads it.
		if outReq.Body != nil {
			outReq.Body = &countingBody{rc: outReq.Body, entry: entry}
		}
		// A direct line dials the destination from this machine, so the dialed
		// peer address really is the target; capture it via httptrace since the
		// transport owns the connection.
		if s.directIP {
			outReq = outReq.WithContext(httptrace.WithClientTrace(outReq.Context(), &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) {
					if info.Conn == nil {
						return
					}
					if h, _, err := net.SplitHostPort(info.Conn.RemoteAddr().String()); err == nil {
						entry.SetIP(h)
					}
				},
			}))
		}
	}

	resp, err := s.transport.RoundTrip(outReq)
	if err != nil {
		entry.Fail(err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		s.log.Warn(r.Method + " " + s.logURL(r.URL) + " failed: " + err.Error())
		return
	}
	defer resp.Body.Close()
	entry.SetStatus(resp.StatusCode)

	removeHopHeaders(resp.Header)
	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)

	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	n, _ := io.CopyBuffer(w, resp.Body, *bp)
	s.stats.AddDown(n)
	entry.AddDown(n)
	s.log.Info(r.Method + " " + s.logURL(r.URL) + " -> " + resp.Status)
}

// countingBody meters a request body into the detail entry as it is actually
// read by the transport, so chunked and partially-sent uploads are counted
// correctly rather than trusting the declared Content-Length.
type countingBody struct {
	rc    io.ReadCloser
	entry *flowlog.Entry
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.entry.AddUp(int64(n))
	}
	return n, err
}

func (b *countingBody) Close() error { return b.rc.Close() }

// hostPort splits a proxied absolute URL into host and port, defaulting the port
// from the scheme when the URL omits it.
func hostPort(u *url.URL) (string, int) {
	host, portStr := u.Hostname(), u.Port()
	if portStr == "" {
		if u.Scheme == "https" {
			return host, 443
		}
		return host, 80
	}
	p, _ := strconv.Atoi(portStr)
	return host, p
}

func removeHopHeaders(h http.Header) {
	// Honor any additional hop-by-hop headers named in Connection.
	for _, f := range h.Values("Connection") {
		for _, name := range splitComma(f) {
			if name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

func copyHeader(dst, src http.Header) {
	for k, vv := range src {
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			token := s[start:i]
			// trim surrounding spaces
			for len(token) > 0 && (token[0] == ' ' || token[0] == '\t') {
				token = token[1:]
			}
			for len(token) > 0 && (token[len(token)-1] == ' ' || token[len(token)-1] == '\t') {
				token = token[:len(token)-1]
			}
			out = append(out, token)
			start = i + 1
		}
	}
	return out
}
