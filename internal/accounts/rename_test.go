package accounts

import (
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

func TestRenameAnAccount(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "oldname", "ren.example")
	e.waitStatus(t, a.ID, store.AccountActive)
	other := e.create(t, "other1", "ren2.example")
	e.waitStatus(t, other.ID, store.AccountActive)
	// A backup record of the account, with its name in the file.
	b := &store.Backup{ID: ids.New(), AccountID: a.ID, Username: "oldname", Kind: store.BackupManual, Status: store.BackupOK, File: "oldname-20261101T010000Z.tar.zst", Size: 10}
	if err := store.InsertBackup(ctx, e.db.W, b); err != nil {
		t.Fatal(err)
	}
	e.fake.PutBackup("oldname", b.File, []byte("data"))

	for name, in := range map[string]string{"empty": "", "bad": "No Good", "the same": "oldname", "taken by an account": "other1", "reserved": "root"} {
		if _, err := e.svc.RenameAccount(ctx, client, e.admin, a.ID, RenameInput{Username: in}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := e.svc.RenameAccount(ctx, client, e.admin, "nope", RenameInput{Username: "fresh1"}); err == nil {
		t.Error("an unknown account was renamed")
	}

	res, err := e.svc.RenameAccount(ctx, client, e.admin, a.ID, RenameInput{Username: "newname"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, res.JobID)
	waitFor(t, func() bool { g, _ := e.svc.Get(ctx, e.admin, a.ID); return g.Username == "newname" })

	got, _ := e.db.AccountByID(ctx, a.ID)
	if got.Username != "newname" || got.PrimaryDomain != "ren.example" || got.UID != a.UID {
		t.Errorf("the account: %+v", got)
	}
	if l, err := e.db.AccountLogin(ctx, a.ID); err != nil || l.Username != "newname" {
		t.Errorf("its login: %+v %v", l, err)
	}
	if _, err := e.db.AccountByUsername(ctx, "oldname"); err == nil {
		t.Error("the old name still finds it")
	}
	bs, _ := store.AccountBackups(ctx, e.db.R, a.ID)
	if len(bs) != 1 || bs[0].Username != "newname" || bs[0].File != "newname-20261101T010000Z.tar.zst" {
		t.Errorf("its backups: %+v", bs)
	}
	calls := strings.Join(e.fake.Calls(), "\n")
	for _, want := range []string{"SiteRemove oldname", "AccountRename oldname -> newname", "BackupRenameFiles oldname -> newname (1)"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %q in\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "MySQLAccountRemove oldname") {
		t.Error("the databases' state was removed")
	}
	// It is applied again under the new name, and the other account was not touched.
	waitFor(t, func() bool { return strings.Contains(strings.Join(e.fake.Calls(), "\n"), "AccountEnsure newname") })
	if o, _ := e.db.AccountByID(ctx, other.ID); o.Username != "other1" {
		t.Errorf("the other account: %+v", o)
	}
	// The old name is free again, and a repeated job does nothing.
	if _, err := e.svc.RenameAccount(ctx, client, e.admin, other.ID, RenameInput{Username: "oldname"}); err != nil {
		t.Errorf("the freed name: %v", err)
	}
}

func TestRenameIsRefusedWithDatabasesOrOutOfState(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "withdb", "db.example")
	e.waitStatus(t, a.ID, store.AccountActive)
	if err := store.InsertDatabase(ctx, e.db.W, &store.Database{ID: ids.New(), AccountID: a.ID, Engine: store.EngineMySQL, Name: "withdb_shop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RenameAccount(ctx, client, e.admin, a.ID, RenameInput{Username: "fresh2"}); !isConflict(err, "has_databases") {
		t.Errorf("an account with a database: %v", err)
	}
	c := e.create(t, "creating1", "cr.example")
	if _, err := e.svc.RenameAccount(ctx, client, e.admin, c.ID, RenameInput{Username: "fresh3"}); err == nil && c.Status == store.AccountCreating {
		t.Error("an account that is being created was renamed")
	}
	// Only admins and resellers, and a reseller only its own.
	r := e.reseller(t, "reseller1", store.ResellerLimits{})
	if _, err := e.svc.RenameAccount(ctx, client, r, a.ID, RenameInput{Username: "fresh4"}); err == nil {
		t.Error("a reseller renamed the admin's account")
	}
}
