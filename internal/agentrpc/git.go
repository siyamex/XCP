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

func gitFrom(r *agentv1.GitRunRequest) agent.GitRequest {
	return agent.GitRequest{
		Username: r.GetUsername(), Name: r.GetName(), Action: r.GetAction(), Remote: r.GetRemote(),
		Branch: r.GetBranch(), ID: r.GetId(), PrivateKey: r.GetPrivateKey(),
	}
}

// GitRun implements agentv1.AgentServiceServer.
func (s *Server) GitRun(ctx context.Context, req *agentv1.GitRunRequest) (*agentv1.GitRunResponse, error) {
	res, err := s.Accounts.RunGit(ctx, gitFrom(req))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.GitRunResponse{ExitCode: int32(res.ExitCode), Output: res.Output, Commit: res.Commit}, nil //nolint:gosec // G115: an exit code
}

// GitRun implements Client: remotes with "fail" in them fail.
func (f *Fake) GitRun(_ context.Context, req *agentv1.GitRunRequest, _ ...grpc.CallOption) (*agentv1.GitRunResponse, error) {
	if err := agent.CheckGit(gitFrom(req)); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("GitRun %s %s %s key=%v", req.GetUsername(), req.GetName(), req.GetAction(), req.GetPrivateKey() != "")
	if strings.Contains(req.GetRemote(), "fail") {
		return &agentv1.GitRunResponse{ExitCode: 128, Output: "fatal: could not read from remote repository\n"}, nil
	}
	return &agentv1.GitRunResponse{Output: req.GetAction() + " done\n", Commit: "abc1234 first commit"}, nil
}
