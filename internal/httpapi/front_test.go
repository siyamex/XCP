package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/siyamex/XCP/internal/config"
)

func TestFront(t *testing.T) {
	var ip string
	h := Front("k", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ip = client(r).IP
		if r.Header.Get(config.FrontHeader) != "" {
			t.Error("the key reaches the panel")
		}
	}))
	for _, c := range []struct {
		key, xff, ip string
		code         int
	}{
		{"", "203.0.113.9", "", 403},
		{"wrong", "203.0.113.9", "", 403},
		{"k", "203.0.113.9", "203.0.113.9", 200},
		{"k", "1.2.3.4, 203.0.113.9", "203.0.113.9", 200}, // a visitor's own header does not count
		{"k", "2001:db8::7", "2001:db8::7", 200},
		{"k", "", "192.0.2.1", 200},
	} {
		ip = ""
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(config.FrontHeader, c.key)
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code || ip != c.ip {
			t.Errorf("%+v: %d %q", c, w.Code, ip)
		}
	}
	w := httptest.NewRecorder()
	Front("", h).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != 403 {
		t.Errorf("no key: %d", w.Code)
	}
}

func TestWithoutPort(t *testing.T) {
	was := webServerUp
	t.Cleanup(func() { webServerUp = was })
	up := true
	webServerUp = func(context.Context) bool { return up }
	h := WithoutPort(func(context.Context) string { return "panel.example.com" }, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for _, c := range []struct {
		url, dest string
		up        bool
		loc       string
	}{
		{"https://panel.example.com:2443/accounts?q=1", "document", true, "https://panel.example.com/accounts?q=1"},
		{"https://panel.example.com:2443//evil.example/", "document", true, "https://panel.example.com//evil.example/"},
		{"https://panel.example.com:2443/accounts", "document", false, ""},
		{"https://panel.example.com:2443/accounts", "empty", true, ""},
		{"https://panel.example.com:2443/api/v1/x", "document", true, ""},
		{"https://192.0.2.1:2443/", "document", true, ""},
		{"https://reseller.example:2443/", "document", true, ""},
		{"https://panel.example.com/", "document", true, ""},
	} {
		up = c.up
		r := httptest.NewRequest(http.MethodGet, c.url, nil)
		r.Header.Set("Sec-Fetch-Dest", c.dest)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("Location"); got != c.loc {
			t.Errorf("%+v: %d %q", c, w.Code, got)
		}
	}
}
