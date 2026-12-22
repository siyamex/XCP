// Package apptools runs Composer and WP-CLI for accounts as one-click
// actions (USR-APP-07): a job asks the agent to run a known command as the
// account in a folder of its home and keeps the output.
package apptools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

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
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureApps is the feature-list entry that gives the actions.
const FeatureApps = "apps"

// JobRun runs one action.
const JobRun = "tools.run"

// Service runs the actions.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	jobs  *jobs.Queue
	agent agentrpc.Client
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag}
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobRun, 2, s.runJob) }

// Input is an action to run.
type Input struct {
	Tool   string `json:"tool"`   // composer or wp
	Action string `json:"action"` // see agent.ToolActions
	Folder string `json:"folder"` // below the home folder; "" = the home folder
}

// Actions lists what can be run, by tool.
func Actions() map[string][]string {
	out := map[string][]string{}
	for tool, acts := range agent.ToolActions {
		for a := range acts {
			out[tool] = append(out[tool], a)
		}
		slices.Sort(out[tool])
	}
	return out
}

type payload struct {
	AccountID string `json:"account_id"`
	Input
}

// Result is a run's outcome, the job's result.
type Result struct {
	Tool     string `json:"tool"`
	Action   string `json:"action"`
	Folder   string `json:"folder"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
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
	if a.Status != store.AccountActive {
		return nil, apperr.NewConflict("bad_status", "only for an active account")
	}
	return a, nil
}

// Run queues an action; the job's result has the output.
func (s *Service) Run(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Input) (string, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return "", err
	}
	if err := agent.CheckTool(in.Folder, in.Tool, in.Action); err != nil {
		return "", &validate.Error{Field: "action", Code: validate.CodeFormat, Message: err.Error()}
	}
	id, err := s.jobs.Enqueue(ctx, JobRun, payload{AccountID: a.ID, Input: in},
		jobs.EnqueueOptions{LockKey: "tools:" + a.ID, AccountID: a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID})
	if err != nil {
		return "", err
	}
	return id, s.audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "tools.run", Result: audit.ResultOK,
		TargetType: "account", TargetID: a.ID, AccountID: a.ID, Details: map[string]any{"tool": in.Tool, "action": in.Action, "folder": in.Folder},
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	})
}

func (s *Service) runJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p payload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return nil, jobs.Permanent(err)
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	r.Logf("%s %s in ~/%s", p.Tool, p.Action, p.Folder)
	res, err := s.agent.ToolRun(ctx, &agentv1.ToolRunRequest{Username: a.Username, Folder: p.Folder, Tool: p.Tool, Action: p.Action})
	switch status.Code(err) {
	case codes.OK:
	case codes.NotFound:
		return nil, jobs.Permanent(fmt.Errorf("%s is not installed on the server: run xcp-install again", p.Tool))
	case codes.InvalidArgument, codes.FailedPrecondition:
		return nil, jobs.Permanent(err)
	default:
		return nil, err
	}
	out := Result{Tool: p.Tool, Action: p.Action, Folder: p.Folder, ExitCode: int(res.GetExitCode()), Output: res.GetOutput()}
	if out.ExitCode != 0 {
		r.Logf("exit code %d", out.ExitCode)
	}
	return out, nil
}
