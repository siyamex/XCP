package agentrpc

import (
	"context"
	"slices"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// MySQLProcesses implements agentv1.AgentServiceServer.
func (s *Server) MySQLProcesses(ctx context.Context, _ *agentv1.MySQLProcessesRequest) (*agentv1.MySQLProcessesResponse, error) {
	ps, err := s.MySQL.Processes(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.MySQLProcessesResponse{}
	for _, p := range ps {
		out.Processes = append(out.Processes, &agentv1.MySQLProcess{
			Id: p.ID, User: p.User, Host: p.Host, Db: p.DB, Command: p.Command, State: p.State, Info: p.Info, TimeSec: p.TimeSec,
		})
	}
	return out, nil
}

// MySQLKill implements agentv1.AgentServiceServer.
func (s *Server) MySQLKill(ctx context.Context, req *agentv1.MySQLKillRequest) (*agentv1.MySQLKillResponse, error) {
	if err := s.MySQL.KillProcess(ctx, req.GetId(), req.GetQueryOnly()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLKillResponse{}, nil
}

// MySQLSlowLog implements agentv1.AgentServiceServer.
func (s *Server) MySQLSlowLog(ctx context.Context, _ *agentv1.MySQLSlowLogRequest) (*agentv1.MySQLSlowLogResponse, error) {
	l, err := s.MySQL.SlowLog(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.MySQLSlowLogResponse{Enabled: l.Enabled, File: l.File, LongQueryTime: l.LongQueryTime, Missing: l.Missing}
	for _, e := range l.Entries {
		out.Entries = append(out.Entries, &agentv1.MySQLSlowQuery{
			At: e.At, User: e.User, Host: e.Host, Db: e.DB, QueryTime: e.QueryTime, LockTime: e.LockTime, RowsSent: e.RowsSent, RowsExamined: e.RowsExamined, Sql: e.SQL,
		})
	}
	return out, nil
}

// SetMySQLProcesses makes the fake MariaDB have these connections.
func (f *Fake) SetMySQLProcesses(ps ...*agentv1.MySQLProcess) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mysqlProcs = ps
}

// SetMySQLSlowLog makes the fake MariaDB have this slow query log.
func (f *Fake) SetMySQLSlowLog(l *agentv1.MySQLSlowLogResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mysqlSlow = l
}

// MySQLProcesses implements Client.
func (f *Fake) MySQLProcesses(_ context.Context, _ *agentv1.MySQLProcessesRequest, _ ...grpc.CallOption) (*agentv1.MySQLProcessesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &agentv1.MySQLProcessesResponse{Processes: slices.Clone(f.mysqlProcs)}, nil
}

// MySQLKill implements Client: the connection is gone, unless it is the server's.
func (f *Fake) MySQLKill(_ context.Context, req *agentv1.MySQLKillRequest, _ ...grpc.CallOption) (*agentv1.MySQLKillResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.mysqlProcs, func(p *agentv1.MySQLProcess) bool { return p.GetId() == req.GetId() })
	if i < 0 {
		return nil, fakeInvalid(agent.ErrNoProcess(req.GetId()))
	}
	if err := agent.CheckKillable(f.mysqlProcs[i].GetUser()); err != nil {
		return nil, fakeInvalid(err)
	}
	f.record("MySQLKill %d query=%t", req.GetId(), req.GetQueryOnly())
	if req.GetQueryOnly() {
		f.mysqlProcs[i] = &agentv1.MySQLProcess{Id: req.GetId(), User: f.mysqlProcs[i].GetUser(), Host: f.mysqlProcs[i].GetHost(), Command: "Sleep"}
	} else {
		f.mysqlProcs = slices.Delete(f.mysqlProcs, i, i+1)
	}
	return &agentv1.MySQLKillResponse{}, nil
}

// MySQLSlowLog implements Client.
func (f *Fake) MySQLSlowLog(_ context.Context, _ *agentv1.MySQLSlowLogRequest, _ ...grpc.CallOption) (*agentv1.MySQLSlowLogResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mysqlSlow == nil {
		return &agentv1.MySQLSlowLogResponse{}, nil
	}
	return f.mysqlSlow, nil
}
