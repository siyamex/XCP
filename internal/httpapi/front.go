package httpapi

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/config"
)

// Front serves the panel to the web server in front of it (ADR-0260): only a request with the key they share is answered, and the visitor's
// address is the last one in X-Forwarded-For, which that server added.
func Front(key string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(config.FrontHeader)), []byte(key)) != 1 {
			http.Error(w, "This address is for the web server only.", http.StatusForbidden)
			return
		}
		r.Header.Del(config.FrontHeader)
		xff := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(xff[strings.LastIndex(xff, ",")+1:])); err == nil {
			r.RemoteAddr = netip.AddrPortFrom(a.Unmap(), 0).String()
		}
		next.ServeHTTP(w, r)
	})
}

// WithoutPort sends who opens a page on the panel's own port to the same page without it, when host answers there. By IP address, or with
// the web server stopped, the panel stays where it is.
func WithoutPort(host func(ctx context.Context) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, _, err := net.SplitHostPort(r.Host); err == nil && r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == "document" &&
			!strings.HasPrefix(r.URL.Path, "/api/") && net.ParseIP(h) == nil && strings.EqualFold(h, host(r.Context())) && webServerUp(r.Context()) {
			http.Redirect(w, r, "https://"+strings.ToLower(h)+r.URL.RequestURI(), http.StatusFound) //nolint:gosec // G710: h is this server's own name
			return
		}
		next.ServeHTTP(w, r)
	})
}

var webServerUp = func(ctx context.Context) bool {
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(443)))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
