// Package dbupgrade is the MariaDB upgrade wizard (ADM-DB-05, ADR-0114): the admin sees the version and what the
// server's package sources offer, and starts an upgrade that first dumps everything to a checked file, then upgrades the
// MariaDB packages and runs mariadb-upgrade. The panel does not change the package sources, so it goes as far as they offer.
package dbupgrade

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Job is the upgrade job's kind; ConfirmWord is what the admin types to start one.
const (
	Job         = "mariadb.upgrade"
	ConfirmWord = "upgrade"
	lockKey     = "mariadb-upgrade"
)

// Service plans and starts upgrades.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	jobs  *jobs.Queue
	agent agentrpc.Client
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, a agentrpc.Client) *Service {
	return &Service{db: db, audit: rec, jobs: q, agent: a}
}

// Dump is a dump made before an upgrade.
type Dump struct {
	Name      string    `json:"name"`
	Bytes     int64     `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
}

// Run is the last upgrade job.
type Run struct {
	JobID      string     `json:"job_id"`
	Status     string     `json:"status"`
	Progress   int        `json:"progress"`
	Error      string     `json:"error,omitempty"`
	Result     any        `json:"result,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Plan is what the wizard shows.
type Plan struct {
	Installed string `json:"installed"`
	Candidate string `json:"candidate"`
	Available bool   `json:"available"`
	DataMB    int64  `json:"data_mb"`
	FreeMB    int64  `json:"free_mb"`
	// Ready is false when there is not room for the dump; Reason says why.
	Ready     bool   `json:"ready"`
	Reason    string `json:"reason,omitempty"`
	BackupDir string `json:"backup_dir"`
	Dumps     []Dump `json:"dumps"`
	Last      *Run   `json:"last,omitempty"`
	Running   bool   `json:"running"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "mariadb", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Plan reads the state of MariaDB and the last upgrade.
func (s *Service) Plan(ctx context.Context, p *auth.Principal) (*Plan, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	r, err := s.agent.MySQLUpgradePlan(ctx, &agentv1.MySQLUpgradePlanRequest{})
	if err != nil {
		return nil, err
	}
	out := &Plan{Installed: r.GetInstalled(), Candidate: r.GetCandidate(), Available: r.GetAvailable(), DataMB: r.GetDataMb(), FreeMB: r.GetFreeMb(), BackupDir: r.GetBackupDir(), Dumps: []Dump{}}
	for _, d := range r.GetDumps() {
		out.Dumps = append(out.Dumps, Dump{Name: d.GetName(), Bytes: d.GetBytes(), CreatedAt: time.Unix(d.GetCreatedUnix(), 0).UTC()})
	}
	out.Ready = out.FreeMB >= out.DataMB+256
	if !out.Ready {
		out.Reason = "there is not enough free space for a dump of the data"
	}
	js, err := s.jobs.List(ctx, jobs.ListFilter{Kind: Job, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(js) > 0 {
		j := js[0]
		run := &Run{JobID: j.ID, Status: string(j.Status), Progress: j.Progress, Error: j.Error, CreatedAt: j.CreatedAt, FinishedAt: j.FinishedAt}
		if len(j.Result) > 0 {
			run.Result = j.Result
		}
		out.Last = run
		out.Running = j.Status == jobs.StatusQueued || j.Status == jobs.StatusRunning
	}
	return out, nil
}

// Start queues an upgrade. confirm must be ConfirmWord.
func (s *Service) Start(ctx context.Context, c auth.Client, p *auth.Principal, confirm string) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	if confirm != ConfirmWord {
		return "", &validate.Error{Field: "confirm", Code: validate.CodeFormat, Message: "type " + ConfirmWord + " to confirm"}
	}
	plan, err := s.Plan(ctx, p)
	if err != nil {
		return "", err
	}
	if plan.Running {
		return "", apperr.NewConflict("running", "an upgrade is already running")
	}
	if !plan.Ready {
		return "", apperr.NewConflict("no_space", plan.Reason)
	}
	var id string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = s.jobs.EnqueueTx(ctx, tx, Job, map[string]string{"actor": p.Login.ID}, jobs.EnqueueOptions{
			CreatedBy: p.Login.ID, LockKey: lockKey, MaxAttempts: 1, Unique: true,
		})
		if errors.Is(err, jobs.ErrDuplicate) {
			return apperr.NewConflict("running", "an upgrade is already running")
		}
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "mariadb.upgrade.start", id, map[string]any{"from": plan.Installed, "candidate": plan.Candidate}))
	})
	return id, err
}

// RegisterJobs registers the upgrade job.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(Job, 1, s.job) }

func (s *Service) job(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	finish := func(res string, details map[string]any) {
		e := audit.Event{Action: "mariadb.upgrade.end", Result: res, TargetType: "mariadb", TargetID: j.ID, Details: details, ActorID: j.CreatedBy, Role: store.RoleAdmin}
		_ = s.audit.Record(context.WithoutCancel(ctx), e)
	}
	r.Progress(5)
	r.Logf("dumping everything before the upgrade")
	b, err := s.agent.MySQLUpgradeBackup(ctx, &agentv1.MySQLUpgradeBackupRequest{})
	if err != nil {
		finish(audit.ResultError, map[string]any{"step": "backup", "error": err.Error()})
		return nil, err
	}
	r.Progress(40)
	r.Logf("dump %s (%d bytes) is checked; upgrading", b.GetName(), b.GetBytes())
	u, err := s.agent.MySQLUpgradeRun(ctx, &agentv1.MySQLUpgradeRunRequest{BackupName: b.GetName()})
	if err != nil {
		finish(audit.ResultError, map[string]any{"step": "upgrade", "backup": b.GetName(), "error": err.Error()})
		return map[string]any{"backup": b.GetName(), "backup_bytes": b.GetBytes()}, err
	}
	r.Progress(100)
	res := map[string]any{"backup": b.GetName(), "backup_bytes": b.GetBytes(), "from": u.GetFrom(), "to": u.GetTo(), "packages_upgraded": u.GetPackagesUpgraded(), "output": u.GetOutput()}
	finish(audit.ResultOK, map[string]any{"from": u.GetFrom(), "to": u.GetTo(), "packages_upgraded": u.GetPackagesUpgraded(), "backup": b.GetName()})
	return res, nil
}
