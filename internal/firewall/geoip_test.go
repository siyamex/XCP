package firewall

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/fwcfg"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

type nopReporter struct{}

func (nopReporter) Logf(string, ...any) {}
func (nopReporter) Progress(int)        {}

func TestCountryBlocking(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), jobs.NewQueue(db), agentrpc.NewFake(), 2083)
	var asked []string
	s.Fetch = func(_ context.Context, url string) ([]byte, error) {
		asked = append(asked, url)
		switch {
		case strings.Contains(url, "/aa-") && strings.Contains(url, "ipv6"):
			return nil, errors.New("404 Not Found")
		case strings.Contains(url, "/aa-"):
			return []byte("# AA\n192.0.2.0/24\n198.51.100.0/25\n"), nil
		case strings.Contains(url, "/bb-") && strings.Contains(url, "ipv6"):
			return []byte("2001:db8::/32\n"), nil
		case strings.Contains(url, "/bb-"):
			return []byte("203.0.113.0/24\n"), nil
		case strings.Contains(url, "/cc-"):
			return []byte("not a network\n"), nil
		}
		return nil, errors.New("unexpected " + url)
	}
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	c := auth.Client{IP: "198.18.7.7"}

	cfg := fwcfg.Default(2083)
	var ve *validate.Error
	for _, g := range []fwcfg.Geo{{Mode: "deny", Countries: []string{"aa"}}, {Mode: "block"}, {Mode: "block", Countries: []string{"usa"}}} {
		bad := cfg
		bad.Enabled, bad.Geo = true, g
		if _, err := s.Save(ctx, c, admin, bad); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", g, err)
		}
	}
	cfg.Enabled, cfg.Geo = true, fwcfg.Geo{Mode: "block", Countries: []string{"BB", "aa", "cc"}, Ports: []string{"22"}}
	res, err := s.Save(ctx, c, admin, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !res.AddedYourIP || !slices.Equal(res.Config.Geo.Countries, []string{"aa", "bb", "cc"}) {
		t.Errorf("saved: %+v", res)
	}
	j := &jobs.Job{Payload: []byte(`{"refresh":false}`), CreatedBy: "a1"}
	out, err := s.geoJob(ctx, j, nopReporter{})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["fetched"] != 2 || !slices.Equal(m["failed"].([]string), []string{"cc"}) {
		t.Errorf("job: %+v", out)
	}
	req, err := s.Request(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if req.GetGeoMode() != "block" || !slices.Equal(req.GetGeo4(), []string{"192.0.2.0/24", "198.51.100.0/25", "203.0.113.0/24"}) ||
		!slices.Equal(req.GetGeo6(), []string{"2001:db8::/32"}) || req.GetGeoPorts()[0].GetPort() != "22" {
		t.Errorf("request: %s %v %v %v", req.GetGeoMode(), req.GetGeo4(), req.GetGeo6(), req.GetGeoPorts())
	}
	// Fresh: nothing fetched again; a refresh fetches all.
	asked = nil
	if _, err := s.geoJob(ctx, j, nopReporter{}); err != nil || len(asked) != 1 { // only cc, which failed (at IPv4)
		t.Errorf("again: %v %v", asked, err)
	}
	s.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	asked = nil
	if _, err := s.geoJob(ctx, j, nopReporter{}); err != nil || len(asked) != 5 {
		t.Errorf("a week later: %v %v", asked, err)
	}
	// Allow mode with a country still missing: no country rule at all.
	res.Config.Geo.Mode = "allow"
	if _, err := s.Save(ctx, c, admin, res.Config); err != nil {
		t.Fatal(err)
	}
	if req, _ := s.Request(ctx); req.GetGeoMode() != "" {
		t.Errorf("allow with cc missing: %s", req.GetGeoMode())
	}
	o, _ := s.Get(ctx, c, admin)
	if len(o.Geo) != 2 || o.Geo[0].Country != "aa" || o.Geo[0].IPv4 != 2 || o.Geo[1].IPv6 != 1 {
		t.Errorf("overview: %+v", o.Geo)
	}
}

func TestEmptyCountryFails(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), jobs.NewQueue(db), agentrpc.NewFake(), 2083)
	s.Fetch = func(context.Context, string) ([]byte, error) { return []byte("# nothing\n"), nil }
	cfg := fwcfg.Default(2083)
	cfg.Enabled, cfg.Geo = true, fwcfg.Geo{Mode: "allow", Countries: []string{"zz"}}
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	if _, err := s.Save(ctx, auth.Client{IP: "10.0.0.5"}, admin, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.geoJob(ctx, &jobs.Job{Payload: []byte(`{}`)}, nopReporter{}); err == nil {
		t.Error("a country without networks was taken")
	}
	if req, _ := s.Request(ctx); req.GetGeoMode() != "" {
		t.Errorf("allow-only applied with nothing fetched: %s", req.GetGeoMode())
	}
}
