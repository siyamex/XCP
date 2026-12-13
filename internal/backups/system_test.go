package backups_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

func TestSystemBackups(t *testing.T) {
	e := newEnv(t)
	_, user := e.account(t, "alice")
	if _, err := e.svc.CreateSystem(ctx, client, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a user makes a system backup: %v", err)
	}
	b, err := e.svc.CreateSystem(ctx, client, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, b.JobID)
	list, err := e.svc.SystemBackups(ctx, e.admin)
	if err != nil || len(list) != 1 || list[0].Status != store.BackupOK || !strings.HasPrefix(list[0].File, "xcp-") || list[0].Files != 2 {
		t.Fatalf("after the job: %+v %v", list, err)
	}
	// The database copy went to the agent (the fake leaves it; the real one removes it).
	if fi, err := os.Stat(e.svc.SnapshotPath); err != nil || fi.Size() == 0 {
		t.Errorf("the snapshot: %v", err)
	}
	var buf strings.Builder
	if err := e.svc.DownloadSystem(ctx, client, e.admin, b.ID, func(string, int64) {}, &buf); err != nil || buf.String() != "system backup" {
		t.Errorf("download: %q %v", buf.String(), err)
	}
	if err := e.svc.DeleteSystem(ctx, client, e.admin, b.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.svc.SystemBackups(ctx, e.admin); len(list) != 0 {
		t.Errorf("after delete: %+v", list)
	}

	// The schedule makes one with the accounts' and keeps as many.
	if _, err := e.svc.SetSchedule(ctx, client, e.admin, backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 1}); err != nil {
		t.Fatal(err)
	}
	for day := range 2 {
		e.setNow(t, func() time.Time { return time.Date(2026, 11, 2+day, 2, 5, 0, 0, time.UTC) })
		id, _ := e.q.Enqueue(ctx, backups.JobSchedule, struct{}{}, jobs.EnqueueOptions{})
		e.waitJob(t, id)
		waitFor(t, func() bool {
			l, _ := e.svc.SystemBackups(ctx, e.admin)
			return len(l) > 0 && l[0].Status != store.BackupRunning
		})
	}
	waitFor(t, func() bool { l, _ := e.svc.SystemBackups(ctx, e.admin); return len(l) == 1 })
	if l, _ := e.svc.SystemBackups(ctx, e.admin); l[0].Kind != store.BackupScheduled {
		t.Errorf("scheduled: %+v", l)
	}
}

func TestBackupReport(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	b2, _ := e.account(t, "bob")
	if _, err := e.svc.Report(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a user reads the report: %v", err)
	}
	b, err := e.svc.Create(ctx, client, user, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, b.JobID)
	if _, err := e.svc.SetSchedule(ctx, client, e.admin, backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 3}); err != nil {
		t.Fatal(err)
	}
	// Ten days later, alice's backup is too old and bob never had one.
	e.setNow(t, func() time.Time { return time.Now().Add(10 * 24 * time.Hour) })
	r, err := e.svc.Report(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	if r.StaleAge != "2 days" || len(r.Accounts) != 2 || r.Problems != 2 || r.OK != 0 {
		t.Fatalf("report: %+v", r)
	}
	for _, x := range r.Accounts {
		if !x.Stale {
			t.Errorf("%s not stale", x.Username)
		}
		if x.AccountID == a.ID && (x.LastOK == nil || x.LastOKSize == 0) {
			t.Errorf("alice's last backup: %+v", x)
		}
		if x.AccountID == b2.ID && x.LastOK != nil {
			t.Errorf("bob: %+v", x)
		}
	}
	// Now: alice is fine, bob (just made) too; a failed backup of bob shows first.
	e.setNow(t, time.Now)
	e.fake.FailBackups("disk full")
	x, _ := e.svc.Create(ctx, client, e.admin, b2.ID)
	waitFor(t, func() bool { bk, _ := e.db.BackupByID(ctx, x.ID); return bk.Status == store.BackupFailed })
	e.fake.FailBackups("")
	r, _ = e.svc.Report(ctx, e.admin)
	if r.Accounts[0].AccountID != b2.ID || r.Accounts[0].Failures7d != 1 || !strings.Contains(r.Accounts[0].FailedDetail, "disk full") || r.Problems != 1 || r.OK != 1 {
		t.Errorf("after a failure: %+v", r)
	}
}
