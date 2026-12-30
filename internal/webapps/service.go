// Package webapps is Node.js, Python and Ruby apps (USR-APP-03, 04, 05; ADR-0059, ADR-0194): an
// app takes over a domain of the account; a systemd unit runs it as the
// account on a loopback port that the domain's virtual host proxies to.
package webapps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureApps is the feature-list entry that allows apps.
const FeatureApps = "apps"

// FeatureContainers is the feature-list entry that allows container apps (ADR-0201).
const FeatureContainers = "containers"

// Jobs and bounds.
const (
	JobApply   = "apps.apply"
	JobInstall = "apps.install"
	MaxApps    = 10
)

// Sites queues the job that renders an account's virtual hosts.
type Sites interface {
	EnqueueSite(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error)
}

// Service is Node.js and Python apps.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	jobs  *jobs.Queue
	agent agentrpc.Client
	box   *secretbox.Box
	sites Sites
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box, sites Sites) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, box: box, sites: sites}
}

// RegisterJobs adds the job handlers.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobApply, 4, s.applyJob)
	w.Register(JobInstall, 2, s.installJob)
}

// App is an app as the panel shows it.
type App struct {
	ID        string            `json:"id"`
	DomainID  string            `json:"domain_id"`
	Domain    string            `json:"domain"`
	Kind      string            `json:"kind"`
	Mode      string            `json:"mode"`
	Root      string            `json:"root"`
	Entry     string            `json:"entry"`
	Port      int               `json:"port"`
	Env       map[string]string `json:"env"`
	Enabled   bool              `json:"enabled"`
	State     string            `json:"state"` // the unit's: active, inactive, failed...; "" unknown
	CreatedAt time.Time         `json:"created_at"`
	JobID     string            `json:"job_id,omitempty"`
}

// Domain is a domain an app can take.
type Domain struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Overview is the apps page.
type Overview struct {
	Apps     []App    `json:"apps"`
	Domains  []Domain `json:"domains"` // without an app yet
	Node     string   `json:"node"`    // runtime versions; "" not installed
	Python   string   `json:"python"`
	Ruby     string   `json:"ruby"`
	Podman   string   `json:"podman"`
	MaxApps  int      `json:"max_apps"`
	Settings string   `json:"settings"` // "ok", or why the states are missing
}

// Input creates or changes an app. Domain and kind are fixed once made.
type Input struct {
	DomainID string            `json:"domain_id"`
	Kind     string            `json:"kind"`
	Mode     string            `json:"mode"`
	Root     string            `json:"root"`
	Entry    string            `json:"entry"`
	Env      map[string]string `json:"env"`
}

func envAD(id string) []byte { return []byte("xcp web app env " + id) }

func event(c auth.Client, p *auth.Principal, action, accountID, id string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "web_app", TargetID: id, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		if !slices.Contains(features, FeatureApps) {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	return a, nil
}

func forChange(a *store.Account) error {
	if a.Status != store.AccountActive {
		return apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	return nil
}

func (s *Service) own(ctx context.Context, p *auth.Principal, id string) (*store.WebApp, *store.Account, error) {
	w, err := store.WebAppByID(ctx, s.db.R, id)
	if err != nil {
		return nil, nil, err
	}
	a, err := s.access(ctx, p, w.AccountID)
	return w, a, err
}

func (s *Service) env(w *store.WebApp) (map[string]string, error) {
	raw, err := s.box.Open(w.EnvEnc, envAD(w.ID))
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	return env, json.Unmarshal(raw, &env)
}

func (s *Service) sealEnv(id string, env map[string]string) ([]byte, error) {
	if env == nil {
		env = map[string]string{}
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return s.box.Seal(raw, envAD(id)), nil
}

func spec(w *store.WebApp, env map[string]string) *agentv1.AppSpec {
	return &agentv1.AppSpec{
		Id: w.ID, Kind: w.Kind, Mode: w.Mode, Root: w.Root, Entry: w.Entry,
		Port: uint32(w.Port), Env: env, Enabled: w.Enabled, //nolint:gosec // G115: 20000..29999 by schema
	}
}

func agentApp(w *store.WebApp, env map[string]string) agent.App {
	return agent.App{ID: w.ID, Kind: w.Kind, Mode: w.Mode, Root: w.Root, Entry: w.Entry, Port: w.Port, Env: env, Enabled: w.Enabled}
}

// check validates an app as the agent will, naming the field.
func check(w *store.WebApp, env map[string]string) error {
	err := agent.CheckApp(agentApp(w, env))
	if err == nil {
		return nil
	}
	msg := strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": ")
	field := "entry"
	switch {
	case strings.HasPrefix(msg, "folder"):
		field = "root"
	case strings.HasPrefix(msg, "environment"), strings.HasPrefix(msg, "at most"):
		field = "env"
	case strings.Contains(msg, "kind"):
		field = "kind"
	case strings.Contains(msg, "wsgi"), strings.Contains(msg, "mode"), strings.HasPrefix(msg, "container port"):
		field = "mode"
	}
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func (s *Service) view(w store.WebApp, domains map[string]string, states map[string]*agentv1.AppUnitState) App {
	env, err := s.env(&w)
	if err != nil {
		env = map[string]string{}
	}
	v := App{
		ID: w.ID, DomainID: w.DomainID, Domain: domains[w.DomainID], Kind: w.Kind, Mode: w.Mode, Root: w.Root, Entry: w.Entry,
		Port: w.Port, Env: env, Enabled: w.Enabled, CreatedAt: w.CreatedAt,
	}
	if st, ok := states[w.ID]; ok {
		v.State = st.GetActive()
	}
	return v
}

// Overview lists an account's apps with their state, the domains free for
// one, and the runtimes.
func (s *Service) Overview(ctx context.Context, p *auth.Principal, accountID string) (Overview, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Overview{}, err
	}
	apps, err := store.ListWebApps(ctx, s.db.R, a.ID)
	if err != nil {
		return Overview{}, err
	}
	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return Overview{}, err
	}
	names := map[string]string{}
	taken := map[string]bool{}
	for _, w := range apps {
		taken[w.DomainID] = true
	}
	o := Overview{Apps: []App{}, Domains: []Domain{}, MaxApps: MaxApps, Settings: "ok"}
	for _, d := range ds {
		names[d.ID] = d.Name
		if d.Kind != store.DomainAlias && !strings.HasPrefix(d.Name, "*.") && !taken[d.ID] {
			o.Domains = append(o.Domains, Domain{ID: d.ID, Name: d.Name})
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	idList := make([]string, 0, len(apps))
	for _, w := range apps {
		idList = append(idList, w.ID)
	}
	states := map[string]*agentv1.AppUnitState{}
	if len(idList) > 0 {
		if st, err := s.agent.AppStates(sctx, &agentv1.AppStatesRequest{Username: a.Username, Ids: idList}); err == nil {
			states = st.GetStates()
		} else {
			o.Settings = "the server did not say how the apps run: " + status.Convert(err).Message()
		}
	}
	if rt, err := s.agent.AppRuntimes(sctx, &agentv1.AppRuntimesRequest{}); err == nil {
		o.Node, o.Python, o.Ruby, o.Podman = rt.GetNode(), rt.GetPython(), rt.GetRuby(), rt.GetPodman()
	}
	for _, w := range apps {
		o.Apps = append(o.Apps, s.view(w, names, states))
	}
	return o, nil
}

func (s *Service) enqueueApply(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error) {
	return s.jobs.EnqueueTx(ctx, tx, JobApply, applyPayload{AccountID: accountID}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "account:" + accountID, MaxAttempts: 3, CreatedBy: createdBy,
	})
}

// Create makes an app on a domain of the account; the job sets it up.
// Its dependencies are installed by Install.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Input) (App, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return App{}, err
	}
	if err := forChange(a); err != nil {
		return App{}, err
	}
	d, err := s.db.DomainByID(ctx, in.DomainID)
	if err != nil || d.AccountID != a.ID {
		return App{}, &validate.Error{Field: "domain_id", Code: validate.CodeFormat, Message: "not a domain of this account"}
	}
	if d.Kind == store.DomainAlias || strings.HasPrefix(d.Name, "*.") {
		return App{}, &validate.Error{Field: "domain_id", Code: validate.CodeFormat, Message: "an alias or wildcard domain cannot have an app; use the domain it shows"}
	}
	if in.Kind == agent.AppKindContainer {
		_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return App{}, err
		}
		if !slices.Contains(features, FeatureContainers) {
			return App{}, apperr.NewConflict("not_allowed", "the account's package does not allow container apps")
		}
	}
	w := &store.WebApp{ID: ids.New(), AccountID: a.ID, DomainID: d.ID, Kind: in.Kind, Mode: in.Mode, Root: strings.Trim(in.Root, "/"), Entry: in.Entry, Enabled: true}
	if w.Kind == agent.AppKindPython && w.Mode == "" {
		w.Mode = agent.AppModeWSGI
	}
	w.Port = agent.AppPortMin // checked with a valid port; the real one comes below
	if err := check(w, in.Env); err != nil {
		return App{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		apps, err := store.ListWebApps(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		var home int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM provider_sites WHERE domain_id = ?`, d.ID).Scan(&home); err != nil {
			return err
		}
		if home > 0 {
			return apperr.NewConflict("domain_taken", d.Name+" shows a hosting provider's home page")
		}
		if len(apps) >= MaxApps {
			return apperr.NewConflict("limit_reached", fmt.Sprintf("an account has at most %d apps", MaxApps))
		}
		port, err := store.FreeAppPort(ctx, tx, agent.AppPortMin, agent.AppPortMax)
		if err != nil {
			return err
		}
		if port == 0 {
			return apperr.NewConflict("no_port", "the server has no free port for apps")
		}
		w.Port = port
		if w.EnvEnc, err = s.sealEnv(w.ID, in.Env); err != nil {
			return err
		}
		if err := store.InsertWebApp(ctx, tx, w); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("domain_taken", d.Name+" has an app already")
		} else if err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		if jobID, err = s.sites.EnqueueSite(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.create", a.ID, w.ID, map[string]any{"domain": d.Name, "kind": w.Kind, "root": w.Root}))
	})
	if err != nil {
		return App{}, err
	}
	v := s.view(*w, map[string]string{d.ID: d.Name}, nil)
	v.JobID = jobID
	return v, nil
}

// Update changes an app's folder, entry, mode or environment.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Input) (App, error) {
	w, a, err := s.own(ctx, p, id)
	if err != nil {
		return App{}, err
	}
	if err := forChange(a); err != nil {
		return App{}, err
	}
	if in.Kind != "" && in.Kind != w.Kind || in.DomainID != "" && in.DomainID != w.DomainID {
		return App{}, apperr.NewConflict("fixed", "an app's domain and kind cannot change; remove it and make another")
	}
	w.Root, w.Entry = strings.Trim(in.Root, "/"), in.Entry
	if w.Kind == agent.AppKindPython || w.Kind == agent.AppKindContainer {
		w.Mode = in.Mode
	}
	if err := check(w, in.Env); err != nil {
		return App{}, err
	}
	if w.EnvEnc, err = s.sealEnv(w.ID, in.Env); err != nil {
		return App{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateWebApp(ctx, tx, w); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		keys := make([]string, 0, len(in.Env))
		for k := range in.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.update", a.ID, w.ID, map[string]any{"root": w.Root, "entry": w.Entry, "env": keys}))
	})
	if err != nil {
		return App{}, err
	}
	v := s.view(*w, nil, nil)
	v.JobID = jobID
	return v, nil
}

// SetRunning starts (and enables at boot) or stops an app.
func (s *Service) SetRunning(ctx context.Context, c auth.Client, p *auth.Principal, id string, on bool) (string, error) {
	w, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	if err := forChange(a); err != nil {
		return "", err
	}
	w.Enabled = on
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateWebApp(ctx, tx, w); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		action := "app.stop"
		if on {
			action = "app.start"
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, a.ID, w.ID, nil))
	})
	return jobID, err
}

// Restart restarts a running app now.
func (s *Service) Restart(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	w, a, err := s.own(ctx, p, id)
	if err != nil {
		return err
	}
	if err := forChange(a); err != nil {
		return err
	}
	if !w.Enabled {
		return apperr.NewConflict("stopped", "the app is stopped: start it")
	}
	if _, err := s.agent.AppRestart(ctx, &agentv1.AppRef{Username: a.Username, Id: w.ID}); err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return apperr.NewConflict("not_ready", status.Convert(err).Message())
		}
		return err
	}
	return s.audit.Record(ctx, event(c, p, "app.restart", a.ID, w.ID, nil))
}

// Delete removes an app: its unit goes and the domain serves its folder again.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	w, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	if err := forChange(a); err != nil {
		return "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteWebApp(ctx, tx, w.ID); err != nil {
			return err
		}
		if _, err := s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		if jobID, err = s.sites.EnqueueSite(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.delete", a.ID, w.ID, map[string]any{"root": w.Root}))
	})
	return jobID, err
}

// Install queues installing an app's dependencies (npm install, or a
// virtualenv with pip); the job's result has the output.
func (s *Service) Install(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	w, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	if err := forChange(a); err != nil {
		return "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobInstall, installPayload{AppID: w.ID}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "app:" + w.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.install", a.ID, w.ID, nil))
	})
	return jobID, err
}

// Logs returns the last lines of an app's log.
func (s *Service) Logs(ctx context.Context, p *auth.Principal, id string, lines int) (string, error) {
	w, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	r, err := s.agent.AppLogs(ctx, &agentv1.AppLogsRequest{Username: a.Username, Id: w.ID, Lines: uint32(min(max(lines, 1), agent.AppMaxLogLines))}) //nolint:gosec // G115: bounded
	if err != nil {
		return "", err
	}
	return r.GetText(), nil
}
