package httpproxy

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
)

// checkAuth enforces local proxy authentication when configured. It returns true
// if the request may proceed. On failure it writes a 407 with a challenge and
// returns false. Credentials are compared in constant time.
func (s *Server) checkAuth(w http.ResponseWriter, r *http.Request) bool {
	if s.auth == nil {
		return true
	}
	user, pass, ok := parseProxyAuth(r.Header.Get("Proxy-Authorization"))
	if ok &&
		subtle.ConstantTimeCompare([]byte(user), []byte(s.auth.Username)) == 1 &&
		subtle.ConstantTimeCompare([]byte(pass), []byte(s.auth.Password)) == 1 {
		return true
	}
	w.Header().Set("Proxy-Authenticate", `Basic realm="SockNet"`)
	// For CONNECT we cannot use the ResponseWriter after a hijack, but auth runs
	// before any hijack, so a normal 407 write is correct for all methods.
	http.Error(w, "Proxy authentication required", http.StatusProxyAuthRequired)
	s.log.Warn("rejected request: proxy authentication required")
	return false
}

// parseProxyAuth decodes a "Basic base64(user:pass)" Proxy-Authorization value.
func parseProxyAuth(header string) (user, pass string, ok bool) {
	const prefix = "Basic "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(header[len(prefix):])
	if err != nil {
		return "", "", false
	}
	creds := string(raw)
	i := strings.IndexByte(creds, ':')
	if i < 0 {
		return "", "", false
	}
	return creds[:i], creds[i+1:], true
}
