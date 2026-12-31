package announcements_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/announcements"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
	pw     = "a long enough test password"
)

type env struct {
	svc                        *announcements.Service
	admin, reseller, other     *auth.Principal
	direct, resold, resellerUs *auth.Principal
	now                        time.Time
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
	au, err := auth.NewService(db, rec, box, auth.Options{SessionIdle: time.Hour, SessionMax: time.Hour, Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	pl := plans.NewService(db, rec)
	if err := pl.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	pr := func(l *store.Login) *auth.Principal { return &auth.Principal{Login: l, Session: &store.Session{}} }
	login := func(in auth.NewLogin) *store.Login {
		in.Password = pw
		l, err := au.CreateLogin(ctx, client, nil, in)
		if err != nil {
			t.Fatal(in.Username, err)
		}
		return l
	}
	admin := login(auth.NewLogin{Username: "root", Role: store.RoleAdmin})
	res := login(auth.NewLogin{Username: "res1", Role: store.RoleReseller})
	res2 := login(auth.NewLogin{Username: "res2", Role: store.RoleReseller})
	pkgs, _ := pl.ListPackages(ctx, pr(admin))
	account := func(name, owner string, uid int) *store.Login {
		a := &store.Account{ID: "acc-" + name, Username: name, UID: uid, OwnerID: owner, PackageID: pkgs[0].ID, PrimaryDomain: name + ".example", Status: store.AccountActive}
		if err := store.InsertAccount(ctx, db.W, a); err != nil {
			t.Fatal(err)
		}
		return login(auth.NewLogin{Username: name, Role: store.RoleUser, AccountID: a.ID, OwnerID: owner})
	}
	e := &env{
		admin: pr(admin), reseller: pr(res), other: pr(res2),
		direct: pr(account("direct1", "", 10001)), resold: pr(account("resold1", res.ID, 10002)), resellerUs: pr(res2),
		now: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC),
	}
	e.svc = announcements.NewService(db, rec)
	e.svc.Now = func() time.Time { return e.now }
	return e
}

func titles(t *testing.T, e *env, p *auth.Principal) []string {
	t.Helper()
	items, err := e.svc.Current(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, i := range items {
		out = append(out, i.Title)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAudiences(t *testing.T) {
	e := newEnv(t)
	at := func(d time.Duration) *time.Time { x := e.now.Add(d); return &x }
	mk := func(p *auth.Principal, in announcements.Input) announcements.Announcement {
		t.Helper()
		a, err := e.svc.Save(ctx, client, p, "", in)
		if err != nil {
			t.Fatal(in.Title, err)
		}
		return a
	}
	mk(e.admin, announcements.Input{Audience: "customers", Level: "info", Title: "to customers"})
	mk(e.admin, announcements.Input{Audience: "resellers", Level: "info", Title: "to resellers"})
	maint := mk(e.admin, announcements.Input{Audience: "all", Level: "warning", Title: "maintenance", Body: "Tonight\n22:00", StartsAt: at(-time.Hour), EndsAt: at(time.Hour)})
	mk(e.admin, announcements.Input{Audience: "all", Level: "info", Title: "later", StartsAt: at(time.Hour)})
	mk(e.admin, announcements.Input{Audience: "all", Level: "info", Title: "over", StartsAt: at(-2 * time.Hour), EndsAt: at(-time.Hour)})
	mine := mk(e.reseller, announcements.Input{Audience: "customers", Level: "info", Title: "from res1"})

	for name, c := range map[string]struct {
		p    *auth.Principal
		want []string
	}{
		"admin's customer":    {e.direct, []string{"maintenance", "to customers"}},
		"reseller's customer": {e.resold, []string{"maintenance", "from res1", "to customers"}},
		"reseller":            {e.reseller, []string{"maintenance", "to resellers"}},
		"admin":               {e.admin, []string{}},
	} {
		if got := titles(t, e, c.p); !eq(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if got, _ := e.svc.List(ctx, e.admin); len(got) != 5 {
		t.Errorf("admin's list: %d", len(got))
	}
	if got, _ := e.svc.List(ctx, e.reseller); len(got) != 1 || got[0].State != "shown" {
		t.Errorf("reseller's list: %+v", got)
	}
	if _, err := e.svc.List(ctx, e.direct); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer's list: %v", err)
	}

	// Dismissed: gone for that login only, counted for the writer.
	if err := e.svc.Dismiss(ctx, e.direct, maint.ID); err != nil {
		t.Fatal(err)
	}
	if got := titles(t, e, e.direct); !eq(got, []string{"to customers"}) {
		t.Errorf("after dismissing: %v", got)
	}
	if got := titles(t, e, e.resold); len(got) != 3 {
		t.Errorf("another customer: %v", got)
	}
	if err := e.svc.Dismiss(ctx, e.direct, mine.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("dismissing another reseller's: %v", err)
	}
	list, _ := e.svc.List(ctx, e.admin)
	for _, a := range list {
		if a.ID == maint.ID && a.Dismissed != 1 {
			t.Errorf("dismissed count %d", a.Dismissed)
		}
	}

	// Time moves on: maintenance ends, "later" starts.
	e.now = e.now.Add(90 * time.Minute)
	if got := titles(t, e, e.resold); !eq(got, []string{"later", "from res1", "to customers"}) {
		t.Errorf("later: %v", got)
	}

	// Only the writer changes or removes its own.
	if _, err := e.svc.Save(ctx, client, e.other, mine.ID, announcements.Input{Audience: "customers", Level: "info", Title: "x"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another reseller changes: %v", err)
	}
	if err := e.svc.Delete(ctx, client, e.admin, mine.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin removes a reseller's: %v", err)
	}
	if a, err := e.svc.Save(ctx, client, e.reseller, mine.ID, announcements.Input{Audience: "customers", Level: "warning", Title: "from res1, changed"}); err != nil || a.Level != "warning" {
		t.Errorf("change: %+v %v", a, err)
	}
	if err := e.svc.Delete(ctx, client, e.reseller, mine.ID); err != nil {
		t.Errorf("delete: %v", err)
	}
	if got := titles(t, e, e.resold); !eq(got, []string{"later", "to customers"}) {
		t.Errorf("after delete: %v", got)
	}
}

func TestInput(t *testing.T) {
	e := newEnv(t)
	start := e.now
	before := e.now.Add(-time.Minute)
	long := make([]byte, 4001)
	for i := range long {
		long[i] = 'a'
	}
	for name, c := range map[string]struct {
		p  *auth.Principal
		in announcements.Input
	}{
		"title":    {e.admin, announcements.Input{Audience: "all", Level: "info"}},
		"body":     {e.admin, announcements.Input{Audience: "all", Level: "info", Title: "x", Body: string(long)}},
		"level":    {e.admin, announcements.Input{Audience: "all", Level: "urgent", Title: "x"}},
		"audience": {e.reseller, announcements.Input{Audience: "all", Level: "info", Title: "x"}},
		"ends_at":  {e.admin, announcements.Input{Audience: "all", Level: "info", Title: "x", StartsAt: &start, EndsAt: &before}},
	} {
		var ve *validate.Error
		if _, err := e.svc.Save(ctx, client, c.p, "", c.in); !errors.As(err, &ve) || ve.Field != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.Save(ctx, client, e.direct, "", announcements.Input{Audience: "customers", Level: "info", Title: "x"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer writes: %v", err)
	}
}
