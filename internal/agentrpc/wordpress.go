package agentrpc

import (
	"context"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// WordPress manager (USR-APP-02, ADR-0061).

// WPDetect implements agentv1.AgentServiceServer.
func (s *Server) WPDetect(ctx context.Context, req *agentv1.WPDetectRequest) (*agentv1.WPDetectResponse, error) {
	sites, err := s.Accounts.DetectWordPress(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.WPDetectResponse{}
	for _, w := range sites {
		out.Sites = append(out.Sites, &agentv1.WPSite{Folder: w.Folder, Version: w.Version})
	}
	return out, nil
}

// WPDetails implements agentv1.AgentServiceServer.
func (s *Server) WPDetails(ctx context.Context, req *agentv1.WPSiteRequest) (*agentv1.WPDetailsResponse, error) {
	i, err := s.Accounts.WPDetails(ctx, req.GetUsername(), req.GetFolder())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.WPDetailsResponse{
		Url: i.URL, PluginUpdates: int32(i.PluginUpdates), ThemeUpdates: int32(i.ThemeUpdates), //nolint:gosec // G115: small counts
		Maintenance: i.Maintenance, Debug: i.Debug, FileEditBlocked: i.FileEditBlocked, AutoCore: i.AutoCore,
	}, nil
}

// WPAction implements agentv1.AgentServiceServer.
func (s *Server) WPAction(ctx context.Context, req *agentv1.WPActionRequest) (*agentv1.ToolRunResponse, error) {
	res, err := s.Accounts.WPAction(ctx, req.GetUsername(), req.GetFolder(), req.GetAction(), req.GetParams(), req.GetStdin())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ToolRunResponse{ExitCode: int32(res.ExitCode), Output: res.Output}, nil //nolint:gosec // G115: an exit code
}

// fakeWP is the fake's WordPress sites: per account, folder -> state.
type fakeWP struct {
	mu    sync.Mutex
	sites map[string]map[string]*agentv1.WPDetailsResponse
}

// AddWordPress makes the fake find a site (tests).
func (f *Fake) AddWordPress(username, folder string) {
	f.wp.mu.Lock()
	defer f.wp.mu.Unlock()
	if f.wp.sites == nil {
		f.wp.sites = map[string]map[string]*agentv1.WPDetailsResponse{}
	}
	if f.wp.sites[username] == nil {
		f.wp.sites[username] = map[string]*agentv1.WPDetailsResponse{}
	}
	f.wp.sites[username][folder] = &agentv1.WPDetailsResponse{Url: "http://" + username + ".example", PluginUpdates: 2, AutoCore: "minor"}
}

// WPDetect implements Client.
func (f *Fake) WPDetect(_ context.Context, req *agentv1.WPDetectRequest, _ ...grpc.CallOption) (*agentv1.WPDetectResponse, error) {
	f.wp.mu.Lock()
	defer f.wp.mu.Unlock()
	out := &agentv1.WPDetectResponse{}
	var folders []string
	for k := range f.wp.sites[req.GetUsername()] {
		folders = append(folders, k)
	}
	slices.Sort(folders)
	for _, k := range folders {
		out.Sites = append(out.Sites, &agentv1.WPSite{Folder: k, Version: "7.1.5"})
	}
	return out, nil
}

func (f *Fake) wpSite(username, folder string) (*agentv1.WPDetailsResponse, error) {
	s := f.wp.sites[username][folder]
	if s == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request: ~/"+folder+" is not a WordPress site")
	}
	return s, nil
}

// WPDetails implements Client.
func (f *Fake) WPDetails(_ context.Context, req *agentv1.WPSiteRequest, _ ...grpc.CallOption) (*agentv1.WPDetailsResponse, error) {
	f.wp.mu.Lock()
	defer f.wp.mu.Unlock()
	return f.wpSite(req.GetUsername(), req.GetFolder())
}

// WPAction implements Client: it checks the action as the agent does and
// changes the state the details show.
func (f *Fake) WPAction(_ context.Context, req *agentv1.WPActionRequest, _ ...grpc.CallOption) (*agentv1.ToolRunResponse, error) {
	if _, err := agent.WPArgv(req.GetAction(), req.GetParams(), req.GetStdin()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.wp.mu.Lock()
	defer f.wp.mu.Unlock()
	s, err := f.wpSite(req.GetUsername(), req.GetFolder())
	if err != nil {
		return nil, err
	}
	f.recordf("WPAction %s %s %s", req.GetUsername(), req.GetFolder(), req.GetAction())
	switch req.GetAction() {
	case agent.WPMaintenanceOn, agent.WPMaintenanceOff:
		s.Maintenance = req.GetAction() == agent.WPMaintenanceOn
	case agent.WPDebugOn, agent.WPDebugOff:
		s.Debug = req.GetAction() == agent.WPDebugOn
	case agent.WPHardenOn, agent.WPHardenOff:
		s.FileEditBlocked = req.GetAction() == agent.WPHardenOn
	case agent.WPPluginsUpdate:
		s.PluginUpdates = 0
	case agent.WPSearchReplace:
		s.Url = req.GetParams()[1]
	case agent.WPAutoCore:
		s.AutoCore = req.GetParams()[0]
	}
	out := "Success: done\n"
	if req.GetStdin() != "" { // as WP-CLI's --prompt does
		out = "wp " + req.GetAction() + " --prompted='" + strings.TrimSpace(req.GetStdin()) + "'\n" + out
	}
	return &agentv1.ToolRunResponse{Output: out}, nil
}
