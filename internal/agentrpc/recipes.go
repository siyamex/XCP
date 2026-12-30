package agentrpc

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// App installer (USR-APP-01, ADR-0060).

// RecipeFrom converts a request to the agent's type.
func RecipeFrom(req *agentv1.RecipeRunRequest) agent.RecipeRun {
	r := agent.RecipeRun{Username: req.GetUsername(), Folder: req.GetFolder()}
	if a := req.GetArchive(); a != nil {
		r.Archive = &agent.RecipeArchive{URL: a.GetUrl(), SHA256: a.GetSha256(), Strip: int(a.GetStrip())}
	}
	for _, st := range req.GetSteps() {
		r.Steps = append(r.Steps, agent.RecipeStep{Argv: st.GetArgv(), Stdin: st.GetStdin(), WritePath: st.GetWritePath(), WriteContent: st.GetWriteContent(), WriteMode: st.GetWriteMode()})
	}
	return r
}

// RecipeRun implements agentv1.AgentServiceServer.
func (s *Server) RecipeRun(ctx context.Context, req *agentv1.RecipeRunRequest) (*agentv1.RecipeRunResponse, error) {
	res, err := s.Accounts.RunRecipe(ctx, RecipeFrom(req))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.RecipeRunResponse{FailedStep: int32(res.FailedStep), ExitCode: int32(res.ExitCode), Output: res.Output}, nil //nolint:gosec // G115: small numbers
}

// FolderClear implements agentv1.AgentServiceServer.
func (s *Server) FolderClear(ctx context.Context, req *agentv1.FolderClearRequest) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.ClearFolder(ctx, req.GetUsername(), req.GetFolder()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// RecipeRun implements Client: it checks the run as the agent does and
// remembers it; a folder named "fail" fails the last step, and steps that
// ask for the version answer the archive's.
func (f *Fake) RecipeRun(_ context.Context, req *agentv1.RecipeRunRequest, _ ...grpc.CallOption) (*agentv1.RecipeRunResponse, error) {
	r := RecipeFrom(req)
	if err := agent.CheckRecipeSteps(r.Steps); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if r.Archive != nil {
		if err := agent.CheckRecipeArchive(*r.Archive); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	f.mu.Lock()
	f.recipeRuns = append(f.recipeRuns, req)
	f.mu.Unlock()
	f.recordf("RecipeRun %s %s archive=%v steps=%d", req.GetUsername(), req.GetFolder(), req.GetArchive() != nil, len(req.GetSteps()))
	if strings.Contains(req.GetFolder(), "busy") && req.GetArchive() != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request: folder ~/"+req.GetFolder()+" is not empty: install into an empty folder")
	}
	if strings.Contains(req.GetFolder(), "fail") && len(req.GetSteps()) > 0 {
		return &agentv1.RecipeRunResponse{FailedStep: int32(len(req.GetSteps())), ExitCode: 1, Output: "Error: failed\n"}, nil //nolint:gosec // G115: small
	}
	out := "Success\n"
	if len(req.GetSteps()) == 1 && strings.Join(req.GetSteps()[0].GetArgv(), " ") == "wp core version" {
		out = "7.1.5\n"
	}
	if len(req.GetSteps()) == 1 && strings.Join(req.GetSteps()[0].GetArgv(), " ") == "wp option get home" { // the address in the app's own data
		out = "https://" + strings.ReplaceAll(req.GetFolder(), "/", ".") + ".example\n"
	}
	return &agentv1.RecipeRunResponse{FailedStep: -1, Output: out}, nil
}

// RecipeRuns returns the recipe runs so far (tests).
func (f *Fake) RecipeRuns() []*agentv1.RecipeRunRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*agentv1.RecipeRunRequest(nil), f.recipeRuns...)
}

// FolderClear implements Client.
func (f *Fake) FolderClear(_ context.Context, req *agentv1.FolderClearRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	f.recordf("FolderClear %s %s", req.GetUsername(), req.GetFolder())
	return &agentv1.AppsApplyResponse{}, nil
}
