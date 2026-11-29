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
	"github.com/siyamex/XCP/internal/validate"
)

func TestPHPIni(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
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
