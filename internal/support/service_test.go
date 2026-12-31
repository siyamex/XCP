package support_test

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
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/support"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

const pw = "correct horse battery"

var areas = []string{"accounts", "dns", "mail", "databases", "monitoring"}

type env struct {
	svc   *support.Service
	au    *auth.Service
	db    *store.DB
	admin *auth.Principal
	now   time.Time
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
		SessionIdle: time.Hour, SessionMax: 100 * time.Hour,
		Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "root", Password: pw, Role: store.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{svc: support.NewService(db, rec, au, areas), au: au, db: db, admin: &auth.Principal{Login: l, Session: &store.Session{}}, now: time.Now()}
	return e
}

func TestSupportLinkLifecycle(t *testing.T) {
	e := newEnv(t)
	l, err := e.svc.Create(ctx, client, e.admin, support.Input{Note: "Ana from the host", Areas: []string{"accounts", "mail", "accounts"}, Hours: 4})
	if err != nil || l.Token == "" || l.State != "waiting" || !slices.Equal(l.Areas, []string{"accounts", "mail"}) {
		t.Fatalf("created: %+v %v", l, err)
	}
	if d := time.Until(l.ExpiresAt); d < 3*time.Hour+55*time.Minute || d > 4*time.Hour+time.Minute {
		t.Errorf("expires in %v", d)
	}
	// The list never shows the token; the helper's login is not a staff member of the page.
	list, _ := e.svc.List(ctx, e.admin)
	if len(list) != 1 || list[0].Token != "" || list[0].Note != "Ana from the host" {
		t.Fatalf("list: %+v", list)
	}

	// Opening it gives a session of a staff login with those areas, once.
	tok, err := e.svc.Redeem(ctx, client, l.Token)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.au.Authenticate(ctx, tok)
	if err != nil || p.Login.Role != store.RoleAdmin || !p.Login.IsStaff() || !slices.Equal(p.Login.StaffAreas, []string{"accounts", "mail"}) || !store.IsSupportLogin(p.Login.Username) {
		t.Fatalf("the helper: %+v %v", p, err)
	}
	if e.au.MFAEnrollmentRequired(p.Login) {
		t.Error("the helper must set up two-factor sign-in")
	}
	if _, err := e.svc.Redeem(ctx, client, l.Token); !errors.Is(err, support.ErrInvalidLink) {
		t.Errorf("used twice: %v", err)
	}
	if got, _ := e.svc.List(ctx, e.admin); got[0].State != "in_use" || got[0].UsedIP != "192.0.2.7" {
		t.Errorf("state after use: %+v", got[0])
	}

	// Revoking ends the session at once and the token stays useless.
	if err := e.svc.Revoke(ctx, client, e.admin, l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.au.Authenticate(ctx, tok); err == nil {
		t.Error("the session survived the revocation")
	}
	if got, _ := e.svc.List(ctx, e.admin); got[0].State != "revoked" {
		t.Errorf("state: %+v", got[0])
	}
	// Signing in by the helper's name and any password is no way in.
	if _, err := e.au.Login(ctx, client, p.Login.Username, "Aa1-anything"); err == nil {
		t.Error("the helper's login accepted a password")
	}
}

func TestSupportLinkRefusals(t *testing.T) {
	e := newEnv(t)
	staffLogin, err := e.au.CreateLogin(ctx, client, e.admin, auth.NewLogin{Username: "helper1", Password: pw, Role: store.RoleAdmin, StaffAreas: []string{"mail"}})
	if err != nil {
		t.Fatal(err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{}}
	for name, p := range map[string]*auth.Principal{"nobody": nil, "a customer": user, "a staff login": {Login: staffLogin, Session: &store.Session{}}} {
		if _, err := e.svc.Create(ctx, client, p, support.Input{Areas: []string{"mail"}}); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s makes a link: %v", name, err)
		}
		if _, err := e.svc.List(ctx, p); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s lists: %v", name, err)
		}
	}
	var ve *validate.Error
	for name, in := range map[string]support.Input{
		"no areas": {}, "an unknown area": {Areas: []string{"firewall"}}, "settings": {Areas: []string{"staff"}},
		"too long": {Areas: []string{"mail"}, Hours: 73}, "negative": {Areas: []string{"mail"}, Hours: -1},
		"a long note": {Areas: []string{"mail"}, Note: string(make([]byte, 201))}, "a note of two lines": {Areas: []string{"mail"}, Note: "a\nb"},
	} {
		if _, err := e.svc.Create(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Names of helpers are kept: no one else may take one.
	if _, err := e.au.CreateLogin(ctx, client, e.admin, auth.NewLogin{Username: "support0a1b2c3d", Password: pw, Role: store.RoleAdmin}); err == nil {
		t.Error("a login took the name of a helper")
	}
	for _, bad := range []string{"", "x", "not a token", "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567"} {
		if _, err := e.svc.Redeem(ctx, client, bad); !errors.Is(err, support.ErrInvalidLink) {
			t.Errorf("token %q: %v", bad, err)
		}
	}
	// At most twenty at a time.
	for range support.MaxActive {
		if _, err := e.svc.Create(ctx, client, e.admin, support.Input{Areas: []string{"mail"}}); err != nil {
			t.Fatal(err)
		}
	}
	var c *apperr.Conflict
	if _, err := e.svc.Create(ctx, client, e.admin, support.Input{Areas: []string{"mail"}}); !errors.As(err, &c) || c.Code != "too_many" {
		t.Errorf("the twenty-first: %v", err)
	}
}

func TestSupportLinkExpiresAndIsCleanedUp(t *testing.T) {
	e := newEnv(t)
	l, err := e.svc.Create(ctx, client, e.admin, support.Input{Areas: []string{"dns"}, Hours: 1})
	if err != nil {
		t.Fatal(err)
	}
	// After it expired nothing opens it; the session of an opened one ends with it.
	tok, err := e.svc.Redeem(ctx, client, l.Token)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.au.Authenticate(ctx, tok)
	if err != nil || time.Until(p.Session.ExpiresAt) > time.Hour+time.Minute {
		t.Fatalf("the session lasts as long as the link: %v %v", p, err)
	}
	l2, _ := e.svc.Create(ctx, client, e.admin, support.Input{Areas: []string{"dns"}, Hours: 1})
	e.svc.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := e.svc.Redeem(ctx, client, l2.Token); !errors.Is(err, support.ErrInvalidLink) {
		t.Errorf("an expired link: %v", err)
	}
	got, _ := e.svc.List(ctx, e.admin)
	states := map[string]string{}
	for _, g := range got {
		states[g.ID] = g.State
	}
	if states[l.ID] != "ended" || states[l2.ID] != "expired" {
		t.Errorf("states: %v", states)
	}
	// A day later they and their helper logins are gone.
	e.svc.Now = func() time.Time { return time.Now().Add(30 * time.Hour) }
	if got, _ := e.svc.List(ctx, e.admin); len(got) != 0 {
		t.Errorf("not cleaned up: %+v", got)
	}
	if _, err := e.db.LoginByID(ctx, p.Login.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the helper's login is still there: %v", err)
	}
}
