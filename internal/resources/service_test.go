package resources_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/resources"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var ctx = context.Background()

type env struct {
	svc          *resources.Service
	db           *store.DB
	fake         *agentrpc.Fake
	now          time.Time
	admin        *auth.Principal
	alice, carol *auth.Principal
	nostats      *auth.Principal
}

func principal(id, role, account string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: "L" + id, Role: role, AccountID: account}, Session: &store.Session{}}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, feature string }{{"FS", resources.FeatureStats}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.feature}}, true); err != nil {
				return err
			}
			lim := []byte(`{"cpu_percent":50,"memory_mb":512,"processes":100,"io_mbps":20}`)
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: lim}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFS"}, {"carol", "PFS"}, {"dave", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := agentrpc.NewFake()
	e := &env{
		db: db, fake: fake, now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
		admin: principal("A", store.RoleAdmin, ""), alice: principal("alice", store.RoleUser, "alice"),
		carol: principal("carol", store.RoleUser, "carol"), nostats: principal("dave", store.RoleUser, "dave"),
	}
	e.svc = resources.NewService(db, plans.NewService(db, audit.NewRecorder(db)), fake)
	e.svc.Now = func() time.Time { return e.now }
	return e
}

func acct(user string, cpuSec, thrSec, mem, memHits, oom, pids, pidHits, read, write int64) *agentv1.AccountResources {
	return &agentv1.AccountResources{
		Username: user, CpuUsec: cpuSec * 1_000_000, ThrottledUsec: thrSec * 1_000_000, MemBytes: mem, MemHits: memHits, OomKills: oom,
		Pids: pids, PidHits: pidHits, ReadBytes: read, WriteBytes: write, MemLimitBytes: -1, PidLimit: -1, CpuQuotaMicros: -1,
	}
}

func (e *env) sample(t *testing.T, after time.Duration, a ...*agentv1.AccountResources) int {
	t.Helper()
	e.now = e.now.Add(after)
	e.fake.SetResources(a...)
	n, err := e.svc.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestSamplesBecomeUsage(t *testing.T) {
	e := newEnv(t)
	// The first sample has nothing to compare with: it stores what is now, and no rate.
	if n := e.sample(t, 0, acct("alice", 100, 0, 200<<20, 0, 0, 10, 0, 1000, 2000), acct("ghost", 1, 0, 1, 0, 0, 1, 0, 0, 0)); n != 1 {
		t.Fatalf("stored %d: an unknown user is skipped", n)
	}
	sr, err := e.svc.Account(ctx, e.alice, "alice", "day")
	if err != nil || len(sr.Points) != 1 || sr.Points[0].CPUPercent != -1 || sr.Points[0].MemBytes != 200<<20 || sr.Points[0].Pids != 10 {
		t.Fatalf("%+v %v", sr, err)
	}

	// Five minutes later it used 150 s of CPU (half a core), was held back 30 s, read 300 MB and wrote 150 MB.
	e.sample(t, 5*time.Minute, acct("alice", 250, 30, 300<<20, 2, 1, 40, 3, 1000+300_000_000, 2000+150_000_000))
	sr, err = e.svc.Account(ctx, e.alice, "alice", "day")
	if err != nil || len(sr.Points) != 2 {
		t.Fatalf("%+v %v", sr, err)
	}
	p := sr.Points[1]
	if !near(p.CPUPercent, 50) || !near(p.ThrottledPercent, 10) || p.MemBytes != 300<<20 || p.Pids != 40 || p.Hits != 6 || p.OOMKills != 1 ||
		!near(p.ReadBPS, 1_000_000) || !near(p.WriteBPS, 500_000) {
		t.Errorf("point: %+v", p)
	}
	if !sr.Measured.CPU || !sr.Measured.Memory || !sr.Measured.Pids || !sr.Measured.IO || !sr.Measured.Throttle {
		t.Errorf("measured: %+v", sr.Measured)
	}
	if sr.Limits.CPUPercent == nil || *sr.Limits.CPUPercent != 50 || *sr.Limits.MemoryMB != 512 || *sr.Limits.Processes != 100 || *sr.Limits.IOMBps != 20 {
		t.Errorf("limits: %+v", sr.Limits)
	}
	if !near(sr.Totals.CPUSeconds, 150) || sr.Totals.MemPeakBytes != 300<<20 || sr.Totals.PidsPeak != 40 || sr.Totals.Hits != 6 || sr.Totals.ReadBytes != 300_000_000 {
		t.Errorf("totals: %+v", sr.Totals)
	}

	// A counter that fell was reset (the slice was made again): what it shows is what it gained.
	e.sample(t, 5*time.Minute, acct("alice", 60, 0, 10<<20, 0, 0, 5, 0, 500, 500))
	sr, _ = e.svc.Account(ctx, e.alice, "alice", "day")
	if p := sr.Points[2]; !near(p.CPUPercent, 20) || p.Hits != 0 {
		t.Errorf("after a reset: %+v", p)
	}

	// A long gap (the panel was down) is not an interval: there is no rate for it.
	e.sample(t, 3*time.Hour, acct("alice", 10_000, 0, 10<<20, 0, 0, 5, 0, 500, 500))
	sr, _ = e.svc.Account(ctx, e.alice, "alice", "day")
	if p := sr.Points[3]; p.CPUPercent != -1 {
		t.Errorf("after a gap: %+v", p)
	}
	// Someone else's figures are not here.
	if sr, err = e.svc.Account(ctx, e.carol, "carol", "day"); err != nil || len(sr.Points) != 0 || sr.Measured.CPU {
		t.Errorf("carol: %+v %v", sr, err)
	}
}

func TestANewSliceCountsFromZero(t *testing.T) {
	e := newEnv(t)
	e.sample(t, 0, acct("carol", 5, 0, 1, 0, 0, 1, 0, 0, 0))
	// alice had nothing running at the first sample, so no slice; one made since has used what it shows.
	e.sample(t, 5*time.Minute, acct("carol", 5, 0, 1, 0, 0, 1, 0, 0, 0), acct("alice", 30, 0, 1, 0, 0, 1, 0, 0, 0))
	sr, _ := e.svc.Account(ctx, e.alice, "alice", "day")
	if len(sr.Points) != 1 || !near(sr.Points[0].CPUPercent, 10) {
		t.Errorf("%+v", sr.Points)
	}
}

func TestUnmeasuredCountersAndUnavailableHosts(t *testing.T) {
	e := newEnv(t)
	cpuOnly := &agentv1.AccountResources{Username: "alice", CpuUsec: 5_000_000, ThrottledUsec: -1, MemBytes: -1, MemHits: -1, OomKills: -1, Pids: -1, PidHits: -1, ReadBytes: -1, WriteBytes: -1}
	e.sample(t, 0, cpuOnly)
	cpuOnly = &agentv1.AccountResources{Username: "alice", CpuUsec: 65_000_000, ThrottledUsec: -1, MemBytes: -1, MemHits: -1, OomKills: -1, Pids: -1, PidHits: -1, ReadBytes: -1, WriteBytes: -1}
	e.sample(t, 5*time.Minute, cpuOnly)
	sr, _ := e.svc.Account(ctx, e.alice, "alice", "hour")
	p := sr.Points[1]
	if !near(p.CPUPercent, 20) || p.MemBytes != -1 || p.Pids != -1 || p.ReadBPS != -1 || p.WriteBPS != -1 || p.Hits != 0 {
		t.Errorf("point: %+v", p)
	}
	if !sr.Measured.CPU || sr.Measured.Memory || sr.Measured.Pids || sr.Measured.IO || sr.Measured.Throttle {
		t.Errorf("measured: %+v", sr.Measured)
	}

	// A host with no cgroups to read stores nothing and is not an error.
	e.fake.SetResourcesUnavailable(true)
	if n, err := e.svc.Sample(ctx); err != nil || n != 0 {
		t.Errorf("%d %v", n, err)
	}
}

func TestWeekIsInHalfHours(t *testing.T) {
	e := newEnv(t)
	e.now = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	e.sample(t, 0, acct("alice", 0, 0, 100, 0, 0, 1, 0, 0, 0))
	// Six samples in one half hour, then six in the next.
	var cpu int64
	for i := range 12 {
		cpu += 60 // 60 s of CPU in 5 minutes: 20 %
		if i >= 6 {
			cpu += 60 // 40 % in the second half hour
		}
		e.sample(t, 5*time.Minute, acct("alice", cpu, 0, int64(100*(i+1)), 0, 0, int64(i+1), 0, 0, 0))
	}
	day, _ := e.svc.Account(ctx, e.alice, "alice", "day")
	week, err := e.svc.Account(ctx, e.alice, "alice", "week")
	if err != nil || len(day.Points) != 13 || len(week.Points) > 4 || week.IntervalSeconds != 1800 {
		t.Fatalf("day %d, week %d %v", len(day.Points), len(week.Points), err)
	}
	var cpuSeconds float64
	for _, p := range week.Points {
		if p.CPUPercent > 0 {
			cpuSeconds += p.CPUPercent / 100 * 1800
		}
	}
	if !near(week.Totals.CPUSeconds, day.Totals.CPUSeconds) || week.Totals.MemPeakBytes != 1200 || week.Totals.PidsPeak != 12 {
		t.Errorf("week %+v, day %+v", week.Totals, day.Totals)
	}
	_ = cpuSeconds
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	e.sample(t, 0, acct("alice", 1, 0, 1, 0, 0, 1, 0, 0, 0))
	if _, err := e.svc.Account(ctx, e.alice, "alice", "day"); err != nil {
		t.Errorf("own: %v", err)
	}
	if _, err := e.svc.Account(ctx, e.admin, "alice", "day"); err != nil {
		t.Errorf("admin: %v", err)
	}
	if _, err := e.svc.Account(ctx, e.carol, "alice", "day"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	if _, err := e.svc.Account(ctx, e.nostats, "dave", "day"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	if _, err := e.svc.Account(ctx, nil, "alice", "day"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
	var ve *validate.Error
	if _, err := e.svc.Account(ctx, e.alice, "alice", "year"); !errors.As(err, &ve) {
		t.Errorf("a bad range: %v", err)
	}
	for _, p := range []*auth.Principal{e.alice, nil} {
		if _, err := e.svc.Server(ctx, p, 60); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("a customer's overview: %v", err)
		}
		if _, err := e.svc.SampleNow(ctx, p); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("a customer's sample: %v", err)
		}
	}
}

func TestServerOverview(t *testing.T) {
	e := newEnv(t)
	e.sample(t, 0, acct("alice", 0, 0, 100, 0, 0, 5, 0, 0, 0), acct("carol", 0, 0, 100, 0, 0, 5, 0, 0, 0))
	e.sample(t, 5*time.Minute, acct("alice", 30, 0, 400<<20, 1, 0, 9, 0, 1000, 0), acct("carol", 240, 120, 500<<20, 5, 2, 90, 4, 0, 5000))
	// An old sample is outside a short window.
	ov, err := e.svc.Server(ctx, e.admin, 60)
	if err != nil || !ov.Available || len(ov.Rows) != 2 {
		t.Fatalf("%+v %v", ov, err)
	}
	c, a := ov.Rows[0], ov.Rows[1]
	if c.Username != "carol" || a.Username != "alice" {
		t.Fatalf("not the busiest first: %+v", ov.Rows)
	}
	if !near(c.CPUPercent, 80*300.0/(300+0)) && !near(c.CPUPercent, 80) {
		t.Errorf("carol's CPU %v", c.CPUPercent)
	}
	if !near(c.ThrottledPercent, 40) || c.MemPeakBytes != 500<<20 || c.PidsPeak != 90 || c.Hits != 11 || c.WriteBytes != 5000 || c.CPUPercentLimit == nil || *c.CPUPercentLimit != 50 || *c.MemoryMBLimit != 512 {
		t.Errorf("carol: %+v", c)
	}
	if !near(a.CPUPercent, 10) || a.Hits != 1 || a.ReadBytes != 1000 {
		t.Errorf("alice: %+v", a)
	}
	e.now = e.now.Add(2 * time.Hour)
	if ov, _ = e.svc.Server(ctx, e.admin, 60); len(ov.Rows) != 0 || ov.Available {
		t.Errorf("an hour later: %+v", ov)
	}
	if ov, _ = e.svc.Server(ctx, e.admin, 24*60); len(ov.Rows) != 2 {
		t.Errorf("a day: %+v", ov)
	}
	var ve *validate.Error
	for _, m := range []int{1, -5, 99999} {
		if _, err := e.svc.Server(ctx, e.admin, m); !errors.As(err, &ve) {
			t.Errorf("%d minutes: %v", m, err)
		}
	}
}

func TestOldSamplesAreRemoved(t *testing.T) {
	e := newEnv(t)
	e.sample(t, 0, acct("alice", 0, 0, 100, 0, 0, 1, 0, 0, 0))
	e.now = e.now.Add(15 * 24 * time.Hour)
	e.sample(t, 0, acct("alice", 0, 0, 100, 0, 0, 1, 0, 0, 0))
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_samples`).Scan(&n); err != nil || n != 1 {
		t.Errorf("samples left: %d %v", n, err)
	}
	// Removing the account removes its samples.
	if _, err := e.db.W.ExecContext(ctx, `DELETE FROM accounts WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_samples`).Scan(&n); err != nil || n != 0 {
		t.Errorf("an account's samples stayed: %d %v", n, err)
	}
}
