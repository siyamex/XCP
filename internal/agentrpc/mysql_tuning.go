package agentrpc

import (
	"context"
	"maps"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// MySQLTuningSet implements agentv1.AgentServiceServer.
func (s *Server) MySQLTuningSet(ctx context.Context, req *agentv1.MySQLTuningSetRequest) (*agentv1.MySQLTuningSetResponse, error) {
	changed, err := s.MySQL.SetTuning(ctx, req.GetValues())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLTuningSetResponse{Changed: changed}, nil
}

// MySQLVariables implements agentv1.AgentServiceServer.
func (s *Server) MySQLVariables(ctx context.Context, _ *agentv1.MySQLVariablesRequest) (*agentv1.MySQLVariablesResponse, error) {
	v, err := s.MySQL.Variables(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLVariablesResponse{Values: v, MemoryMb: agent.MemTotalMB()}, nil
}

// MySQLTuningSet implements Client: the values become what MariaDB uses.
func (f *Fake) MySQLTuningSet(_ context.Context, req *agentv1.MySQLTuningSetRequest, _ ...grpc.CallOption) (*agentv1.MySQLTuningSetResponse, error) {
	if err := agent.CheckMySQLTuning(req.GetValues(), 8192); err != nil {
		return nil, fakeInvalid(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("MySQLTuningSet %d", len(req.GetValues()))
	f.mysqlVars = maps.Clone(req.GetValues())
	return &agentv1.MySQLTuningSetResponse{Changed: true}, nil
}

// MySQLVariables implements Client: MariaDB's defaults, then what was set.
func (f *Fake) MySQLVariables(_ context.Context, _ *agentv1.MySQLVariablesRequest, _ ...grpc.CallOption) (*agentv1.MySQLVariablesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := map[string]int64{"innodb_buffer_pool_size": 128, "max_connections": 151, "max_allowed_packet": 16, "slow_query_log": 0}
	maps.Copy(v, f.mysqlVars)
	return &agentv1.MySQLVariablesResponse{Values: v, MemoryMb: 8192}, nil
}
