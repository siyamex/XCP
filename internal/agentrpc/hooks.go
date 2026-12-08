package agentrpc

import (
	"context"
	"strings"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// HookRun implements agentv1.AgentServiceServer.
func (s *Server) HookRun(ctx context.Context, req *agentv1.HookRunRequest) (*agentv1.HookRunResponse, error) {
	out, err := s.Hooks.Run(ctx, req.GetEvent(), req.GetPhase(), req.GetPayload())
	if err != nil {
		return nil, s.toStatus(err)
	}
	res := &agentv1.HookRunResponse{Blocked: out.Blocked, BlockedBy: out.BlockedBy, Message: out.Message}
	for _, r := range out.Results {
		res.Results = append(res.Results, &agentv1.HookResult{Name: r.Name, ExitCode: int32(r.ExitCode), TimedOut: r.TimedOut, Output: r.Output}) //nolint:gosec // G115: an exit code
	}
	return res, nil
}

// HookList implements agentv1.AgentServiceServer.
func (s *Server) HookList(_ context.Context, _ *agentv1.HookListRequest) (*agentv1.HookListResponse, error) {
	list, err := s.Hooks.List()
	if err != nil {
		return nil, s.toStatus(err)
	}
	res := &agentv1.HookListResponse{}
	for _, h := range list {
		res.Items = append(res.Items, &agentv1.HookScript{Event: h.Event, Phase: h.Phase, Name: h.Name, Problem: h.Problem})
	}
	return res, nil
}

// SetHook makes the fake's hooks of an event and phase (such as "account.create/pre") answer with
// this outcome; Blocked and Message are what a pre-hook says.
func (f *Fake) SetHook(eventPhase string, out agent.HookOutcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hooks == nil {
		f.hooks = map[string]agent.HookOutcome{}
	}
	f.hooks[eventPhase] = out
}

// HookRun implements Client: it records the call, with the payload, and answers as SetHook said.
func (f *Fake) HookRun(_ context.Context, req *agentv1.HookRunRequest, _ ...grpc.CallOption) (*agentv1.HookRunResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !contains(agent.HookEvents, req.GetEvent()) || (req.GetPhase() != agent.HookPre && req.GetPhase() != agent.HookPost) {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	f.record("HookRun %s/%s %s", req.GetEvent(), req.GetPhase(), strings.TrimSpace(string(req.GetPayload())))
	out := f.hooks[req.GetEvent()+"/"+req.GetPhase()]
	res := &agentv1.HookRunResponse{Blocked: out.Blocked, BlockedBy: out.BlockedBy, Message: out.Message}
	return res, nil
}

// HookList implements Client.
func (f *Fake) HookList(_ context.Context, _ *agentv1.HookListRequest, _ ...grpc.CallOption) (*agentv1.HookListResponse, error) {
	return &agentv1.HookListResponse{}, nil
}
