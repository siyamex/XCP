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

func TestOverrides(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := agentrpc.NewFake()
	s := NewService(db, audit.NewRecorder(db), fake, nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	user := &auth.Principal{Login: &store.Login{ID: "u1", Role: store.RoleUser}, Session: &store.Session{}}
	c := auth.Client{}

	list, err := s.Overrides(ctx, admin)
	if err != nil || len(list) != 3 || list[0].ID != "sshd" || !list[0].Installed || list[1].Installed {
		t.Fatalf("%+v %v", list, err)
	}
	got, err := s.SetOverride(ctx, c, admin, "sshd", "ClientAliveInterval 60")
	if err != nil || got.Content != "ClientAliveInterval 60" || got.ID != "sshd" {
		t.Fatalf("%+v %v", got, err)
	}
	if list, _ = s.Overrides(ctx, admin); list[0].Size != int64(len("ClientAliveInterval 60")) {
		t.Errorf("size: %+v", list[0])
	}
	// The service's checker says no: nothing changes, and the answer says why.
	fake.SetOverrideFailure("line 1: Bad configuration option: Foo")
	_, err = s.SetOverride(ctx, c, admin, "sshd", "Foo bar")
	var conflict *apperr.Conflict
	if !errors.As(err, &conflict) || conflict.Code != "check_failed" {
		t.Fatalf("%v", err)
	}
	if got, _ := s.Override(ctx, admin, "sshd"); got.Content != "ClientAliveInterval 60" {
		t.Errorf("changed after a refusal: %q", got.Content)
	}
	var ve *validate.Error
	if _, err := s.SetOverride(ctx, c, admin, "nginx", "x"); !errors.As(err, &ve) {
		t.Errorf("unknown target: %v", err)
	}
	if _, err := s.SetOverride(ctx, c, admin, "sshd", "a\x00b"); !errors.As(err, &ve) {
		t.Errorf("bad text: %v", err)
	}
	// An unchanged save is not audited again; the text is never in the audit log.
	if _, err := s.SetOverride(ctx, c, admin, "sshd", "ClientAliveInterval 60"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'server.override'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("audited: %d %v", n, err)
	}
	if err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%ClientAlive%'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the text is in the audit log: %d %v", n, err)
	}
	// Admins only.
	if _, err := s.Overrides(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	if _, err := s.SetOverride(ctx, c, user, "sshd", "x"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer sets: %v", err)
	}
}
