package serversettings

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func TestPHPIni(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), agentrpc.NewFake(), nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	reseller := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	v := agentrpc.FakePHPVersions[0]

	if _, err := s.PHPIni(ctx, reseller, v); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	var ve *validate.Error
	if _, err := s.PHPIni(ctx, admin, "../8"); !errors.As(err, &ve) {
		t.Errorf("a bad version: %v", err)
	}
	got, err := s.PHPIni(ctx, admin, v)
	if err != nil || len(got.Values) != 0 || len(got.Keys) < 20 {
		t.Fatalf("empty: %+v %v", got, err)
	}
	if _, err := s.SetPHPIni(ctx, auth.Client{}, admin, v, map[string]string{"open_basedir": "/"}); !errors.As(err, &ve) {
		t.Errorf("a pool setting: %v", err)
	}
	got, err = s.SetPHPIni(ctx, auth.Client{}, admin, v, map[string]string{"memory_limit": "256M", "expose_php": ""})
	if err != nil || len(got.Values) != 1 || got.Values["memory_limit"] != "256M" {
		t.Fatalf("set: %+v %v", got, err)
	}
	if _, err := s.SetPHPIni(ctx, auth.Client{}, admin, "4.4", map[string]string{"memory_limit": "256M"}); !errors.As(err, &ve) {
		t.Errorf("a version not installed: %v", err)
	}
}

func TestUserDirSetting(t *testing.T) {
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
	if s.UserDir(ctx) {
		t.Fatal("on by default")
	}
	if _, err := s.Update(ctx, auth.Client{}, admin, map[string]any{"web.userdir": true}); err != nil {
		t.Fatal(err)
	}
	if !s.UserDir(ctx) || applied != 1 || !slices.Contains(fake.Calls(), "UserDirSet true") {
		t.Errorf("on: %v applied %d calls %v", s.UserDir(ctx), applied, fake.Calls())
	}
	// The same value again changes nothing.
	if _, err := s.Update(ctx, auth.Client{}, admin, map[string]any{"web.userdir": true}); err != nil || applied != 1 {
		t.Errorf("again: %d %v", applied, err)
	}
}
