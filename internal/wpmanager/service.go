// Package wpmanager is the WordPress manager (USR-APP-02, ADR-0061): the
// account's WordPress sites as the agent finds them, their state, and a
// fixed set of WP-CLI actions run as jobs.
package wpmanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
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
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureApps is the feature-list entry of the manager.
const FeatureApps = "apps"

// JobAction runs one action.
const JobAction = "wordpress.action"

// Service is the WordPress manager.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	jobs  *jobs.Queue
	agent agentrpc.Client
	box   *secretbox.Box
}

// NewService returns the manager.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, box: box}
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobAction, 2, s.actionJob) }

// Site is a WordPress site of the account.
type Site struct {
	Folder    string `json:"folder"`
	Version   string `json:"version"`
	Domain    string `json:"domain"`    // the domain whose folder holds it; "" none
	Installed bool   `json:"installed"` // by the app installer
}

// Details is a site's state.
type Details struct {
	URL             string `json:"url"`
	PluginUpdates   int    `json:"plugin_updates"` // -1: unknown
	ThemeUpdates    int    `json:"theme_updates"`
	Maintenance     bool   `json:"maintenance"`
	Debug           bool   `json:"debug"`
	FileEditBlocked bool   `json:"file_edit_blocked"`
	AutoCore        string `json:"auto_core"`
}

// ActionInput runs an action on a site.
type ActionInput struct {
	Folder   string   `json:"folder"`
	Action   string   `json:"action"`
	Params   []string `json:"params"`
	Password string   `json:"password"` // reset-password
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

func agentErr(err error) error {
	if status.Code(err) == codes.InvalidArgument {
		msg := strings.TrimPrefix(status.Convert(err).Message(), agent.ErrInvalidRequest.Error()+": ")
		return &validate.Error{Field: "folder", Code: validate.CodeFormat, Message: msg}
	}
	return err
}

// List finds the account's WordPress sites.
func (s *Service) List(ctx context.Context, p *auth.Principal, accountID string) ([]Site, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.agent.WPDetect(sctx, &agentv1.WPDetectRequest{Username: a.Username})
	if err != nil {
		return nil, agentErr(err)
	}
	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	installs, err := store.ListAppInstalls(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Site, 0, len(res.GetSites()))
	for _, w := range res.GetSites() {
		site := Site{Folder: w.GetFolder(), Version: w.GetVersion()}
		best := -1
		for _, d := range ds {
			if d.Kind == store.DomainAlias || d.DocRoot == "" {
				continue
			}
			if site.Folder == d.DocRoot || strings.HasPrefix(site.Folder, d.DocRoot+"/") {
				if len(d.DocRoot) > best {
					best = len(d.DocRoot)
					site.Domain = d.Name + strings.TrimPrefix(site.Folder, d.DocRoot)
				}
			}
		}
		site.Installed = slices.ContainsFunc(installs, func(i store.AppInstall) bool { return i.Recipe == "wordpress" && i.Folder == site.Folder })
		out = append(out, site)
	}
	return out, nil
}

func cleanFolder(f string) (string, error) {
	f = strings.Trim(f, "/")
	if f == "" || path.Clean(f) != f || strings.HasPrefix(f, "..") {
		return "", &validate.Error{Field: "folder", Code: validate.CodeFormat, Message: "a folder below the home"}
	}
	return f, nil
}

// Details reads a site's state (a few seconds: WP-CLI runs for each value).
func (s *Service) Details(ctx context.Context, p *auth.Principal, accountID, folder string) (Details, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Details{}, err
	}
	if folder, err = cleanFolder(folder); err != nil {
		return Details{}, err
	}
	r, err := s.agent.WPDetails(ctx, &agentv1.WPSiteRequest{Username: a.Username, Folder: folder})
	if err != nil {
		return Details{}, agentErr(err)
	}
	return Details{
		URL: r.GetUrl(), PluginUpdates: int(r.GetPluginUpdates()), ThemeUpdates: int(r.GetThemeUpdates()),
		Maintenance: r.GetMaintenance(), Debug: r.GetDebug(), FileEditBlocked: r.GetFileEditBlocked(), AutoCore: r.GetAutoCore(),
	}, nil
}

type actionPayload struct {
	AccountID string   `json:"account_id"`
	Folder    string   `json:"folder"`
	Action    string   `json:"action"`
	Params    []string `json:"params,omitempty"`
	Secret    []byte   `json:"secret,omitempty"` // the new password, encrypted
}

func secretAD(accountID, folder string) []byte {
	return []byte("xcp wordpress password " + accountID + " " + folder)
}

// Action queues an action on a site and returns the job's ID.
func (s *Service) Action(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in ActionInput) (string, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return "", err
	}
	if a.Status != store.AccountActive {
		return "", apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	folder, err := cleanFolder(in.Folder)
	if err != nil {
		return "", err
	}
	if _, err := agent.WPArgv(in.Action, in.Params, in.Password); err != nil {
		field := "params"
		switch {
		case strings.Contains(err.Error(), "password"):
			field = "password"
		case strings.Contains(err.Error(), "not a WordPress action"):
			field = "action"
		}
		return "", &validate.Error{Field: field, Code: validate.CodeFormat, Message: strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": ")}
	}
	sites, err := s.agent.WPDetect(ctx, &agentv1.WPDetectRequest{Username: a.Username})
	if err != nil {
		return "", agentErr(err)
	}
	if !slices.ContainsFunc(sites.GetSites(), func(w *agentv1.WPSite) bool { return w.GetFolder() == folder }) {
		return "", &validate.Error{Field: "folder", Code: validate.CodeFormat, Message: "~/" + folder + " is not a WordPress site"}
	}
	pl := actionPayload{AccountID: a.ID, Folder: folder, Action: in.Action, Params: in.Params}
	if in.Password != "" {
		pl.Secret = s.box.Seal([]byte(in.Password), secretAD(a.ID, folder))
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobAction, pl, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "wordpress:" + a.ID + ":" + folder, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		details := map[string]any{"folder": folder, "action": in.Action}
		if in.Action == agent.WPSearchReplace || in.Action == agent.WPResetPassword || in.Action == agent.WPAutoCore {
			details["params"] = in.Params
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "wordpress." + in.Action, Result: audit.ResultOK,
			TargetType: "wordpress", TargetID: folder, AccountID: a.ID, Details: details,
			ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
		})
	})
	return jobID, err
}

func (s *Service) actionJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p actionPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, jobs.Permanent(errors.New("the account is gone"))
	}
	if err != nil {
		return nil, err
	}
	stdin := ""
	if len(p.Secret) > 0 {
		b, err := s.box.Open(p.Secret, secretAD(a.ID, p.Folder))
		if err != nil {
			return nil, jobs.Permanent(err)
		}
		stdin = string(b)
	}
	r.Logf("%s in ~/%s", p.Action, p.Folder)
	res, err := s.agent.WPAction(ctx, &agentv1.WPActionRequest{Username: a.Username, Folder: p.Folder, Action: p.Action, Params: p.Params, Stdin: stdin})
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	out := res.GetOutput()
	if v := strings.TrimSpace(stdin); len(v) >= 4 { // WP-CLI's --prompt prints the command back with the password it read
		out = strings.ReplaceAll(out, v, "[hidden]")
	}
	if res.GetExitCode() != 0 {
		if len(out) > 2000 {
			out = "…" + out[len(out)-2000:]
		}
		return nil, jobs.Permanent(fmt.Errorf("WP-CLI failed (exit %d): %s", res.GetExitCode(), strings.TrimSpace(out)))
	}
	return map[string]any{"action": p.Action, "output": out}, nil
}
