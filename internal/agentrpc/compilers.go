package agentrpc

import (
	"context"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// CompilerAccessSet implements agentv1.AgentServiceServer.
func (s *Server) CompilerAccessSet(ctx context.Context, req *agentv1.CompilerAccessSetRequest) (*agentv1.CompilerAccessSetResponse, error) {
	bins, err := s.Accounts.SetCompilerAccess(ctx, req.GetRestricted())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.CompilerAccessSetResponse{Binaries: bins}, nil
}

// CompilerAccessSet implements Client.
func (f *Fake) CompilerAccessSet(_ context.Context, req *agentv1.CompilerAccessSetRequest, _ ...grpc.CallOption) (*agentv1.CompilerAccessSetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("CompilerAccessSet %v", req.GetRestricted())
	return &agentv1.CompilerAccessSetResponse{Binaries: []string{"/usr/bin/x86_64-linux-gnu-gcc-13"}}, nil
}
