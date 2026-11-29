package backups_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/store"
)

func TestPartialBackupAndRestoreFiles(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	if _, err := e.svc.CreatePartial(ctx, client, user, a.ID, []string{"files", "everything"}); !field(err, "parts") {
		t.Errorf("an unknown part: %v", err)
	}
	b, err := e.svc.CreatePartial(ctx, client, user, a.ID, []string{"mail", "databases", "mail"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, b.JobID)
	if !slices.Contains(e.fake.Calls(), "BackupCreate alice (0 databases, files false, mail true)") {
		t.Errorf("calls %v", e.fake.Calls())
	}
	o, _ := e.svc.Overview(ctx, user, a.ID)
	if got := strings.Join(o.Backups[0].Parts, ","); got != "databases,mail" {
		t.Errorf("parts %q", got)
	}
	full, err := e.svc.CreatePartial(ctx, client, user, a.ID, []string{"files", "mail", "databases"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, full.JobID)
	if bk, _ := e.db.BackupByID(ctx, full.ID); bk.Parts != "" {
		t.Errorf("all three is a full backup: %q", bk.Parts)
	}

	l, err := e.svc.Browse(ctx, user, full.ID, "public_html")
	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "index.html" || l.Databases[0] != "alice_shop" || len(l.Parts) != 3 {
		t.Fatalf("browse: %+v %v", l, err)
	}
	_, bob := e.account(t, "bob")
	if _, err := e.svc.Browse(ctx, bob, full.ID, ""); err == nil {
		t.Error("bob browses alice's backup")
	}
	if _, err := e.svc.RestoreFiles(ctx, client, user, full.ID, backups.RestoreFilesInput{}); !field(err, "paths") {
		t.Errorf("nothing chosen: %v", err)
	}
	if _, err := e.svc.RestoreFiles(ctx, client, user, full.ID, backups.RestoreFilesInput{Paths: []string{"../etc"}}); !field(err, "paths") {
		t.Errorf("a path out of the home: %v", err)
	}
	if _, err := e.svc.RestoreFiles(ctx, client, user, full.ID, backups.RestoreFilesInput{Databases: []string{"alice_shop"}}); !field(err, "databases") {
		t.Errorf("a database the account no longer has: %v", err)
	}
	jobID, err := e.svc.RestoreFiles(ctx, client, user, full.ID, backups.RestoreFilesInput{Paths: []string{"/public_html/index.html/"}})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if !slices.ContainsFunc(e.fake.Calls(), func(c string) bool {
		return strings.HasPrefix(c, "BackupRestoreHome alice ") && strings.HasSuffix(c, "paths=public_html/index.html overwrite=false")
	}) {
		t.Errorf("calls %v", e.fake.Calls())
	}
	if j, _ := e.db.BackupByID(ctx, full.ID); j.Status != store.BackupOK {
		t.Errorf("backup %+v", j)
	}
}
