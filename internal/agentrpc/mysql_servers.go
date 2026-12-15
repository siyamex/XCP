package agentrpc

import (
	"context"
	"slices"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

func serverFrom(p *agentv1.MySQLServerProfile) agent.MySQLServer {
	return agent.MySQLServer{ID: p.GetId(), Host: p.GetHost(), Port: int(p.GetPort()), User: p.GetUser(), Password: p.GetPassword(), CA: p.GetCa(), ClientHost: p.GetClientHost()}
}

// MySQLServersApply implements agentv1.AgentServiceServer.
func (s *Server) MySQLServersApply(_ context.Context, req *agentv1.MySQLServersApplyRequest) (*agentv1.MySQLServersApplyResponse, error) {
	list := make([]agent.MySQLServer, 0, len(req.GetServers()))
	for _, p := range req.GetServers() {
		list = append(list, serverFrom(p))
	}
	if err := s.MySQL.SetServers(list); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLServersApplyResponse{}, nil
}

// MySQLServerTest implements agentv1.AgentServiceServer.
func (s *Server) MySQLServerTest(ctx context.Context, req *agentv1.MySQLServerTestRequest) (*agentv1.MySQLServerTestResponse, error) {
	v, err := s.MySQL.TestServer(ctx, serverFrom(req.GetServer()))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLServerTestResponse{Version: v}, nil
}

// MySQLServersApply implements Client: the profiles are remembered.
func (f *Fake) MySQLServersApply(_ context.Context, req *agentv1.MySQLServersApplyRequest, _ ...grpc.CallOption) (*agentv1.MySQLServersApplyResponse, error) {
	var ids []string
	for _, p := range req.GetServers() {
		if err := agent.CheckMySQLServer(serverFrom(p)); err != nil {
			return nil, fakeInvalid(err)
		}
		ids = append(ids, p.GetId())
	}
	slices.Sort(ids)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mysqlServers = ids
	f.record("MySQLServersApply %v", ids)
	return &agentv1.MySQLServersApplyResponse{}, nil
}

// MySQLServerTest implements Client: a profile whose host is refuse.example is refused.
func (f *Fake) MySQLServerTest(_ context.Context, req *agentv1.MySQLServerTestRequest, _ ...grpc.CallOption) (*agentv1.MySQLServerTestResponse, error) {
	p := req.GetServer()
	if err := agent.CheckMySQLServer(serverFrom(p)); err != nil {
		return nil, fakeInvalid(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("MySQLServerTest %s", p.GetHost())
	if p.GetHost() == "refuse.example" {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	return &agentv1.MySQLServerTestResponse{Version: "10.11.8-MariaDB-fake"}, nil
}

// MySQLServerIDs are the profiles the Fake was last given.
func (f *Fake) MySQLServerIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.mysqlServers)
}
