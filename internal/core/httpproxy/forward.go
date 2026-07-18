package httpproxy

import (
	"io"
	"net/http"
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
		s.log.Warn("rejected non-absolute request URI: " + r.RequestURI)
		return
	}

	outReq := r.Clone(r.Context())
	outReq.RequestURI = "" // must be empty for client requests
	removeHopHeaders(outReq.Header)

	resp, err := s.transport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		s.log.Warn(r.Method + " " + r.URL.String() + " failed: " + err.Error())
		return
	}
	defer resp.Body.Close()

	removeHopHeaders(resp.Header)
	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)

	bp := bufPool.Get().(*[]byte)
	defer bufPool.Put(bp)
	n, _ := io.CopyBuffer(w, resp.Body, *bp)
	s.stats.AddDown(n)
	s.log.Info(r.Method + " " + r.URL.String() + " -> " + resp.Status)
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
