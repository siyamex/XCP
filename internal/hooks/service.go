// Package hooks runs the admin's hook programs (ADR-0094): before an action
// (a pre-hook, which can stop it) and after it (a post-hook, which cannot). The
// programs live in /etc/xcp/hooks and run in xcp-agent, as root.
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/siyamex/XCP/internal/store"
)

// JobPost runs the post-hooks of an event.
const JobPost = "hook.post"

// Service runs hooks.
type Service struct {
	agent agentrpc.Client
	jobs  *jobs.Queue
	audit *audit.Recorder
	Now   func() time.Time
}

// NewService returns a Service.
func NewService(ag agentrpc.Client, q *jobs.Queue, rec *audit.Recorder) *Service {
	return &Service{agent: ag, jobs: q, audit: rec, Now: time.Now}
}

type payload struct {
	Event string         `json:"event"`
	Phase string         `json:"phase"`
	At    time.Time      `json:"at"`
	Actor string         `json:"actor,omitempty"`
	Data  map[string]any `json:"data"`
}

// Pre runs the pre-hooks of an event. When one refuses, the answer is a 409
// (blocked_by_hook) with its reason, and the action must not go on. An error
// of the agent blocks too: a hook that is meant to stop something is not
// skipped because it could not be asked. data never carries a password.
func (s *Service) Pre(ctx context.Context, c auth.Client, p *auth.Principal, event string, data map[string]any) error {
	pl := payload{Event: event, Phase: agent.HookPre, At: s.Now().UTC(), Data: data}
	if p != nil {
		pl.Actor = p.Login.Username
	}
	raw, err := json.Marshal(pl)
	if err != nil {
		return err
	}
	res, err := s.agent.HookRun(ctx, &agentv1.HookRunRequest{Event: event, Phase: agent.HookPre, Payload: raw})
	if err != nil {
		if status.Code(err) == codes.Unimplemented {
			return nil // an agent without hooks has none to run
		}
		return err
	}
	if !res.GetBlocked() {
		return nil
	}
	if p != nil && s.audit != nil {
		_ = s.audit.Record(ctx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "hook.blocked", Result: audit.ResultDenied,
			TargetType: "hook", TargetID: event, Details: map[string]any{"event": event, "hook": res.GetBlockedBy(), "message": res.GetMessage()},
			ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
		})
	}
	return apperr.NewConflict("blocked_by_hook", res.GetMessage())
}

type postPayload struct {
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
}

// Post queues the post-hooks of an event; nothing waits for them and a failure
// does not undo the action (the job shows what the program said).
func (s *Service) Post(ctx context.Context, p *auth.Principal, event string, data map[string]any) {
	pl := payload{Event: event, Phase: agent.HookPost, At: s.Now().UTC(), Data: data}
	if p != nil {
		pl.Actor = p.Login.Username
	}
	raw, err := json.Marshal(pl)
	if err != nil {
		return
	}
	opt := jobs.EnqueueOptions{MaxAttempts: 1}
	if p != nil {
		opt.CreatedBy = p.Login.ID
	}
	_, _ = s.jobs.Enqueue(ctx, JobPost, postPayload{Event: event, Payload: raw}, opt)
}

// RegisterJobs adds the job that runs post-hooks to a worker.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobPost, 2, s.postJob) }

func (s *Service) postJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var in postPayload
	if err := json.Unmarshal(j.Payload, &in); err != nil || in.Event == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	res, err := s.agent.HookRun(ctx, &agentv1.HookRunRequest{Event: in.Event, Phase: agent.HookPost, Payload: in.Payload})
	if err != nil {
		if status.Code(err) == codes.Unimplemented {
			return map[string]string{"skipped": "no hooks"}, nil
		}
		return nil, jobs.Permanent(err)
	}
	var failed []string
	for _, h := range res.GetResults() {
		r.Logf("%s: exit %d", h.GetName(), h.GetExitCode())
		if h.GetExitCode() != 0 || h.GetTimedOut() {
			failed = append(failed, fmt.Sprintf("%s (exit %d%s)", h.GetName(), h.GetExitCode(), map[bool]string{true: ", timed out"}[h.GetTimedOut()]))
		}
	}
	if len(failed) > 0 {
		return nil, jobs.Permanent(fmt.Errorf("post-hooks of %s that failed: %v", in.Event, failed))
	}
	return map[string]int{"ran": len(res.GetResults())}, nil
}

// Item is a hook program found in the hook folders.
type Item struct {
	Event   string `json:"event"`
	Phase   string `json:"phase"`
	Name    string `json:"name"`
	Problem string `json:"problem"`
}

// Overview is what the admin's page shows.
type Overview struct {
	Dir    string   `json:"dir"`
	Events []string `json:"events"`
	Items  []Item   `json:"items"`
}

// List returns the programs found (admins).
func (s *Service) List(ctx context.Context, p *auth.Principal) (Overview, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return Overview{}, apperr.ErrForbidden
	}
	res, err := s.agent.HookList(ctx, &agentv1.HookListRequest{})
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Dir: agent.HooksDir, Events: agent.HookEvents, Items: []Item{}}
	for _, h := range res.GetItems() {
		o.Items = append(o.Items, Item{Event: h.GetEvent(), Phase: h.GetPhase(), Name: h.GetName(), Problem: h.GetProblem()})
	}
	return o, nil
}
