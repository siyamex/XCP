package webapps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

type applyPayload struct {
	AccountID string `json:"account_id"`
}

type installPayload struct {
	AppID string `json:"app_id"`
}

// Request builds the agent request that makes the server hold the
// account's apps; a suspended account's are stopped.
func (s *Service) Request(ctx context.Context, a *store.Account) (*agentv1.AppsApplyRequest, error) {
	apps, err := store.ListWebApps(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	req := &agentv1.AppsApplyRequest{Username: a.Username, Suspended: a.Status == store.AccountSuspended}
	for i := range apps {
		env, err := s.env(&apps[i])
		if err != nil {
			return nil, fmt.Errorf("app %s: %w", apps[i].ID, err)
		}
		req.Apps = append(req.Apps, spec(&apps[i], env))
	}
	return req, nil
}

// Apply makes the server hold the account's apps (accounts.Extra).
func (s *Service) Apply(ctx context.Context, a *store.Account) (string, error) {
	req, err := s.Request(ctx, a)
	if err != nil {
		return "", err
	}
	// With none, the agent still removes units left over.
	if _, err := s.agent.AppsApply(ctx, req); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d app(s)", len(req.GetApps())), nil
}

// RemoveAccount removes an account's apps (accounts.Extra).
func (s *Service) RemoveAccount(ctx context.Context, username string) (string, error) {
	r, err := s.agent.AppsRemove(ctx, &agentv1.AppsRemoveRequest{Username: username})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("removed %d app(s)", r.GetRemoved()), nil
}

func (s *Service) applyJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p applyPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return map[string]string{"skipped": "account is " + a.Status}, nil
	}
	res, err := s.Apply(ctx, a)
	if err != nil {
		return nil, err
	}
	r.Logf("apps: %s", res)
	return map[string]string{"apps": res}, nil
}

func (s *Service) installJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p installPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AppID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	w, err := store.WebAppByID(ctx, s.db.R, p.AppID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	a, err := s.db.AccountByID(ctx, w.AccountID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	env, err := s.env(w)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	r.Logf("installing the dependencies of the app in ~/%s", w.Root)
	res, err := s.agent.AppInstall(ctx, &agentv1.AppInstallRequest{Username: a.Username, App: spec(w, env)})
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	out := map[string]any{"exit_code": res.GetExitCode(), "output": res.GetOutput()}
	if res.GetExitCode() != 0 {
		tail := res.GetOutput()
		if len(tail) > 2000 {
			tail = "…" + tail[len(tail)-2000:]
		}
		return nil, jobs.Permanent(fmt.Errorf("the install failed (exit %d): %s", res.GetExitCode(), tail))
	}
	return out, nil
}
