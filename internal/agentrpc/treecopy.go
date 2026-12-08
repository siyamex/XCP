package agentrpc

import (
	"context"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// AccountTreeCopy implements agentv1.AgentServiceServer.
func (s *Server) AccountTreeCopy(ctx context.Context, req *agentv1.AccountTreeCopyRequest) (*agentv1.AccountTreeCopyResponse, error) {
	res, err := s.Trees.Copy(ctx, req.GetFromUsername(), req.GetToUsername(), int(req.GetToUid()), req.GetFromPath(), req.GetToPath())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AccountTreeCopyResponse{Dirs: res.Dirs, Files: res.Files, Skipped: res.Skipped, Bytes: res.Bytes}, nil
}

// AccountTreeRemove implements agentv1.AgentServiceServer.
func (s *Server) AccountTreeRemove(ctx context.Context, req *agentv1.AccountTreeRemoveRequest) (*agentv1.AccountTreeRemoveResponse, error) {
	n, err := s.Trees.Remove(ctx, req.GetUsername(), req.GetPath())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AccountTreeRemoveResponse{Removed: n}, nil
}

// AccountTreeCopy implements Client: it records the call.
func (f *Fake) AccountTreeCopy(_ context.Context, req *agentv1.AccountTreeCopyRequest, _ ...grpc.CallOption) (*agentv1.AccountTreeCopyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.GetFromUsername() == req.GetToUsername() {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	f.record("AccountTreeCopy %s:%s -> %s:%s", req.GetFromUsername(), req.GetFromPath(), req.GetToUsername(), req.GetToPath())
	return &agentv1.AccountTreeCopyResponse{Dirs: 1, Files: 2, Bytes: 10}, nil
}

// AccountTreeRemove implements Client: it records the call.
func (f *Fake) AccountTreeRemove(_ context.Context, req *agentv1.AccountTreeRemoveRequest, _ ...grpc.CallOption) (*agentv1.AccountTreeRemoveResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("AccountTreeRemove %s:%s", req.GetUsername(), req.GetPath())
	return &agentv1.AccountTreeRemoveResponse{Removed: 3}, nil
}
