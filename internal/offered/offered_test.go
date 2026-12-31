package offered

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

// dns answers from a list; "*.<base>" stands for every name without an entry.
type dns map[string][]string

func (d dns) LookupHost(_ context.Context, h string) ([]string, error) {
	if a, ok := d[h]; ok {
		return a, nil
	}
	_, base, _ := strings.Cut(h, ".")
	return d["*."+base], nil
}

func TestNames(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := NewService(db, audit.NewRecorder(db), dns{
		"*.free.example": {"192.0.2.1"}, "elsewhere.free.example": {"198.51.100.7"},
		"*.proxied.example": {"203.0.113.1", "203.0.113.2"}, "own.proxied.example": {"203.0.113.2"},
	})
	s.Addresses = func(context.Context) []string { return []string{"192.0.2.1"} }
	s.Hostname = func(context.Context) string { return "box.free.example" }
	p := &auth.Principal{Login: &store.Login{ID: "a", Role: store.RoleAdmin}, Session: &store.Session{}}
	if ok, err := s.Check(ctx, "shop1.free.example"); ok || err != nil {
		t.Fatalf("nothing offered yet: %v %v", ok, err)
	}
	for _, wrong := range []string{"no domain", "box.free.example", "x.box.free.example"} {
		if _, err := s.Save(ctx, auth.Client{}, p, []string{wrong}); err == nil {
			t.Errorf("%q is accepted", wrong)
		}
	}
	o, err := s.Save(ctx, auth.Client{}, p, []string{"Free.example", "free.example", "proxied.example", "nodns.example"})
	if err != nil || len(o.Items) != 3 || !o.Items[0].Ready || o.Items[1].Ready || o.Items[2].Ready {
		t.Fatalf("%+v %v", o, err)
	}
	for name, want := range map[string]string{ // "" free, "-" not under an offered domain, else the error
		"shop1.free.example": "", "elsewhere.free.example": "domain_taken", "www.free.example": "subdomain_reserved", "box.free.example": "domain_taken",
		"a.b.free.example": "-", "free.example": "-", "other.example": "-", "xn--80ak6aa92e.free.example": "subdomain_reserved",
		"any.proxied.example": "", "own.proxied.example": "domain_taken", "any.nodns.example": "",
	} {
		ok, err := s.Check(ctx, name)
		got := ""
		var c *apperr.Conflict
		if errors.As(err, &c) {
			got = c.Code
		} else if err != nil {
			t.Fatal(err)
		} else if !ok {
			got = "-"
		}
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"a.b.free.example", "free.example"} {
		if _, err := s.Order(ctx, name); err == nil {
			t.Errorf("a stranger can order %s", name)
		}
	}
	l, err := s.Search(ctx, auth.Client{IP: "a"}, " WWW.Elsewhere.com ")
	if err != nil || len(l) != 3 || l[0] != (Name{"elsewhere.free.example", false}) || l[1] != (Name{"elsewhere.proxied.example", true}) {
		t.Errorf("%+v %v", l, err)
	}
	if _, err := s.Search(ctx, auth.Client{IP: "a"}, "no way"); err == nil {
		t.Error("a name with a space is searched")
	}
	for range 60 {
		_, err = s.Search(ctx, auth.Client{IP: "a"}, "x")
	}
	var limited *auth.RateLimitedError
	if !errors.As(err, &limited) {
		t.Errorf("no limit: %v", err)
	}
}
