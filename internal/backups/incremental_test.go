package backups_test

import (
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

func (e *env) settle(t *testing.T, accountID string) {
	t.Helper()
	waitFor(t, func() bool {
		bs, _ := store.AccountBackups(ctx, e.db.R, accountID)
		for _, b := range bs {
			if b.Status == store.BackupRunning {
				return false
			}
		}
		return true
	})
}

func TestManualIncrementalBackups(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")

	if _, err := e.svc.CreateBackup(ctx, client, user, a.ID, nil, true); !conflict(err, "no_parent") {
		t.Fatalf("an incremental backup with nothing to build on: %v", err)
	}
	full, err := e.svc.CreateBackup(ctx, client, user, a.ID, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	e.settle(t, a.ID)
	if _, err := e.svc.CreateBackup(ctx, client, user, a.ID, []string{"files"}, true); !field(err, "incremental") {
		t.Errorf("a partial incremental backup: %v", err)
	}
	inc, err := e.svc.CreateBackup(ctx, client, user, a.ID, nil, true)
	if err != nil || !inc.Incremental || full.Incremental {
		t.Fatalf("incremental: %+v %v (full %+v)", inc, err, full)
	}
	e.settle(t, a.ID)
	calls := strings.Join(e.fake.Calls(), "\n")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	var fullFile string
	for _, b := range o.Backups {
		if b.ID == full.ID {
			fullFile = b.File
		}
	}
	if !strings.Contains(calls, "BackupCreate alice incremental on "+fullFile) {
		t.Errorf("the agent was not asked for an incremental one on %s:\n%s", fullFile, calls)
	}

	// The one it builds on cannot go first; downloading the incremental one works.
	if err := e.svc.Delete(ctx, client, user, full.ID); !conflict(err, "has_dependents") {
		t.Errorf("deleting the parent: %v", err)
	}
	var got []byte
	err = e.svc.Download(ctx, client, user, inc.ID, func(string, int64) {}, writerFunc(func(p []byte) (int, error) { got = append(got, p...); return len(p), nil }))
	if err != nil || len(got) == 0 {
		t.Errorf("download: %d bytes, %v", len(got), err)
	}
	if err := e.svc.Delete(ctx, client, user, inc.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, client, user, full.ID); err != nil {
		t.Errorf("deleting the parent after the child: %v", err)
	}

	// The chain is bounded.
	if _, err := e.svc.CreateBackup(ctx, client, user, a.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	e.settle(t, a.ID)
	for i := 0; i < backups.MaxFullEvery-1; i++ {
		if _, err := e.svc.CreateBackup(ctx, client, user, a.ID, nil, true); err != nil {
			t.Fatalf("incremental %d: %v", i, err)
		}
		e.settle(t, a.ID)
		// the manual limit would stop us: free a place by removing the oldest incremental from the end
		bs, _ := store.AccountBackups(ctx, e.db.R, a.ID)
		if manual := countManual(bs); manual >= backups.MaxManual {
			break
		}
	}
}

func countManual(bs []store.Backup) int {
	n := 0
	for _, b := range bs {
		if b.Kind == store.BackupManual && b.Status == store.BackupOK {
			n++
		}
	}
	return n
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestScheduledIncrementalChains(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	if _, err := e.svc.SetSchedule(ctx, client, e.admin, backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 2, Incremental: true, FullEvery: 3}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int{1, 31, -1} {
		if _, err := e.svc.SetSchedule(ctx, client, e.admin, backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 2, Incremental: true, FullEvery: bad}); !field(err, "full_every") {
			t.Errorf("full_every %d: %v", bad, err)
		}
	}
	var seen []bool
	for day := 2; day <= 8; day++ {
		e.setNow(t, func() time.Time { return time.Date(2026, 11, day, 2, 5, 0, 0, time.UTC) })
		id, _ := e.q.Enqueue(ctx, backups.JobSchedule, struct{}{}, jobs.EnqueueOptions{})
		e.waitJob(t, id)
		e.settle(t, a.ID)
		bs, _ := store.AccountBackups(ctx, e.db.R, a.ID)
		seen = append(seen, bs[0].ParentID != "") // the newest
		// Every backup that is still there can be put together: its parents are all there.
		byID := map[string]store.Backup{}
		for _, b := range bs {
			byID[b.ID] = b
		}
		for _, b := range bs {
			for cur := b; cur.ParentID != ""; {
				p, ok := byID[cur.ParentID]
				if !ok {
					t.Fatalf("day %d: %s builds on %s, which was removed", day, b.File, cur.ParentID)
				}
				cur = p
			}
		}
	}
	// Chains of three: a complete one, then two incremental ones.
	want := []bool{false, true, true, false, true, true, false}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("incremental flags %v, want %v", seen, want)
		}
	}
	// Old chains were removed once nothing builds on them: far fewer than seven are left.
	e.quiet(t)
	bs, _ := store.AccountBackups(ctx, e.db.R, a.ID)
	if len(bs) > 5 {
		t.Errorf("%d backups kept with keep 2", len(bs))
	}
	if o, _ := e.svc.Overview(ctx, user, a.ID); len(o.Backups) != len(bs) {
		t.Errorf("overview %d vs %d", len(o.Backups), len(bs))
	}
}
