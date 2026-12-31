package serversettings

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func TestResolversAndTime(t *testing.T) {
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

	if _, err := s.Resolvers(ctx, reseller); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	var ve *validate.Error
	if _, err := s.SetResolvers(ctx, c, admin, []string{"dns.google"}); !errors.As(err, &ve) {
		t.Errorf("a name: %v", err)
	}
	r, err := s.SetResolvers(ctx, c, admin, []string{"9.9.9.9"})
	if err != nil || len(r.Configured) != 1 || r.InUse[0] != "9.9.9.9" {
		t.Fatalf("set: %+v %v", r, err)
	}
	if r, _ := s.SetResolvers(ctx, c, admin, []string{}); len(r.Configured) != 0 || len(r.InUse) == 0 {
		t.Errorf("clear: %+v", r)
	}

	if _, err := s.TimeSync(ctx, reseller); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	if _, err := s.SetTimeSync(ctx, c, admin, true, []string{"bad name"}); !errors.As(err, &ve) {
		t.Errorf("a bad server: %v", err)
	}
	ts, err := s.SetTimeSync(ctx, c, admin, false, []string{"time.cloudflare.com"})
	if err != nil || ts.Enabled || len(ts.Servers) != 1 || ts.Now.IsZero() {
		t.Fatalf("set: %+v %v", ts, err)
	}
	if ts, _ := s.SetTimeSync(ctx, c, admin, true, nil); !ts.Enabled || len(ts.Servers) != 0 {
		t.Errorf("back on: %+v", ts)
	}
}
