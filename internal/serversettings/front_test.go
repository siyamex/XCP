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

func TestFront(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), agentrpc.NewFake(), nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := s.GetFront(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	if f, _ := s.GetFront(ctx, admin); f.Mode != "apache" {
		t.Errorf("default: %+v", f)
	}
	var ve *validate.Error
	if _, err := s.SetFront(ctx, auth.Client{}, admin, "caddy"); !errors.As(err, &ve) {
		t.Errorf("unknown: %v", err)
	}
	if f, err := s.SetFront(ctx, auth.Client{}, admin, "nginx"); err != nil || f.Mode != "nginx" || f.NginxState != "active" {
		t.Errorf("nginx: %+v %v", f, err)
	}
}
