package team_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	"github.com/siyamex/XCP/internal/team"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
)

const pw = "correct horse battery"

type env struct {
	svc          *team.Service
	au           *auth.Service
	db           *store.DB
	alice, carol *auth.Principal // the owners of two accounts
	admin        *auth.Principal
}

func principal(l *store.Login) *auth.Principal {
	return &auth.Principal{Login: l, Session: &store.Session{}}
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
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"ssh"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		for i, u := range []string{"alice", "carol"} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u, Username: u, UID: 10001 + i, PackageID: "P", PrimaryDomain: u + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name, role, account string) *auth.Principal {
		l, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: name, Password: pw, Role: role, AccountID: account})
		if err != nil {
			t.Fatal(err)
		}
		return principal(l)
	}
	return &env{
		svc: team.NewService(db, rec, au), au: au, db: db,
		alice: mk("alice", store.RoleUser, "alice"), carol: mk("carol", store.RoleUser, "carol"), admin: mk("root", store.RoleAdmin, ""),
	}
}

func (e *env) add(t *testing.T, p *auth.Principal, account, name string, perms ...string) team.Member {
	t.Helper()
	m, err := e.svc.Add(ctx, client, p, account, team.NewMember{Name: name, Password: pw, Permissions: perms})
	if err != nil {
		t.Fatalf("add %s: %v", name, err)
	}
	return m
}

func TestAddAndSignIn(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, e.alice, "alice", "Bob", "files", "email", "email") // case, order and repeats are tidied
	if m.Username != "alice.bob" || m.Name != "bob" || !m.Active || !m.MustChangePassword || !slices.Equal(m.Permissions, []string{"email", "files"}) {
		t.Fatalf("%+v", m)
	}
	tm, err := e.svc.List(ctx, e.alice, "alice")
	if err != nil || len(tm.Items) != 1 || tm.Items[0].ID != m.ID || tm.Max != team.MaxMembers || len(tm.Areas) != len(team.Areas) {
		t.Fatalf("%+v %v", tm, err)
	}

	// It signs in as itself, and the stored login is a sub-user with its areas.
	res, err := e.au.Login(ctx, client, "alice.bob", pw)
	if err != nil || !res.MustChangePassword {
		t.Fatalf("%+v %v", res, err)
	}
	p, err := e.au.Authenticate(ctx, res.Token)
	if err != nil || p.Login.Role != store.RoleSubuser || !p.Login.IsSubUser() || p.Login.AccountID != "alice" {
		t.Fatalf("%+v %v", p, err)
	}

	// A sub-user cannot manage the team, nor see another account's.
	if _, err := e.svc.List(ctx, p, "alice"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("list as a sub-user: %v", err)
	}
	asUser := *p.Login
	asUser.Role = store.RoleUser // as the router presents it to the services
	if _, err := e.svc.Add(ctx, client, principal(&asUser), "alice", team.NewMember{Name: "eve", Password: pw, Permissions: []string{"email"}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("add as a sub-user: %v", err)
	}
	if err := e.svc.Remove(ctx, client, principal(&asUser), m.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("remove as a sub-user: %v", err)
	}
}

func TestValidation(t *testing.T) {
	e := newEnv(t)
	var ve *validate.Error
	for name, in := range map[string]team.NewMember{
		"no name":        {Password: pw, Permissions: []string{"email"}},
		"capital start":  {Name: "1bob", Password: pw, Permissions: []string{"email"}},
		"a dot":          {Name: "a.b", Password: pw, Permissions: []string{"email"}},
		"too long":       {Name: "abcdefghijklm", Password: pw, Permissions: []string{"email"}},
		"no areas":       {Name: "bob", Password: pw},
		"unknown area":   {Name: "bob", Password: pw, Permissions: []string{"email", "everything"}},
		"a team area":    {Name: "bob", Password: pw, Permissions: []string{"team"}},
		"a weak passwor": {Name: "bob", Password: "short", Permissions: []string{"email"}},
		"a bad email":    {Name: "bob", Password: pw, Email: "nope", Permissions: []string{"email"}},
	} {
		if _, err := e.svc.Add(ctx, client, e.alice, "alice", in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
	e.add(t, e.alice, "alice", "bob", "email")
	if _, err := e.svc.Add(ctx, client, e.alice, "alice", team.NewMember{Name: "bob", Password: pw, Permissions: []string{"email"}}); !errors.As(err, &ve) {
		t.Errorf("a name twice: %v", err)
	}
	// The same name in another account is another login.
	e.add(t, e.carol, "carol", "bob", "email")
}

func TestOnlyTheOwnerAndAdmins(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, e.alice, "alice", "bob", "email")
	// Another account's owner: the account is not theirs.
	if _, err := e.svc.List(ctx, e.carol, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("list: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, e.carol, "alice", team.NewMember{Name: "x", Password: pw, Permissions: []string{"email"}}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("add: %v", err)
	}
	active := false
	if _, err := e.svc.Update(ctx, client, e.carol, m.ID, team.Change{Active: &active}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update: %v", err)
	}
	if err := e.svc.Remove(ctx, client, e.carol, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove: %v", err)
	}
	// Something that is not a sub-user is never reached through the team.
	if _, err := e.svc.Update(ctx, client, e.admin, e.alice.Login.ID, team.Change{Active: &active}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the owner's own login: %v", err)
	}
	if err := e.svc.Remove(ctx, client, e.admin, e.alice.Login.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removing the owner's login: %v", err)
	}
	if _, err := e.svc.List(ctx, nil, "alice"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
	// Admins may help.
	if tm, err := e.svc.List(ctx, e.admin, "alice"); err != nil || len(tm.Items) != 1 {
		t.Errorf("admin: %v", err)
	}
	// A suspended account takes no new sub-users.
	if err := e.db.SetAccountStatus(ctx, "carol", store.AccountSuspended, ""); err != nil {
		t.Fatal(err)
	}
	var c *apperr.Conflict
	if _, err := e.svc.Add(ctx, client, e.carol, "carol", team.NewMember{Name: "x", Password: pw, Permissions: []string{"email"}}); !errors.As(err, &c) {
		t.Errorf("suspended account: %v", err)
	}
}

func TestLimit(t *testing.T) {
	e := newEnv(t)
	for i := range team.MaxMembers {
		e.add(t, e.alice, "alice", fmt.Sprintf("u%d", i), "email")
	}
	var c *apperr.Conflict
	if _, err := e.svc.Add(ctx, client, e.alice, "alice", team.NewMember{Name: "one", Password: pw, Permissions: []string{"email"}}); !errors.As(err, &c) || c.Code != "too_many" {
		t.Errorf("the 21st: %v", err)
	}
}

func TestChanges(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, e.alice, "alice", "bob", "email")
	res, err := e.au.Login(ctx, client, "alice.bob", pw)
	if err != nil {
		t.Fatal(err)
	}

	// A change of areas applies to the next request, with the same session.
	perms := []string{"stats", "dns"}
	if m, err = e.svc.Update(ctx, client, e.alice, m.ID, team.Change{Permissions: &perms}); err != nil || !slices.Equal(m.Permissions, []string{"dns", "stats"}) {
		t.Fatalf("%+v %v", m, err)
	}
	p, err := e.au.Authenticate(ctx, res.Token)
	if err != nil || !slices.Equal(p.Login.Permissions, []string{"dns", "stats"}) {
		t.Fatalf("the session sees the new areas: %+v %v", p, err)
	}
	none := []string{}
	var ve *validate.Error
	if _, err := e.svc.Update(ctx, client, e.alice, m.ID, team.Change{Permissions: &none}); !errors.As(err, &ve) {
		t.Errorf("no areas: %v", err)
	}

	// A new password ends its sessions and must be changed at the next sign-in.
	next := "another long password 1"
	if _, err = e.svc.Update(ctx, client, e.alice, m.ID, team.Change{Password: &next}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.au.Authenticate(ctx, res.Token); err == nil {
		t.Error("the old session still works")
	}
	r2, err := e.au.Login(ctx, client, "alice.bob", next)
	if err != nil || !r2.MustChangePassword {
		t.Fatalf("%+v %v", r2, err)
	}

	// Switched off, it cannot sign in, and its session ends.
	off := false
	if m, err = e.svc.Update(ctx, client, e.alice, m.ID, team.Change{Active: &off}); err != nil || m.Active {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := e.au.Authenticate(ctx, r2.Token); err == nil {
		t.Error("a switched-off sub-user's session works")
	}
	if _, err := e.au.Login(ctx, client, "alice.bob", next); err == nil {
		t.Error("a switched-off sub-user signed in")
	}
	on := true
	if m, err = e.svc.Update(ctx, client, e.alice, m.ID, team.Change{Active: &on}); err != nil || !m.Active {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := e.au.Login(ctx, client, "alice.bob", next); err != nil {
		t.Errorf("after switching on: %v", err)
	}

	// The audit log has the changes, never the password.
	rows, err := e.db.R.QueryContext(ctx, `SELECT COALESCE(details, '') FROM audit_events WHERE action = 'team.update'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		n++
		if d != "" && (contains(d, next) || contains(d, pw)) {
			t.Errorf("a password in the audit log: %s", d)
		}
	}
	if n < 4 {
		t.Errorf("audited changes: %d", n)
	}
}

func contains(s, sub string) bool { return len(sub) > 0 && len(s) >= len(sub) && indexOf(s, sub) >= 0 }

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// A suspended account's sub-users cannot sign in, and are back when the
// account is: the suspension does not touch them, so one the owner had
// switched off stays off.
func TestSuspendedAccount(t *testing.T) {
	e := newEnv(t)
	bob := e.add(t, e.alice, "alice", "bob", "email")
	e.add(t, e.alice, "alice", "amy", "email")
	off := false
	if _, err := e.svc.Update(ctx, client, e.alice, bob.ID, team.Change{Active: &off}); err != nil {
		t.Fatal(err)
	}
	res, err := e.au.Login(ctx, client, "alice.amy", pw)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLoginStatus(ctx, e.db.W, e.alice.Login.ID, store.LoginSuspended); err != nil { // what suspending the account does
		t.Fatal(err)
	}
	if _, err := e.au.Authenticate(ctx, res.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("a sub-user of a suspended account: %v", err)
	}
	if err := store.SetLoginStatus(ctx, e.db.W, e.alice.Login.ID, store.LoginActive); err != nil {
		t.Fatal(err)
	}
	if _, err := e.au.Authenticate(ctx, res.Token); err != nil {
		t.Errorf("after unsuspending: %v", err)
	}
	if _, err := e.au.Login(ctx, client, "alice.bob", pw); err == nil {
		t.Error("the sub-user the owner had switched off is back")
	}
}

func TestRemove(t *testing.T) {
	e := newEnv(t)
	m := e.add(t, e.alice, "alice", "bob", "email")
	res, err := e.au.Login(ctx, client, "alice.bob", pw)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Remove(ctx, client, e.alice, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.au.Authenticate(ctx, res.Token); err == nil {
		t.Error("a removed sub-user's session works")
	}
	if _, err := e.au.Login(ctx, client, "alice.bob", pw); err == nil {
		t.Error("a removed sub-user signed in")
	}
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE login_id = ?`, m.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("sessions left: %d %v", n, err)
	}
	if err := e.svc.Remove(ctx, client, e.alice, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("twice: %v", err)
	}
	// The name is free again, and an account's owner login is still there.
	e.add(t, e.alice, "alice", "bob", "files")
	if _, err := e.db.AccountLogin(ctx, "alice"); err != nil {
		t.Errorf("the owner's login: %v", err)
	}
}

// A sub-user name has a dot, which an account's name cannot have, so a
// sub-user can never take the name of an account created later.
func TestSubUsersCannotTakeAccountNames(t *testing.T) {
	e := newEnv(t)
	e.add(t, e.alice, "alice", "shop", "email")
	taken, err := store.UsernameTaken(ctx, e.db.R, "shop")
	if err != nil || taken {
		t.Errorf("account name shop is taken by a sub-user: %v %v", taken, err)
	}
	if err := validate.Username("alice.shop"); err == nil {
		t.Error("an account can be called alice.shop")
	}
	// The login helper refuses a plain name for a sub-user.
	if _, err := e.au.CreateLogin(ctx, client, e.alice, auth.NewLogin{Username: "shop", Password: pw, Role: store.RoleSubuser, AccountID: "alice", Permissions: []string{"email"}}); err == nil {
		t.Error("a sub-user named like an account")
	}
	// ...and one without an account.
	if _, err := e.au.CreateLogin(ctx, client, e.alice, auth.NewLogin{Username: "alice.x", Password: pw, Role: store.RoleSubuser, Permissions: []string{"email"}}); err == nil {
		t.Error("a sub-user of no account")
	}
}
