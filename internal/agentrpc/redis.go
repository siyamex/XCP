package agentrpc

import (
	"context"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// Redis per account (USR-DB-09, ADR-0065).

// RedisApply implements agentv1.AgentServiceServer.
func (s *Server) RedisApply(ctx context.Context, req *agentv1.RedisApplyRequest) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.RedisApply(ctx, req.GetUsername(), req.GetEnabled(), int(req.GetMemoryMb()), req.GetSuspended()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// RedisRemove implements agentv1.AgentServiceServer.
func (s *Server) RedisRemove(ctx context.Context, req *agentv1.RedisRef) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.RedisRemove(ctx, req.GetUsername()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// RedisStatus implements agentv1.AgentServiceServer.
func (s *Server) RedisStatus(ctx context.Context, req *agentv1.RedisRef) (*agentv1.RedisStatusResponse, error) {
	i, err := s.Accounts.RedisStatus(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.RedisStatusResponse{Active: i.Active, UsedBytes: i.UsedBytes, Keys: i.Keys, MaxMemory: i.MaxMemory}, nil
}

// RedisFlush implements agentv1.AgentServiceServer.
func (s *Server) RedisFlush(ctx context.Context, req *agentv1.RedisRef) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.RedisFlush(ctx, req.GetUsername()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// fakeRedis is the fake's Redis instances: username -> what was applied.
type fakeRedis struct {
	mu   sync.Mutex
	runs map[string]*agentv1.RedisApplyRequest
}

// RedisOf returns what was last applied for an account (tests).
func (f *Fake) RedisOf(username string) *agentv1.RedisApplyRequest {
	f.redis.mu.Lock()
	defer f.redis.mu.Unlock()
	return f.redis.runs[username]
}

// RedisApply implements Client.
func (f *Fake) RedisApply(_ context.Context, req *agentv1.RedisApplyRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	if req.GetEnabled() && (req.GetMemoryMb() < agent.RedisMinMB || req.GetMemoryMb() > agent.RedisMaxMB) {
		return nil, status.Error(codes.InvalidArgument, "invalid request: memory")
	}
	f.redis.mu.Lock()
	defer f.redis.mu.Unlock()
	if f.redis.runs == nil {
		f.redis.runs = map[string]*agentv1.RedisApplyRequest{}
	}
	f.redis.runs[req.GetUsername()] = req
	return &agentv1.AppsApplyResponse{}, nil
}

// RedisRemove implements Client.
func (f *Fake) RedisRemove(_ context.Context, req *agentv1.RedisRef, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	f.redis.mu.Lock()
	defer f.redis.mu.Unlock()
	delete(f.redis.runs, req.GetUsername())
	f.recordf("RedisRemove %s", req.GetUsername())
	return &agentv1.AppsApplyResponse{}, nil
}

// RedisStatus implements Client.
func (f *Fake) RedisStatus(_ context.Context, req *agentv1.RedisRef, _ ...grpc.CallOption) (*agentv1.RedisStatusResponse, error) {
	r := f.RedisOf(req.GetUsername())
	if r == nil || !r.GetEnabled() || r.GetSuspended() {
		return &agentv1.RedisStatusResponse{Active: "inactive"}, nil
	}
	return &agentv1.RedisStatusResponse{Active: "active", UsedBytes: 1 << 20, Keys: 3, MaxMemory: int64(r.GetMemoryMb()) << 20}, nil
}

// RedisFlush implements Client.
func (f *Fake) RedisFlush(_ context.Context, req *agentv1.RedisRef, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	f.recordf("RedisFlush %s", req.GetUsername())
	return &agentv1.AppsApplyResponse{}, nil
}
