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

func TestLogRotationSettings(t *testing.T) {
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

	if _, err := s.GetLogRotation(ctx, reseller); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	r, err := s.GetLogRotation(ctx, admin)
	if err != nil || r != DefaultLogRotation || r.Web.Keep != 14 {
		t.Fatalf("defaults: %+v %v", r, err)
	}
	var ve *validate.Error
	bad := r
	bad.Mail.Frequency = "hourly"
	if _, err := s.SetLogRotation(ctx, c, admin, bad); !errors.As(err, &ve) {
		t.Errorf("hourly: %v", err)
	}
	r.Web.Keep, r.JournalMaxMB = 30, 1000
	if _, err := s.SetLogRotation(ctx, c, admin, r); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetLogRotation(ctx, admin); got != r {
		t.Errorf("saved: %+v", got)
	}
	if !slices.Contains(fake.Calls(), "LogRotationSet web=daily/30 journal=1000") {
		t.Errorf("calls: %v", fake.Calls())
	}
}
