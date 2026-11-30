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

// ToolRun implements agentv1.AgentServiceServer.
func (s *Server) ToolRun(ctx context.Context, req *agentv1.ToolRunRequest) (*agentv1.ToolRunResponse, error) {
	res, err := s.Accounts.RunTool(ctx, req.GetUsername(), req.GetFolder(), req.GetTool(), req.GetAction())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ToolRunResponse{ExitCode: int32(res.ExitCode), Output: res.Output}, nil //nolint:gosec // G115: an exit code
}

// ToolRun implements Client: it answers what the tool would say.
func (f *Fake) ToolRun(_ context.Context, req *agentv1.ToolRunRequest, _ ...grpc.CallOption) (*agentv1.ToolRunResponse, error) {
	if err := agent.CheckTool(req.GetFolder(), req.GetTool(), req.GetAction()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("ToolRun %s %s %s in %q", req.GetUsername(), req.GetTool(), req.GetAction(), req.GetFolder())
	if strings.Contains(req.GetFolder(), "fail") {
		return &agentv1.ToolRunResponse{ExitCode: 1, Output: "Error: something failed\n"}, nil
	}
	return &agentv1.ToolRunResponse{Output: req.GetTool() + " " + req.GetAction() + ": done\n"}, nil
}
