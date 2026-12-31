package serversettings

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func TestWebSettings(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := agentrpc.NewFake()
	s := NewService(db, audit.NewRecorder(db), fake, nil, nil, nil, "dev")
	applied := 0
	s.SetHooks(func(context.Context, string) (int, error) { applied++; return 0, nil }, nil, nil)
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	reseller := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	c := auth.Client{}

	if _, err := s.GetWeb(ctx, reseller); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	g, _ := s.GetWeb(ctx, admin)
	if g != DefaultWebGlobal {
		t.Fatalf("defaults: %+v", g)
	}
	var ve *validate.Error
	for name, change := range map[string]func(*WebGlobal){
		"pm":        func(g *WebGlobal) { g.PM = "adaptive" },
		"children":  func(g *WebGlobal) { g.MaxChildren = 500 },
		"idle":      func(g *WebGlobal) { g.IdleTimeout = 0 },
		"terminate": func(g *WebGlobal) { g.TerminateTimeout = -1 },
		"apache":    func(g *WebGlobal) { g.FrameOptions = "ALLOWALL" },
	} {
		bad := DefaultWebGlobal
		change(&bad)
		if _, err := s.SetWeb(ctx, c, admin, bad); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Apache only: no site is applied again.
	g.HTTP2, g.Nosniff = true, true
	if _, err := s.SetWeb(ctx, c, admin, g); err != nil {
		t.Fatal(err)
	}
	if applied != 0 || !slices.ContainsFunc(fake.Calls(), func(x string) bool { return strings.HasPrefix(x, "WebGlobalSet http2=true") }) {
		t.Errorf("apache only: applied %d, calls %v", applied, fake.Calls())
	}
	// A pool default: every site again.
	g.PM, g.MaxChildren = "dynamic", 20
	if _, err := s.SetWeb(ctx, c, admin, g); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Errorf("pool change applied %d times", applied)
	}
	if pm, children, idle, maxReq, term := s.PoolDefaults(ctx); pm != "dynamic" || children != 20 || idle != 30 || maxReq != 500 || term != 0 {
		t.Errorf("pool defaults: %s %d %d %d %d", pm, children, idle, maxReq, term)
	}
}

func TestWebIncludeSettings(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := agentrpc.NewFake()
	s := NewService(db, audit.NewRecorder(db), fake, nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	reseller := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	c := auth.Client{}
	if _, err := s.SetWebInclude(ctx, c, reseller, WebInclude{Content: "Header set A 1"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	var ve *validate.Error
	if _, err := s.SetWebInclude(ctx, c, admin, WebInclude{Content: "<VirtualHost *:80>"}); !errors.As(err, &ve) {
		t.Errorf("a vhost tag: %v", err)
	}
	var conflict *apperr.Conflict
	if _, err := s.SetWebInclude(ctx, c, admin, WebInclude{Content: "Bogus"}); !errors.As(err, &conflict) || conflict.Code != "check_failed" {
		t.Errorf("refused by Apache: %v", err)
	}
	if got, _ := s.GetWebInclude(ctx, admin); got.Content != "" {
		t.Errorf("a refused include was saved: %q", got.Content)
	}
	if _, err := s.SetWebInclude(ctx, c, admin, WebInclude{Content: "Header set X-Global 1\r\n"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetWebInclude(ctx, admin); got.Content != "Header set X-Global 1" {
		t.Errorf("saved: %q", got.Content)
	}
	if !slices.Contains(fake.Calls(), "WebIncludeSet 21 bytes") {
		t.Errorf("calls: %v", fake.Calls())
	}
}

func TestTLSSettings(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), agentrpc.NewFake(), nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	reseller := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	c := auth.Client{}
	if _, err := s.GetTLS(ctx, reseller); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	if got, _ := s.GetTLS(ctx, admin); got != (TLS{}) {
		t.Errorf("defaults: %+v", got)
	}
	var ve *validate.Error
	for _, bad := range []TLS{{Profile: "old"}, {HSTSMaxAgeDays: 9999}} {
		if _, err := s.SetTLS(ctx, c, admin, bad); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	in := TLS{Profile: "intermediate", OCSPStapling: true, HSTSMaxAgeDays: 180}
	if _, err := s.SetTLS(ctx, c, admin, in); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTLS(ctx, admin); got != in {
		t.Errorf("saved: %+v", got)
	}
}

func TestMySQLSettings(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), agentrpc.NewFake(), nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	reseller := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	c := auth.Client{}
	if _, err := s.GetMySQL(ctx, reseller); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	v, err := s.GetMySQL(ctx, admin)
	if err != nil || v.Preset != "" || len(v.Effective) != 0 || v.Running["max_connections"] != 151 || v.Recommended != "medium" || len(v.Keys) < 10 {
		t.Fatalf("defaults: %+v %v", v, err)
	}
	var ve *validate.Error
	for _, bad := range []MySQLSettings{{Preset: "huge"}, {Custom: map[string]int64{"skip_grant_tables": 1}}, {Custom: map[string]int64{"max_connections": 1}}} {
		if _, err := s.SetMySQL(ctx, c, admin, bad); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	v, err = s.SetMySQL(ctx, c, admin, MySQLSettings{Preset: "medium", Custom: map[string]int64{"max_connections": 300, "slow_query_log": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Effective["innodb_buffer_pool_size"] != 1024 || v.Effective["max_connections"] != 300 || v.Running["max_connections"] != 300 || v.Running["slow_query_log"] != 1 {
		t.Errorf("saved: %+v", v)
	}
	if got, _ := s.GetMySQL(ctx, admin); got.Preset != "medium" || got.Custom["max_connections"] != 300 {
		t.Errorf("stored: %+v", got.MySQLSettings)
	}
}
