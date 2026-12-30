// Package phpversions installs and removes PHP versions from the panel (ADR-0248): what is installed, what can be, how long each gets
// security fixes, and who uses it. The work itself is the agent's.
package phpversions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/advisor"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// The jobs' kinds; one runs at a time.
const (
	InstallJob = "php.install"
	RemoveJob  = "php.remove"
	lockKey    = "php-packages"
)

// Defaults is the server's default PHP version setting ("" = the newest installed one) and how to fix it.
type Defaults interface {
	PHPDefaults(ctx context.Context) (version string, uploadMB int)
	PinPHPDefault(ctx context.Context, version string) error
}

// Service lists, installs and removes PHP versions.
type Service struct {
	db       *store.DB
	audit    *audit.Recorder
	jobs     *jobs.Queue
	agent    agentrpc.Client
	defaults Defaults
	now      func() time.Time
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, a agentrpc.Client, d Defaults) *Service {
	return &Service{db: db, audit: rec, jobs: q, agent: a, defaults: d, now: time.Now}
}

// Version is one PHP version.
type Version struct {
	Version   string `json:"version"`
	Installed bool   `json:"installed"`
	Default   bool   `json:"default"`
	Support   string `json:"support"`  // ok, ending, ended or unknown
	Accounts  int    `json:"accounts"` // accounts that chose it
	Domains   int    `json:"domains"`  // domains that chose it
}

// Run is the last install or removal.
type Run struct {
	JobID   string `json:"job_id"`
	Action  string `json:"action"` // install or remove
	Version string `json:"version"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// Overview is what the page shows.
type Overview struct {
	Items       []Version `json:"items"`
	Installable bool      `json:"installable"` // false: this system's versions are not managed by the panel
	Running     bool      `json:"running"`
	Last        *Run      `json:"last,omitempty"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func less(a, b string) int { // versions are "X.Y" with single digits
	if a < b {
		return -1
	}
	return 1
}

type payload struct {
	Version string `json:"version"`
}

// Overview reads the versions.
func (s *Service) Overview(ctx context.Context, p *auth.Principal) (*Overview, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	r, err := s.agent.PHPVersions(ctx, &agentv1.PHPVersionsRequest{})
	if err != nil {
		return nil, err
	}
	installed := r.GetVersions()
	def, _ := s.defaults.PHPDefaults(ctx)
	if def == "" && len(installed) > 0 {
		def = installed[len(installed)-1]
	}
	all := slices.Concat(installed, r.GetInstallable())
	slices.SortFunc(all, less)
	out := &Overview{Items: []Version{}, Installable: len(r.GetInstallable()) > 0}
	for _, v := range slices.Compact(all) {
		x := Version{Version: v, Installed: slices.Contains(installed, v), Default: v == def, Support: advisor.PHPSupport(v, s.now())}
		if err := s.db.R.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM accounts WHERE php_version = ?1), (SELECT COUNT(*) FROM domain_php WHERE version = ?1)`, v).Scan(&x.Accounts, &x.Domains); err != nil {
			return nil, err
		}
		out.Items = append(out.Items, x)
	}
	for kind, action := range map[string]string{InstallJob: "install", RemoveJob: "remove"} {
		js, err := s.jobs.List(ctx, jobs.ListFilter{Kind: kind, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(js) == 0 || out.Last != nil && js[0].ID < out.Last.JobID { // job ids sort by time
			continue
		}
		var in payload
		_ = json.Unmarshal(js[0].Payload, &in)
		out.Last = &Run{JobID: js[0].ID, Action: action, Version: in.Version, Status: string(js[0].Status), Error: js[0].Error}
	}
	out.Running = out.Last != nil && (out.Last.Status == string(jobs.StatusQueued) || out.Last.Status == string(jobs.StatusRunning))
	return out, nil
}

func (s *Service) start(ctx context.Context, c auth.Client, p *auth.Principal, kind, version string, check func(*Overview, Version) error) (string, error) {
	o, err := s.Overview(ctx, p)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(o.Items, func(v Version) bool { return v.Version == version })
	if i < 0 {
		return "", &validate.Error{Field: "version", Code: validate.CodeFormat, Message: "no such PHP version"}
	}
	if !o.Installable {
		return "", apperr.NewConflict("not_supported", "PHP versions are not managed from the panel on this system")
	}
	if o.Running {
		return "", apperr.NewConflict("running", "PHP is already being installed or removed")
	}
	if err := check(o, o.Items[i]); err != nil {
		return "", err
	}
	var id string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = s.jobs.EnqueueTx(ctx, tx, kind, payload{version}, jobs.EnqueueOptions{CreatedBy: p.Login.ID, LockKey: lockKey, MaxAttempts: 1, Unique: true})
		if errors.Is(err, jobs.ErrDuplicate) {
			return apperr.NewConflict("running", "PHP is already being installed or removed")
		}
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: kind, Result: audit.ResultOK, TargetType: "server", TargetID: "php" + version,
			Details: map[string]any{"version": version}, ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
		})
	})
	return id, err
}

// Install queues the installation of a version. Sites on the server's default stay on the version they have.
func (s *Service) Install(ctx context.Context, c auth.Client, p *auth.Principal, version string) (string, error) {
	return s.start(ctx, c, p, InstallJob, version, func(_ *Overview, v Version) error {
		if v.Installed {
			return apperr.NewConflict("installed", "PHP "+version+" is already installed")
		}
		return nil
	})
}

// Remove queues the removal of a version no account or domain chose and that is not the default.
func (s *Service) Remove(ctx context.Context, c auth.Client, p *auth.Principal, version string) (string, error) {
	return s.start(ctx, c, p, RemoveJob, version, func(_ *Overview, v Version) error { return removable(v) })
}

func removable(v Version) error {
	switch {
	case !v.Installed:
		return apperr.NewConflict("not_installed", "PHP "+v.Version+" is not installed")
	case v.Default:
		return apperr.NewConflict("default", "PHP "+v.Version+" is the server's default: make another version the default first")
	case v.Accounts+v.Domains > 0:
		return apperr.NewConflict("in_use", "accounts or domains use PHP "+v.Version+": change them to another version first")
	}
	return nil
}

// RegisterJobs registers the two jobs.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(InstallJob, 1, s.install)
	w.Register(RemoveJob, 1, s.remove)
}

func (s *Service) install(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var in payload
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return nil, err
	}
	// "The newest installed" is about to mean another version: hold the default at today's.
	if def, _ := s.defaults.PHPDefaults(ctx); def == "" {
		v, err := s.agent.PHPVersions(ctx, &agentv1.PHPVersionsRequest{})
		if err != nil {
			return nil, err
		}
		if n := len(v.GetVersions()); n > 0 {
			if err := s.defaults.PinPHPDefault(ctx, v.GetVersions()[n-1]); err != nil {
				return nil, err
			}
			r.Logf("the server's default stays PHP %s", v.GetVersions()[n-1])
		}
	}
	r.Progress(10)
	r.Logf("installing PHP %s", in.Version)
	res, err := s.agent.PHPInstall(ctx, &agentv1.PHPInstallRequest{Version: in.Version})
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": res.GetOutput()}, nil
}

func (s *Service) remove(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var in payload
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return nil, err
	}
	r.Logf("removing PHP %s", in.Version)
	res, err := s.agent.PHPRemove(ctx, &agentv1.PHPRemoveRequest{Version: in.Version})
	if err != nil {
		return nil, err
	}
	return map[string]any{"output": res.GetOutput()}, nil
}
