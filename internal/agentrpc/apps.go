package agentrpc

import (
	"context"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// Node.js and Python apps (USR-APP-03, 04; ADR-0059).

// AppFrom converts an app to the agent's type.
func AppFrom(a *agentv1.AppSpec) agent.App {
	return agent.App{
		ID: a.GetId(), Kind: a.GetKind(), Mode: a.GetMode(), Root: a.GetRoot(), Entry: a.GetEntry(),
		Port: int(a.GetPort()), Env: a.GetEnv(), Enabled: a.GetEnabled(),
	}
}

// AppsApply implements agentv1.AgentServiceServer.
func (s *Server) AppsApply(ctx context.Context, req *agentv1.AppsApplyRequest) (*agentv1.AppsApplyResponse, error) {
	st := agent.AppsState{Username: req.GetUsername(), Suspended: req.GetSuspended()}
	for _, a := range req.GetApps() {
		st.Apps = append(st.Apps, AppFrom(a))
	}
	if err := s.Accounts.ApplyApps(ctx, st); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// AppsRemove implements agentv1.AgentServiceServer.
func (s *Server) AppsRemove(ctx context.Context, req *agentv1.AppsRemoveRequest) (*agentv1.AppsRemoveResponse, error) {
	n, err := s.Accounts.RemoveApps(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsRemoveResponse{Removed: uint32(n)}, nil //nolint:gosec // G115: a count
}

// AppRestart implements agentv1.AgentServiceServer.
func (s *Server) AppRestart(ctx context.Context, req *agentv1.AppRef) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.AppRestart(ctx, req.GetUsername(), req.GetId()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// AppStates implements agentv1.AgentServiceServer.
func (s *Server) AppStates(ctx context.Context, req *agentv1.AppStatesRequest) (*agentv1.AppStatesResponse, error) {
	st, err := s.Accounts.AppStates(ctx, req.GetUsername(), req.GetIds())
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.AppStatesResponse{States: map[string]*agentv1.AppUnitState{}}
	for id, v := range st {
		out.States[id] = &agentv1.AppUnitState{Active: v.Active, Pid: v.PID}
	}
	return out, nil
}

// AppLogs implements agentv1.AgentServiceServer.
func (s *Server) AppLogs(ctx context.Context, req *agentv1.AppLogsRequest) (*agentv1.AppLogsResponse, error) {
	text, err := s.Accounts.AppLogs(ctx, req.GetUsername(), req.GetId(), int(req.GetLines()))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppLogsResponse{Text: text}, nil
}

// AppInstall implements agentv1.AgentServiceServer.
func (s *Server) AppInstall(ctx context.Context, req *agentv1.AppInstallRequest) (*agentv1.ToolRunResponse, error) {
	res, err := s.Accounts.AppInstall(ctx, req.GetUsername(), AppFrom(req.GetApp()))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ToolRunResponse{ExitCode: int32(res.ExitCode), Output: res.Output}, nil //nolint:gosec // G115: an exit code
}

// AppRuntimes implements agentv1.AgentServiceServer.
func (s *Server) AppRuntimes(ctx context.Context, _ *agentv1.AppRuntimesRequest) (*agentv1.AppRuntimesResponse, error) {
	node, python, ruby, podman := s.Accounts.AppRuntimes(ctx)
	return &agentv1.AppRuntimesResponse{Node: node, Python: python, Ruby: ruby, Podman: podman}, nil
}

// fakeApps is the fake's apps: what was applied, by account.
type fakeApps struct {
	mu       sync.Mutex
	accounts map[string]*agentv1.AppsApplyRequest
}

// AppsApply implements Client: it checks the apps as the agent does.
func (f *Fake) AppsApply(_ context.Context, req *agentv1.AppsApplyRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	for _, a := range req.GetApps() {
		if err := agent.CheckApp(AppFrom(a)); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	f.recordf("AppsApply %s %d", req.GetUsername(), len(req.GetApps()))
	f.apps.mu.Lock()
	defer f.apps.mu.Unlock()
	if f.apps.accounts == nil {
		f.apps.accounts = map[string]*agentv1.AppsApplyRequest{}
	}
	f.apps.accounts[req.GetUsername()] = req
	return &agentv1.AppsApplyResponse{}, nil
}

// Apps returns what was last applied for an account (tests).
func (f *Fake) Apps(username string) *agentv1.AppsApplyRequest {
	f.apps.mu.Lock()
	defer f.apps.mu.Unlock()
	return f.apps.accounts[username]
}

// AppsRemove implements Client.
func (f *Fake) AppsRemove(_ context.Context, req *agentv1.AppsRemoveRequest, _ ...grpc.CallOption) (*agentv1.AppsRemoveResponse, error) {
	f.recordf("AppsRemove %s", req.GetUsername())
	f.apps.mu.Lock()
	defer f.apps.mu.Unlock()
	n := 0
	if a := f.apps.accounts[req.GetUsername()]; a != nil {
		n = len(a.GetApps())
	}
	delete(f.apps.accounts, req.GetUsername())
	return &agentv1.AppsRemoveResponse{Removed: uint32(n)}, nil //nolint:gosec // G115: a count
}

// AppRestart implements Client.
func (f *Fake) AppRestart(_ context.Context, req *agentv1.AppRef, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	f.recordf("AppRestart %s %s", req.GetUsername(), req.GetId())
	return &agentv1.AppsApplyResponse{}, nil
}

// AppStates implements Client: enabled apps are active.
func (f *Fake) AppStates(_ context.Context, req *agentv1.AppStatesRequest, _ ...grpc.CallOption) (*agentv1.AppStatesResponse, error) {
	f.apps.mu.Lock()
	defer f.apps.mu.Unlock()
	out := &agentv1.AppStatesResponse{States: map[string]*agentv1.AppUnitState{}}
	enabled := map[string]bool{}
	if a := f.apps.accounts[req.GetUsername()]; a != nil {
		for _, app := range a.GetApps() {
			enabled[app.GetId()] = app.GetEnabled() && !a.GetSuspended()
		}
	}
	for _, id := range req.GetIds() {
		st := "inactive"
		if enabled[id] {
			st = "active"
		}
		out.States[id] = &agentv1.AppUnitState{Active: st}
	}
	return out, nil
}

// AppLogs implements Client.
func (f *Fake) AppLogs(_ context.Context, req *agentv1.AppLogsRequest, _ ...grpc.CallOption) (*agentv1.AppLogsResponse, error) {
	return &agentv1.AppLogsResponse{Text: "app " + req.GetId() + " listening\n"}, nil
}

// AppInstall implements Client.
func (f *Fake) AppInstall(_ context.Context, req *agentv1.AppInstallRequest, _ ...grpc.CallOption) (*agentv1.ToolRunResponse, error) {
	if err := agent.CheckApp(AppFrom(req.GetApp())); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.recordf("AppInstall %s %s", req.GetUsername(), req.GetApp().GetId())
	if strings.Contains(req.GetApp().GetRoot(), "fail") {
		return &agentv1.ToolRunResponse{ExitCode: 1, Output: "npm ERR! failed\n"}, nil
	}
	return &agentv1.ToolRunResponse{Output: "installed\n"}, nil
}

// AppRuntimes implements Client.
func (f *Fake) AppRuntimes(context.Context, *agentv1.AppRuntimesRequest, ...grpc.CallOption) (*agentv1.AppRuntimesResponse, error) {
	return &agentv1.AppRuntimesResponse{Node: "18.19.1", Python: "3.12.3", Ruby: "3.2.3", Podman: "4.9.3"}, nil
}
