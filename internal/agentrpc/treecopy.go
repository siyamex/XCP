package agentrpc

import (
	"context"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// AccountTreeCopy implements agentv1.AgentServiceServer.
func (s *Server) AccountTreeCopy(ctx context.Context, req *agentv1.AccountTreeCopyRequest) (*agentv1.AccountTreeCopyResponse, error) {
	var res agent.TreeCopy
	var err error
	if req.GetOverwrite() {
		if req.GetFromUsername() != req.GetToUsername() {
			return nil, s.toStatus(agent.ErrInvalidRequest)
		}
		res, err = s.Trees.Overwrite(ctx, req.GetToUsername(), int(req.GetToUid()), req.GetFromPath(), req.GetToPath(), req.GetSkip())
	} else {
		res, err = s.Trees.Copy(ctx, req.GetFromUsername(), req.GetToUsername(), int(req.GetToUid()), req.GetFromPath(), req.GetToPath())
	}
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
	if req.GetFromUsername() == req.GetToUsername() && req.GetFromPath() == req.GetToPath() {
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

// DatabaseCopy implements agentv1.AgentServiceServer.
func (s *Server) DatabaseCopy(ctx context.Context, req *agentv1.DatabaseCopyRequest) (*agentv1.DatabaseCopyResponse, error) {
	if s.Backups == nil {
		return nil, s.toStatus(agent.ErrNotInstalled)
	}
	if err := s.Backups.CopyDatabase(ctx, req.GetUsername(), req.GetFrom(), req.GetTo()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.DatabaseCopyResponse{}, nil
}

// DatabaseCopy implements Client: it records the call.
func (f *Fake) DatabaseCopy(_ context.Context, req *agentv1.DatabaseCopyRequest, _ ...grpc.CallOption) (*agentv1.DatabaseCopyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := agent.CheckMySQLName(req.GetUsername(), req.GetTo(), agent.MaxDatabaseName); err != nil || req.GetFrom() == req.GetTo() {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	f.record("DatabaseCopy %s:%s -> %s", req.GetUsername(), req.GetFrom(), req.GetTo())
	return &agentv1.DatabaseCopyResponse{}, nil
}
