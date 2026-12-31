package dbservers_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/dbservers"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type env struct {
	svc   *dbservers.Service
	db    *store.DB
	agent *agentrpc.Fake
	admin *auth.Principal
	user  *auth.Principal
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key := make([]byte, 32)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{db: db, agent: agentrpc.NewFake()}
	e.svc = dbservers.NewService(db, audit.NewRecorder(db), box, e.agent)
	e.admin = &auth.Principal{Login: &store.Login{ID: "A", Role: store.RoleAdmin}, Session: &store.Session{}}
	e.user = &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "a"}, Session: &store.Session{}}
	return e
}

func in(name, host string) dbservers.Input {
	return dbservers.Input{Name: name, Host: host, Port: 3306, AdminUser: "xcp_admin", Password: "a very secret admin password", ClientHost: "203.0.113.5"}
}

func (e *env) add(t *testing.T, name, host string) *dbservers.Server {
	t.Helper()
	s, err := e.svc.Create(ctx, client, e.admin, in(name, host))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateTestsPushesAndHidesThePassword(t *testing.T) {
	e := newEnv(t)
	s := e.add(t, "Primary", "db1.example.com")
	if s.Name != "Primary" || s.Host != "db1.example.com" || s.Port != 3306 || s.Accounts != 0 || s.Default {
		t.Errorf("%+v", s)
	}
	if ids := e.agent.MySQLServerIDs(); len(ids) != 1 || ids[0] != s.ID {
		t.Errorf("the agent was given %v", ids)
	}
	calls := strings.Join(e.agent.Calls(), "|")
	if !strings.Contains(calls, "MySQLServerTest db1.example.com") || !strings.Contains(calls, "MySQLServersApply") {
		t.Errorf("tested and pushed: %s", calls)
	}
	// The password is sealed in the database, never in what the API returns or the audit log keeps.
	d, err := e.db.DBServerByID(ctx, s.ID)
	if err != nil || strings.Contains(d.Password, "secret") || d.Password == "" {
		t.Errorf("stored password %q %v", d.Password, err)
	}
	var leaked int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%secret%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("the audit log has the password: %d %v", leaked, err)
	}
	var created int
	_ = e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'db_server.create'`).Scan(&created)
	if created != 1 {
		t.Errorf("audit entries: %d", created)
	}
	l, _ := e.svc.List(ctx, e.admin)
	if len(l) != 1 || l[0].ID != s.ID {
		t.Errorf("%+v", l)
	}
}

func TestCreateRefusals(t *testing.T) {
	e := newEnv(t)
	var ve *validate.Error
	for what, mut := range map[string]func(*dbservers.Input){
		"no name":     func(i *dbservers.Input) { i.Name = " " },
		"a long name": func(i *dbservers.Input) { i.Name = strings.Repeat("n", 61) },
		"no password": func(i *dbservers.Input) { i.Password = "" },
	} {
		i := in("S", "db1.example.com")
		mut(&i)
		if _, err := e.svc.Create(ctx, client, e.admin, i); !errors.As(err, &ve) {
			t.Errorf("%s: %v", what, err)
		}
	}
	var c *apperr.Conflict
	if _, err := e.svc.Create(ctx, client, e.admin, in("Refused", "refuse.example")); !errors.As(err, &c) || c.Code != "db_server_refused" {
		t.Errorf("a server that refuses: %v", err)
	}
	if l, _ := e.svc.List(ctx, e.admin); len(l) != 0 || len(e.agent.MySQLServerIDs()) != 0 {
		t.Errorf("a refused server was kept: %v %v", l, e.agent.MySQLServerIDs())
	}
	bad := in("Bad", "db1.example.com")
	bad.ClientHost = "%"
	if _, err := e.svc.Create(ctx, client, e.admin, bad); err == nil {
		t.Error("a client host of % was accepted")
	}
	bad = in("Bad", "db 1")
	if _, err := e.svc.Create(ctx, client, e.admin, bad); err == nil {
		t.Error("a bad host was accepted")
	}
	e.add(t, "One", "db1.example.com")
	if _, err := e.svc.Create(ctx, client, e.admin, in("One", "db2.example.com")); !errors.As(err, &c) || c.Code != "name_taken" {
		t.Errorf("a name twice: %v", err)
	}
	if ids := e.agent.MySQLServerIDs(); len(ids) != 1 {
		t.Errorf("a refused server reached the agent: %v", ids)
	}
	for i := 1; i < dbservers.MaxServers; i++ {
		e.add(t, "S"+strings.Repeat("x", i), "db1.example.com")
	}
	if _, err := e.svc.Create(ctx, client, e.admin, in("Last", "db1.example.com")); !errors.As(err, &c) || c.Code != "limit_reached" {
		t.Errorf("the limit: %v", err)
	}
}

func TestAdminOnly(t *testing.T) {
	e := newEnv(t)
	s := e.add(t, "One", "db1.example.com")
	for name, f := range map[string]func() error{
		"list":   func() error { _, err := e.svc.List(ctx, e.user); return err },
		"create": func() error { _, err := e.svc.Create(ctx, client, e.user, in("X", "db1.example.com")); return err },
		"test":   func() error { _, err := e.svc.Test(ctx, e.user, in("X", "db1.example.com")); return err },
		"update": func() error {
			_, err := e.svc.Update(ctx, client, e.user, s.ID, in("X", "db1.example.com"))
			return err
		},
		"delete":  func() error { return e.svc.Delete(ctx, client, e.user, s.ID) },
		"default": func() error { return e.svc.SetDefault(ctx, client, e.user, s.ID) },
	} {
		if err := f(); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUpdateKeepsThePasswordAndTestsFirst(t *testing.T) {
	e := newEnv(t)
	s := e.add(t, "One", "db1.example.com")
	before, _ := e.db.DBServerByID(ctx, s.ID)
	i := in("Renamed", "db1.example.com")
	i.Password = ""
	i.ClientHost = "203.0.113.9"
	got, err := e.svc.Update(ctx, client, e.admin, s.ID, i)
	if err != nil || got.Name != "Renamed" || got.ClientHost != "203.0.113.9" {
		t.Fatalf("%+v %v", got, err)
	}
	after, _ := e.db.DBServerByID(ctx, s.ID)
	if after.Password != before.Password {
		t.Error("an empty password changed the saved one")
	}
	i.Host, i.Password = "refuse.example", ""
	var c *apperr.Conflict
	if _, err := e.svc.Update(ctx, client, e.admin, s.ID, i); !errors.As(err, &c) {
		t.Errorf("a change to a server that refuses: %v", err)
	}
	if now, _ := e.db.DBServerByID(ctx, s.ID); now.Host != "db1.example.com" {
		t.Error("a refused change was kept")
	}
	i.Host, i.Password = "db1.example.com", "a new password for it"
	if _, err := e.svc.Update(ctx, client, e.admin, s.ID, i); err != nil {
		t.Fatal(err)
	}
	if now, _ := e.db.DBServerByID(ctx, s.ID); now.Password == before.Password {
		t.Error("a new password was not saved")
	}
	if _, err := e.svc.Update(ctx, client, e.admin, "nope", i); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown server: %v", err)
	}
}

func TestDefaultAndDelete(t *testing.T) {
	e := newEnv(t)
	a, b := e.add(t, "A", "db1.example.com"), e.add(t, "B", "db2.example.com")
	if e.svc.DefaultID(ctx) != "" {
		t.Error("a default from nothing")
	}
	if err := e.svc.SetDefault(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetDefault(ctx, client, e.admin, b.ID); err != nil || e.svc.DefaultID(ctx) != b.ID {
		t.Fatalf("one default at a time: %q %v", e.svc.DefaultID(ctx), err)
	}
	if l, _ := e.svc.List(ctx, e.admin); !l[1].Default || l[0].Default {
		t.Errorf("%+v", l)
	}
	if err := e.svc.SetDefault(ctx, client, e.admin, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown default: %v", err)
	}
	if e.svc.DefaultID(ctx) != b.ID {
		t.Error("a refused default changed it")
	}
	if err := e.svc.SetDefault(ctx, client, e.admin, ""); err != nil || e.svc.DefaultID(ctx) != "" {
		t.Errorf("back to this server's own: %v", err)
	}
}

func TestDeleteRefusedWhileInUse(t *testing.T) {
	e := newEnv(t)
	a := e.add(t, "A", "db1.example.com")
	b := e.add(t, "B", "db2.example.com")
	err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"ssh"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte(`{}`)}, true); err != nil {
			return err
		}
		return store.InsertAccount(ctx, tx, &store.Account{ID: "acc", Username: "alice", UID: 10001, PackageID: "P", PrimaryDomain: "alice.example", Status: store.AccountActive, DBServerID: a.ID})
	})
	if err != nil {
		t.Fatal(err)
	}
	var c *apperr.Conflict
	if err := e.svc.Delete(ctx, client, e.admin, a.ID); !errors.As(err, &c) || c.Code != "in_use" {
		t.Errorf("a server with an account: %v", err)
	}
	if l, _ := e.svc.List(ctx, e.admin); l[0].Accounts != 1 || len(e.agent.MySQLServerIDs()) != 2 {
		t.Errorf("the refusal changed something: %+v %v", l, e.agent.MySQLServerIDs())
	}
	if err := e.svc.Delete(ctx, client, e.admin, b.ID); err != nil {
		t.Fatal(err)
	}
	if ids := e.agent.MySQLServerIDs(); len(ids) != 1 || ids[0] != a.ID {
		t.Errorf("the agent still has the removed server: %v", ids)
	}
	if err := e.svc.Delete(ctx, client, e.admin, b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("twice: %v", err)
	}
}
