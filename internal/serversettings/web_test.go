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
	"github.com/siyamex/XCP/internal/validate"
)

func TestWebSettings(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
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
