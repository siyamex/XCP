package dbupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type rep struct{ pct int }

func (r *rep) Progress(p int)      { r.pct = p }
func (r *rep) Logf(string, ...any) {}

type env struct {
	db    *store.DB
	q     *jobs.Queue
	fake  *agentrpc.Fake
	svc   *Service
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
	q := jobs.NewQueue(db)
	f := agentrpc.NewFake()
	return &env{
		db: db, q: q, fake: f, svc: NewService(db, audit.NewRecorder(db), q, f),
		admin: &auth.Principal{Login: &store.Login{ID: "A", Role: store.RoleAdmin}, Session: &store.Session{}},
		user:  &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "acc"}, Session: &store.Session{}},
	}
}

func (e *env) audits(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = ?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPlanAndAdminOnly(t *testing.T) {
	e := newEnv(t)
	e.fake.SetMariaDBUpgrade("10.11.8", "10.11.14")
	p, err := e.svc.Plan(ctx, e.admin)
	if err != nil || p.Installed != "10.11.8" || p.Candidate != "10.11.14" || !p.Available || !p.Ready || p.Last != nil || p.Running {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := e.svc.Plan(ctx, e.user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer reads the plan: %v", err)
	}
	if _, err := e.svc.Start(ctx, client, e.user, ConfirmWord); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer starts: %v", err)
	}
	if _, err := e.svc.Plan(ctx, nil); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
}

func TestStartNeedsConfirmationAndRunsOnce(t *testing.T) {
	e := newEnv(t)
	e.fake.SetMariaDBUpgrade("10.11.8", "10.11.14")
	for _, bad := range []string{"", "yes", "UPGRADE", "upgrade "} {
		var ve *validate.Error
		if _, err := e.svc.Start(ctx, client, e.admin, bad); !errors.As(err, &ve) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if e.audits(t, "mariadb.upgrade.start") != 0 {
		t.Error("a refused start left traces")
	}
	id, err := e.svc.Start(ctx, client, e.admin, ConfirmWord)
	if err != nil || id == "" {
		t.Fatalf("%q %v", id, err)
	}
	var c *apperr.Conflict
	if _, err := e.svc.Start(ctx, client, e.admin, ConfirmWord); !errors.As(err, &c) || c.Code != "running" {
		t.Errorf("a second start while one is queued: %v", err)
	}
	if e.audits(t, "mariadb.upgrade.start") != 1 {
		t.Error("start is not audited once")
	}
	p, _ := e.svc.Plan(ctx, e.admin)
	if !p.Running || p.Last == nil || p.Last.JobID != id {
		t.Errorf("the plan does not show the running job: %+v", p)
	}
}

func TestJobDumpsThenUpgrades(t *testing.T) {
	e := newEnv(t)
	e.fake.SetMariaDBUpgrade("10.11.8", "10.11.14")
	r := &rep{}
	res, err := e.svc.job(ctx, &jobs.Job{ID: "J1", CreatedBy: "A"}, r)
	if err != nil || r.pct != 100 {
		t.Fatalf("%v %d", err, r.pct)
	}
	m := res.(map[string]any)
	if m["from"] != "10.11.8" || m["to"] != "10.11.14" || m["packages_upgraded"] != true || m["backup"] == "" {
		t.Errorf("%v", m)
	}
	calls := e.fake.Calls()
	var order []string
	for _, c := range calls {
		if len(c) > 12 && c[:12] == "MySQLUpgrade" {
			order = append(order, c)
		}
	}
	if len(order) != 2 || order[0] != "MySQLUpgradeBackup" || order[1][:15] != "MySQLUpgradeRun" {
		t.Errorf("the dump comes first, then the upgrade: %v", order)
	}
	if e.audits(t, "mariadb.upgrade.end") != 1 {
		t.Error("the end is not audited")
	}
	p, _ := e.svc.Plan(ctx, e.admin)
	if p.Installed != "10.11.14" || p.Available || len(p.Dumps) != 1 {
		t.Errorf("after: %+v", p)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Errorf("the result is not JSON: %v", err)
	}
}

func TestNothingToUpgradeStillRunsTheSystemTables(t *testing.T) {
	e := newEnv(t)
	e.fake.SetMariaDBUpgrade("10.11.8", "10.11.8")
	res, err := e.svc.job(ctx, &jobs.Job{ID: "J2", CreatedBy: "A"}, &rep{})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["packages_upgraded"] != false || m["from"] != m["to"] {
		t.Errorf("%v", m)
	}
}
