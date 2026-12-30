package agentrpc

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// PostgreSQL (ADM-DB-07, USR-DB-08, ADR-0058).

func pgStatus(st agent.PGStatus) *agentv1.PGStatusResponse {
	return &agentv1.PGStatusResponse{Installed: st.Installed, Enabled: st.Enabled, Running: st.Running, Version: st.Version}
}

// PGStatus implements agentv1.AgentServiceServer.
func (s *Server) PGStatus(ctx context.Context, _ *agentv1.PGStatusRequest) (*agentv1.PGStatusResponse, error) {
	st, err := s.PostgreSQL.Status(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	return pgStatus(st), nil
}

// PGSetEnabled implements agentv1.AgentServiceServer.
func (s *Server) PGSetEnabled(ctx context.Context, req *agentv1.PGSetEnabledRequest) (*agentv1.PGStatusResponse, error) {
	st, err := s.PostgreSQL.SetEnabled(ctx, req.GetEnabled())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return pgStatus(st), nil
}

// PGAccountFrom converts a request to the agent's type.
func PGAccountFrom(req *agentv1.PGAccountApplyRequest) agent.PGAccount {
	a := agent.PGAccount{Username: req.GetUsername(), Databases: req.GetDatabases(), IDs: req.GetDatabaseIds(), Locked: req.GetLocked()}
	for _, u := range req.GetUsers() {
		pu := agent.PGUser{Name: u.GetName(), Verifier: u.GetVerifier()}
		for _, g := range u.GetGrants() {
			pu.Grants = append(pu.Grants, agent.PGGrant{Database: g.GetDatabase(), ReadOnly: g.GetReadOnly()})
		}
		a.Users = append(a.Users, pu)
	}
	return a
}

// PGAccountApply implements agentv1.AgentServiceServer.
func (s *Server) PGAccountApply(ctx context.Context, req *agentv1.PGAccountApplyRequest) (*agentv1.PGAccountApplyResponse, error) {
	if err := s.PostgreSQL.ApplyAccount(ctx, PGAccountFrom(req)); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.PGAccountApplyResponse{}, nil
}

// PGAccountRemove implements agentv1.AgentServiceServer.
func (s *Server) PGAccountRemove(ctx context.Context, req *agentv1.PGAccountRemoveRequest) (*agentv1.MySQLAccountRemoveResponse, error) {
	dbs, users, err := s.PostgreSQL.RemoveAccount(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLAccountRemoveResponse{Databases: uint32(dbs), Users: uint32(users)}, nil //nolint:gosec // G115: counts of one account
}

// PGDatabaseSizes implements agentv1.AgentServiceServer.
func (s *Server) PGDatabaseSizes(ctx context.Context, req *agentv1.PGDatabaseSizesRequest) (*agentv1.MySQLDatabaseSizesResponse, error) {
	sizes, err := s.PostgreSQL.DatabaseSizes(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLDatabaseSizesResponse{Sizes: sizes}, nil
}

// PGSignon implements agentv1.AgentServiceServer.
func (s *Server) PGSignon(ctx context.Context, req *agentv1.PGSignonRequest) (*agentv1.MySQLSignonResponse, error) {
	ticket, err := s.PostgreSQL.Signon(ctx, req.GetUsername(), req.GetDatabases())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLSignonResponse{Ticket: ticket}, nil
}

// PGDatabaseDrop implements agentv1.AgentServiceServer.
func (s *Server) PGDatabaseDrop(ctx context.Context, req *agentv1.PGDatabaseDropRequest) (*agentv1.MySQLDatabaseDropResponse, error) {
	dropped, err := s.PostgreSQL.DropDatabase(ctx, req.GetUsername(), req.GetDatabase())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLDatabaseDropResponse{Dropped: dropped}, nil
}

// PGDatabaseRename implements agentv1.AgentServiceServer.
func (s *Server) PGDatabaseRename(ctx context.Context, req *agentv1.PGDatabaseRenameRequest) (*agentv1.MySQLDatabaseRenameResponse, error) {
	if err := s.PostgreSQL.RenameDatabase(ctx, req.GetUsername(), req.GetFrom(), req.GetTo()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLDatabaseRenameResponse{}, nil
}

// fakePG is the fake's PostgreSQL: off until PGSetEnabled.
type fakePG struct {
	mu       sync.Mutex
	on       bool
	accounts map[string]*agentv1.PGAccountApplyRequest
	dbs      map[string]map[string]bool // username -> databases
}

var errPGOff = status.Error(codes.NotFound, "service not installed: PostgreSQL is off")

func (f *fakePG) dbsOf(username string) map[string]bool {
	if f.dbs == nil {
		f.dbs = map[string]map[string]bool{}
	}
	if f.dbs[username] == nil {
		f.dbs[username] = map[string]bool{}
	}
	return f.dbs[username]
}

// PGStatus implements Client.
func (f *Fake) PGStatus(context.Context, *agentv1.PGStatusRequest, ...grpc.CallOption) (*agentv1.PGStatusResponse, error) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	return &agentv1.PGStatusResponse{Installed: true, Enabled: f.pg.on, Running: f.pg.on, Version: "16"}, nil
}

// PGSetEnabled implements Client.
func (f *Fake) PGSetEnabled(_ context.Context, req *agentv1.PGSetEnabledRequest, _ ...grpc.CallOption) (*agentv1.PGStatusResponse, error) {
	f.recordf("PGSetEnabled %v", req.GetEnabled())
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	f.pg.on = req.GetEnabled()
	return &agentv1.PGStatusResponse{Installed: true, Enabled: f.pg.on, Running: f.pg.on, Version: "16"}, nil
}

// PGAccountApply implements Client: it checks the request as the agent does.
func (f *Fake) PGAccountApply(_ context.Context, req *agentv1.PGAccountApplyRequest, _ ...grpc.CallOption) (*agentv1.PGAccountApplyResponse, error) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	if !f.pg.on {
		return nil, errPGOff
	}
	if err := agent.CheckPGAccount(PGAccountFrom(req)); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.recordf("PGAccountApply %s", req.GetUsername())
	if f.pg.accounts == nil {
		f.pg.accounts = map[string]*agentv1.PGAccountApplyRequest{}
	}
	f.pg.accounts[req.GetUsername()] = req
	for _, d := range req.GetDatabases() {
		f.pg.dbsOf(req.GetUsername())[d] = true
	}
	return &agentv1.PGAccountApplyResponse{}, nil
}

// PGAccount returns the last PostgreSQL state applied for an account and
// the databases it has (tests).
func (f *Fake) PGAccount(username string) (*agentv1.PGAccountApplyRequest, []string) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	return f.pg.accounts[username], slices.Sorted(maps.Keys(f.pg.dbsOf(username)))
}

// PGAccountRemove implements Client.
func (f *Fake) PGAccountRemove(_ context.Context, req *agentv1.PGAccountRemoveRequest, _ ...grpc.CallOption) (*agentv1.MySQLAccountRemoveResponse, error) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	if !f.pg.on {
		return nil, errPGOff
	}
	f.recordf("PGAccountRemove %s", req.GetUsername())
	n := len(f.pg.dbsOf(req.GetUsername()))
	delete(f.pg.dbs, req.GetUsername())
	delete(f.pg.accounts, req.GetUsername())
	return &agentv1.MySQLAccountRemoveResponse{Databases: uint32(n)}, nil //nolint:gosec // G115: small counts
}

// PGDatabaseSizes implements Client: every database is empty.
func (f *Fake) PGDatabaseSizes(_ context.Context, req *agentv1.PGDatabaseSizesRequest, _ ...grpc.CallOption) (*agentv1.MySQLDatabaseSizesResponse, error) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	if !f.pg.on {
		return nil, errPGOff
	}
	sizes := map[string]int64{}
	for d := range f.pg.dbsOf(req.GetUsername()) {
		sizes[d] = 0
	}
	return &agentv1.MySQLDatabaseSizesResponse{Sizes: sizes}, nil
}

// PGSignon implements Client.
func (f *Fake) PGSignon(_ context.Context, req *agentv1.PGSignonRequest, _ ...grpc.CallOption) (*agentv1.MySQLSignonResponse, error) {
	f.recordf("PGSignon %s %s", req.GetUsername(), strings.Join(req.GetDatabases(), ","))
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	if !f.pg.on {
		return nil, errPGOff
	}
	return &agentv1.MySQLSignonResponse{Ticket: strings.Repeat("a", 64)}, nil
}

// PGDatabaseDrop implements Client.
func (f *Fake) PGDatabaseDrop(_ context.Context, req *agentv1.PGDatabaseDropRequest, _ ...grpc.CallOption) (*agentv1.MySQLDatabaseDropResponse, error) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	if !f.pg.on {
		return nil, errPGOff
	}
	f.recordf("PGDatabaseDrop %s", req.GetDatabase())
	dbs := f.pg.dbsOf(req.GetUsername())
	had := dbs[req.GetDatabase()]
	delete(dbs, req.GetDatabase())
	return &agentv1.MySQLDatabaseDropResponse{Dropped: had}, nil
}

// PGDatabaseRename implements Client.
func (f *Fake) PGDatabaseRename(_ context.Context, req *agentv1.PGDatabaseRenameRequest, _ ...grpc.CallOption) (*agentv1.MySQLDatabaseRenameResponse, error) {
	f.pg.mu.Lock()
	defer f.pg.mu.Unlock()
	if !f.pg.on {
		return nil, errPGOff
	}
	dbs := f.pg.dbsOf(req.GetUsername())
	if !dbs[req.GetFrom()] || dbs[req.GetTo()] {
		return nil, status.Error(codes.InvalidArgument, "cannot rename "+req.GetFrom()+" to "+req.GetTo())
	}
	delete(dbs, req.GetFrom())
	dbs[req.GetTo()] = true
	f.recordf("PGDatabaseRename %s %s", req.GetFrom(), req.GetTo())
	return &agentv1.MySQLDatabaseRenameResponse{}, nil
}
