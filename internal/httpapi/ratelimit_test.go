package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimiter(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := newRateLimiter(3, 1)
	l.now = func() time.Time { return now }
	for i := range 3 {
		if ok, _ := l.take("a"); !ok {
			t.Fatalf("request %d refused", i)
		}
	}
	ok, wait := l.take("a")
	if ok || wait != time.Second {
		t.Fatalf("over the burst: %v %v", ok, wait)
	}
	if ok, _ := l.take("b"); !ok {
		t.Fatal("another key was limited")
	}
	now = now.Add(1500 * time.Millisecond)
	if ok, _ := l.take("a"); !ok {
		t.Fatal("not refilled")
	}
	if ok, _ := l.take("a"); ok {
		t.Fatal("refilled too much")
	}
	now = now.Add(time.Hour)
	for range 3 {
		if ok, _ := l.take("a"); !ok {
			t.Fatal("not full again")
		}
	}
	if ok, _ := l.take("a"); ok {
		t.Fatal("over the burst after a rest")
	}
}

func TestThrottledRequestGets429(t *testing.T) {
	srv := New(Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv.publicRate = newRateLimiter(1, 0.01)
	do := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/branding-does-not-matter", nil)
		srv.wrap(route{method: "GET", path: "/api/v1/x", access: public, h: func(w http.ResponseWriter, _ *http.Request) error { w.WriteHeader(http.StatusNoContent); return nil }}).ServeHTTP(rec, req)
		return rec
	}
	if rec := do(); rec.Code != http.StatusNoContent {
		t.Fatalf("first: %d", rec.Code)
	}
	rec := do()
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("second: %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}
