package agentrpc

import (
	"context"
	"slices"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

func shellFrom(s agentv1.Shell) agent.Shell {
	switch s {
	case agentv1.Shell_SHELL_JAILED:
		return agent.ShellJailed
	case agentv1.Shell_SHELL_FULL:
		return agent.ShellFull
	}
	return agent.ShellNone
}

func limitsFrom(l *agentv1.ResourceLimits) agent.Limits {
	if l == nil {
		return agent.Limits{}
	}
	return agent.Limits{CPUPercent: l.CpuPercent, MemoryMB: l.MemoryMb, Tasks: l.Tasks, DiskMB: l.DiskMb, Inodes: l.Inodes, IOMBps: l.IoMbps}
}

// AccountEnsure implements agentv1.AgentServiceServer.
func (s *Server) AccountEnsure(ctx context.Context, req *agentv1.AccountEnsureRequest) (*agentv1.AccountEnsureResponse, error) {
	res, err := s.Accounts.Ensure(ctx, req.GetUsername(), req.GetUid(), shellFrom(req.GetShell()), limitsFrom(req.GetLimits()), req.GetPrimaryDomain(), req.GetSkeleton())
	if err != nil {
		return nil, s.toStatus(err)
	}
	if err := s.Accounts.SetCompilerMember(ctx, req.GetUsername(), req.GetCompilers()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AccountEnsureResponse{Created: res.Created, QuotaApplied: res.QuotaApplied, Home: res.Home}, nil
}

// AccountSetSuspended implements agentv1.AgentServiceServer.
func (s *Server) AccountSetSuspended(ctx context.Context, req *agentv1.AccountSetSuspendedRequest) (*agentv1.AccountSetSuspendedResponse, error) {
	if err := s.Accounts.SetSuspended(ctx, req.GetUsername(), req.GetSuspended(), shellFrom(req.GetShell())); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AccountSetSuspendedResponse{}, nil
}

// SSHKeysApply implements agentv1.AgentServiceServer.
func (s *Server) SSHKeysApply(ctx context.Context, req *agentv1.SSHKeysApplyRequest) (*agentv1.SSHKeysApplyResponse, error) {
	changed, err := s.Accounts.ApplySSHKeys(ctx, req.GetUsername(), req.GetKeys())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.SSHKeysApplyResponse{Changed: changed}, nil
}

// SSHKeysApply implements Client.
func (f *Fake) SSHKeysApply(_ context.Context, req *agentv1.SSHKeysApplyRequest, _ ...grpc.CallOption) (*agentv1.SSHKeysApplyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("SSHKeysApply %s (%d keys)", req.GetUsername(), len(req.GetKeys()))
	for _, k := range req.GetKeys() {
		if _, _, err := agent.CleanSSHKey(k); err != nil {
			return nil, fakeInvalid(err)
		}
	}
	if f.sshKeys == nil {
		f.sshKeys = map[string][]string{}
	}
	f.sshKeys[req.GetUsername()] = slices.Clone(req.GetKeys())
	return &agentv1.SSHKeysApplyResponse{Changed: true}, nil
}

// SSHKeys returns the keys the fake agent wrote for an account, for tests.
func (f *Fake) SSHKeys(username string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sshKeys[username])
}

// AccountDelete implements agentv1.AgentServiceServer.
func (s *Server) AccountDelete(ctx context.Context, req *agentv1.AccountDeleteRequest) (*agentv1.AccountDeleteResponse, error) {
	deleted, err := s.Accounts.Delete(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AccountDeleteResponse{Deleted: deleted}, nil
}

// fakeUsers is the fake agent's view of Linux users.
type fakeUsers struct {
	mu    sync.Mutex
	users map[string]FakeUser
}

// FakeUser is a Linux user as the fake agent remembers it.
type FakeUser struct {
	UID       uint32
	Shell     agentv1.Shell
	Suspended bool
	Limits    agent.Limits
	Skeleton  []byte // what its home was created with
	Compilers bool   // in xcp-compilers
}

// User returns the fake Linux user, for tests.
func (f *Fake) User(name string) (FakeUser, bool) {
	f.accounts.mu.Lock()
	defer f.accounts.mu.Unlock()
	u, ok := f.accounts.users[name]
	return u, ok
}

func notOurs() error { return status.Error(codes.FailedPrecondition, agent.ErrNotOurUser.Error()) }

// AccountEnsure implements Client.
func (f *Fake) AccountEnsure(_ context.Context, req *agentv1.AccountEnsureRequest, _ ...grpc.CallOption) (*agentv1.AccountEnsureResponse, error) {
	f.mu.Lock()
	f.record("AccountEnsure %s uid=%d", req.GetUsername(), req.GetUid())
	f.mu.Unlock()
	if err := agent.CheckAccount(req.GetUsername(), req.GetUid(), req.GetPrimaryDomain()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.accounts.mu.Lock()
	defer f.accounts.mu.Unlock()
	if f.accounts.users == nil {
		f.accounts.users = map[string]FakeUser{}
	}
	u, exists := f.accounts.users[req.GetUsername()]
	if exists && u.UID != req.GetUid() {
		return nil, notOurs()
	}
	for name, other := range f.accounts.users {
		if other.UID == req.GetUid() && name != req.GetUsername() {
			return nil, notOurs()
		}
	}
	u.UID, u.Shell, u.Limits, u.Compilers = req.GetUid(), req.GetShell(), limitsFrom(req.GetLimits()), req.GetCompilers()
	if !exists {
		u.Skeleton = slices.Clone(req.GetSkeleton())
	}
	f.accounts.users[req.GetUsername()] = u
	return &agentv1.AccountEnsureResponse{Created: !exists, Home: "/home/" + req.GetUsername()}, nil
}

// AccountSetSuspended implements Client.
func (f *Fake) AccountSetSuspended(_ context.Context, req *agentv1.AccountSetSuspendedRequest, _ ...grpc.CallOption) (*agentv1.AccountSetSuspendedResponse, error) {
	f.mu.Lock()
	f.record("AccountSetSuspended %s %v", req.GetUsername(), req.GetSuspended())
	f.mu.Unlock()
	f.accounts.mu.Lock()
	defer f.accounts.mu.Unlock()
	u, ok := f.accounts.users[req.GetUsername()]
	if !ok {
		return nil, notOurs()
	}
	u.Suspended = req.GetSuspended()
	if !u.Suspended {
		u.Shell = req.GetShell()
	}
	f.accounts.users[req.GetUsername()] = u
	return &agentv1.AccountSetSuspendedResponse{}, nil
}

// AccountDelete implements Client.
func (f *Fake) AccountDelete(_ context.Context, req *agentv1.AccountDeleteRequest, _ ...grpc.CallOption) (*agentv1.AccountDeleteResponse, error) {
	f.mu.Lock()
	f.record("AccountDelete %s", req.GetUsername())
	f.mu.Unlock()
	f.accounts.mu.Lock()
	defer f.accounts.mu.Unlock()
	_, ok := f.accounts.users[req.GetUsername()]
	delete(f.accounts.users, req.GetUsername())
	return &agentv1.AccountDeleteResponse{Deleted: ok}, nil
}

// UserHelperStart implements agentv1.AgentServiceServer.
func (s *Server) UserHelperStart(ctx context.Context, req *agentv1.UserHelperStartRequest) (*agentv1.UserHelperStartResponse, error) {
	if req.GetRoot() {
		if err := s.Accounts.StartRootTerminal(ctx); err != nil {
			return nil, s.toStatus(err)
		}
		return &agentv1.UserHelperStartResponse{Socket: agent.RootTerminalSocket}, nil
	}
	if err := s.Accounts.StartUserHelper(ctx, req.GetUsername(), req.GetTerminal()); err != nil {
		return nil, s.toStatus(err)
	}
	if req.GetTerminal() {
		return &agentv1.UserHelperStartResponse{Socket: agent.UserTerminalSocket(req.GetUsername())}, nil
	}
	return &agentv1.UserHelperStartResponse{Socket: agent.UserHelperSocket(req.GetUsername())}, nil
}

// UserHelperStart implements Client. The fake agent has no helper; tests
// use their own socket.
func (f *Fake) UserHelperStart(_ context.Context, req *agentv1.UserHelperStartRequest, _ ...grpc.CallOption) (*agentv1.UserHelperStartResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.GetRoot() {
		f.record("UserHelperStart root terminal")
		return &agentv1.UserHelperStartResponse{Socket: agent.RootTerminalSocket}, nil
	}
	if req.GetTerminal() {
		f.record("UserHelperStart %s terminal", req.GetUsername())
		return &agentv1.UserHelperStartResponse{Socket: agent.UserTerminalSocket(req.GetUsername())}, nil
	}
	f.record("UserHelperStart %s", req.GetUsername())
	return &agentv1.UserHelperStartResponse{Socket: agent.UserHelperSocket(req.GetUsername())}, nil
}
