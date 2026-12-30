package databases_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/store"
)

func TestPostgreSQL(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")

	// Off: nothing of PostgreSQL can be made, and the overview says so.
	if _, err := e.svc.CreateDatabase(ctx, client, user, a.ID, "pgsql", "shop"); !conflict(err, "pg_off") {
		t.Fatalf("made while off: %v", err)
	}
	if o, err := e.svc.Overview(ctx, user, a.ID); err != nil || o.PostgreSQL {
		t.Fatalf("overview while off: %+v %v", o, err)
	}
	if _, err := e.svc.CreateDatabase(ctx, client, user, a.ID, "oracle", "shop"); !field(err, "engine") {
		t.Fatalf("unknown engine: %v", err)
	}
	if _, err := e.svc.SetPostgreSQL(ctx, client, user, true); err == nil {
		t.Fatal("a customer turned PostgreSQL on")
	}
	st, err := e.svc.SetPostgreSQL(ctx, client, e.admin, true)
	if err != nil || !st.Enabled || !st.Running {
		t.Fatalf("on: %+v %v", st, err)
	}

	// The wizard makes a database and a user with everything on it.
	res, err := e.svc.Wizard(ctx, client, user, a.ID, databases.WizardInput{Engine: "pgsql", Database: "shop", User: "app", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, res.JobID)
	if res.Host != databases.PGConnectHost || res.Database.Engine != store.EnginePG {
		t.Fatalf("wizard: %+v", res)
	}
	req, dbs := e.fake.PGAccount("alice")
	if req == nil || len(dbs) != 1 || dbs[0] != "alice_shop" || len(req.GetUsers()) != 1 {
		t.Fatalf("applied: %v %v", req, dbs)
	}
	u := req.GetUsers()[0]
	if u.GetName() != "alice_app" || !strings.HasPrefix(u.GetVerifier(), "SCRAM-SHA-256$4096:") || len(u.GetGrants()) != 1 || u.GetGrants()[0].GetReadOnly() {
		t.Fatalf("user: %v", u)
	}
	// MariaDB got nothing of it.
	if mdbs, musers, _ := e.fake.MySQLAccount("alice"); len(mdbs) != 0 || len(musers) != 0 {
		t.Fatalf("MariaDB has %v %v", mdbs, musers)
	}

	// A MariaDB database of the same name is another database.
	my, err := e.svc.CreateDatabase(ctx, client, user, a.ID, "", "shop")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, my.JobID)

	// Export and import go to PostgreSQL, not to the MariaDB database of the same name.
	if id, err := e.svc.Export(ctx, client, user, res.Database.ID); err != nil {
		t.Fatal(err)
	} else {
		e.waitJob(t, id)
	}
	if id, err := e.svc.Import(ctx, client, user, res.Database.ID, "dump.sql"); err != nil {
		t.Fatal(err)
	} else {
		e.waitJob(t, id)
	}
	if calls := e.fake.Calls(); !slices.Contains(calls, "MySQLDatabaseExport pg alice_shop") || !slices.Contains(calls, "MySQLDatabaseImport pg alice_shop dump.sql") {
		t.Errorf("calls: %v", calls)
	}

	// A read-only user; grants do not cross engines; PostgreSQL has ALL or SELECT.
	ro, err := e.svc.CreateUser(ctx, client, user, a.ID, "pgsql", "reader", pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetGrant(ctx, client, user, ro.ID, my.ID, databases.GrantInput{}); !conflict(err, "engine_mismatch") {
		t.Fatalf("grant across engines: %v", err)
	}
	if _, err := e.svc.SetGrant(ctx, client, user, ro.ID, res.Database.ID, databases.GrantInput{Privileges: []string{"INSERT"}}); !field(err, "privileges") {
		t.Fatalf("INSERT on PostgreSQL: %v", err)
	}
	job, err := e.svc.SetGrant(ctx, client, user, ro.ID, res.Database.ID, databases.GrantInput{Privileges: []string{"select"}})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, job)
	req, _ = e.fake.PGAccount("alice")
	for _, u := range req.GetUsers() {
		if u.GetName() == "alice_reader" && (len(u.GetGrants()) != 1 || !u.GetGrants()[0].GetReadOnly()) {
			t.Fatalf("reader: %v", u)
		}
	}

	// The overview shows both engines with sizes.
	o, err := e.svc.Overview(ctx, user, a.ID)
	if err != nil || !o.PostgreSQL || len(o.Databases) != 2 {
		t.Fatalf("overview: %+v %v", o, err)
	}
	for _, d := range o.Databases {
		if d.SizeBytes == nil {
			t.Errorf("%s %s: no size", d.Engine, d.Name)
		}
	}

	// MariaDB-only actions refuse PostgreSQL databases.
	if _, err := e.svc.Maintain(ctx, client, user, res.Database.ID, "check"); !conflict(err, "not_supported") {
		t.Errorf("maintain: %v", err)
	}

	// Adminer signs in with the account's PostgreSQL databases alone (ADR-0257).
	if tk, _, err := e.svc.Signon(ctx, client, user, a.ID, store.EnginePG); err != nil || len(tk) != 64 || !o.Adminer {
		t.Fatalf("adminer: %q %v %v", tk, err, o.Adminer)
	}
	if calls := e.fake.Calls(); !slices.Contains(calls, "PGSignon alice alice_shop") {
		t.Errorf("signon calls: %v", calls)
	}

	// Rename and delete go to PostgreSQL.
	rn, err := e.svc.RenameDatabase(ctx, client, user, res.Database.ID, "store")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, rn.JobID)
	if _, dbs := e.fake.PGAccount("alice"); len(dbs) != 1 || dbs[0] != "alice_store" {
		t.Fatalf("renamed: %v", dbs)
	}
	job, err = e.svc.DeleteDatabase(ctx, client, user, res.Database.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, job)
	if _, dbs := e.fake.PGAccount("alice"); len(dbs) != 0 {
		t.Fatalf("after delete: %v", dbs)
	}
	if mdbs, _, _ := e.fake.MySQLAccount("alice"); len(mdbs) != 1 {
		t.Fatalf("the MariaDB database went too: %v", mdbs)
	}

	// Suspension locks; termination removes.
	if _, err := e.accts.Suspend(ctx, client, e.admin, a.ID, "test"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { r, _ := e.fake.PGAccount("alice"); return r != nil && r.GetLocked() })
	if _, err := e.accts.Terminate(ctx, client, e.admin, a.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { r, _ := e.fake.PGAccount("alice"); return r == nil })
	if !slices.Contains(e.fake.Calls(), "PGAccountRemove alice") {
		t.Fatalf("calls: %v", e.fake.Calls())
	}
}
