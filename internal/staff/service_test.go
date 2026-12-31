package staff_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/staff"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
)

const pw = "correct horse battery"

var areas = []string{"accounts", "dns", "mail", "databases", "monitoring"}

type env struct {
	svc   *staff.Service
	au    *auth.Service
	db    *store.DB
	admin *auth.Principal
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	au, err := auth.NewService(db, rec, box, auth.Options{
		SessionIdle: time.Hour, SessionMax: time.Hour,
		Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "root", Password: pw, Role: store.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	return &env{svc: staff.NewService(db, rec, au, areas), au: au, db: db, admin: &auth.Principal{Login: l, Session: &store.Session{}}}
}

func (e *env) add(t *testing.T, name string, as ...string) staff.Member {
	t.Helper()
	m, err := e.svc.Add(ctx, client, e.admin, staff.New{Username: name, Password: pw, Areas: as})
	if err != nil {
		t.Fatalf("add %s: %v", name, err)
	}
	return m
}

func TestAddAndSignIn(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, "Support1", "mail", "accounts", "mail") // case, order and repeats are tidied
	if m.Username != "support1" || !m.Active || !m.MustChange || !slices.Equal(m.Areas, []string{"accounts", "mail"}) {
		t.Fatalf("%+v", m)
	}
	// It is an admin login with areas, and signs in as itself.
	l, err := e.db.LoginByID(ctx, m.ID)
	if err != nil || l.Role != store.RoleAdmin || !l.IsStaff() || l.IsSubUser() || !slices.Equal(l.StaffAreas, []string{"accounts", "mail"}) {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := e.au.Login(ctx, client, "support1", pw); err != nil {
		t.Errorf("sign in: %v", err)
	}
	// A full admin is not staff, and is not listed.
	root, _ := e.db.LoginByID(ctx, e.admin.Login.ID)
	if root.IsStaff() {
		t.Error("the first admin is staff")
	}
	list, err := e.svc.List(ctx, e.admin)
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != m.ID || !slices.Equal(list.Areas, areas) {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestStaffCannotManageStaff(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, "support1", "accounts")
	l, _ := e.db.LoginByID(ctx, m.ID)
	sp := &auth.Principal{Login: l, Session: &store.Session{}}
	if _, err := e.svc.List(ctx, sp); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("list: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, sp, staff.New{Username: "other", Password: pw, Areas: []string{"accounts"}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("add: %v", err)
	}
	all := []string{"accounts", "dns", "mail", "databases", "monitoring"}
	if _, err := e.svc.Update(ctx, client, sp, m.ID, staff.Change{Areas: &all}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("giving itself more: %v", err)
	}
	if err := e.svc.Delete(ctx, client, sp, m.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("delete: %v", err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := e.svc.List(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	if _, err := e.svc.List(ctx, nil); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
}

func TestUpdateAndDelete(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, "support1", "accounts")
	two := []string{"monitoring", "dns"}
	got, err := e.svc.Update(ctx, client, e.admin, m.ID, staff.Change{Areas: &two})
	if err != nil || !slices.Equal(got.Areas, []string{"dns", "monitoring"}) {
		t.Fatalf("%+v %v", got, err)
	}
	if l, _ := e.db.LoginByID(ctx, m.ID); !slices.Equal(l.StaffAreas, []string{"dns", "monitoring"}) {
		t.Errorf("not stored: %v", l.StaffAreas)
	}
	// A new password ends its sessions and has to be changed.
	if _, err := e.au.Login(ctx, client, "support1", pw); err != nil {
		t.Fatal(err)
	}
	np := "another long password 1"
	if got, err = e.svc.Update(ctx, client, e.admin, m.ID, staff.Change{Password: &np}); err != nil || !got.MustChange {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := e.au.Login(ctx, client, "support1", pw); err == nil {
		t.Error("the old password still works")
	}
	if _, err := e.au.Login(ctx, client, "support1", np); err != nil {
		t.Errorf("the new one: %v", err)
	}
	// Deactivated: cannot sign in; reactivated: can.
	off := false
	if got, err = e.svc.Update(ctx, client, e.admin, m.ID, staff.Change{Active: &off}); err != nil || got.Active {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := e.au.Login(ctx, client, "support1", np); err == nil {
		t.Error("a deactivated login signed in")
	}
	on := true
	if _, err := e.svc.Update(ctx, client, e.admin, m.ID, staff.Change{Active: &on}); err != nil {
		t.Fatal(err)
	}
	// Refused: unknown and no areas.
	var ve *validate.Error
	for _, bad := range [][]string{{}, {"nope"}, {"accounts", "root"}} {
		if _, err := e.svc.Update(ctx, client, e.admin, m.ID, staff.Change{Areas: &bad}); !errors.As(err, &ve) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if err := e.svc.Delete(ctx, client, e.admin, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.LoginByID(ctx, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	// The first admin and ordinary logins are never touched through here.
	if err := e.svc.Delete(ctx, client, e.admin, e.admin.Login.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting the full admin: %v", err)
	}
	if _, err := e.svc.Update(ctx, client, e.admin, e.admin.Login.ID, staff.Change{Areas: &two}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("changing the full admin: %v", err)
	}
}

func TestAddChecks(t *testing.T) {
	e := newEnv(t)
	e.add(t, "support1", "accounts")
	var ve *validate.Error
	for name, in := range map[string]staff.New{
		"no areas":     {Username: "a1", Password: pw},
		"unknown area": {Username: "a1", Password: pw, Areas: []string{"everything"}},
		"weak":         {Username: "a1", Password: "short", Areas: []string{"dns"}},
		"taken":        {Username: "support1", Password: pw, Areas: []string{"dns"}},
		"a bad name":   {Username: "a b", Password: pw, Areas: []string{"dns"}},
	} {
		if _, err := e.svc.Add(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
