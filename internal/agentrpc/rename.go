package agentrpc

import (
	"context"
	"slices"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// AccountRename implements agentv1.AgentServiceServer.
func (s *Server) AccountRename(ctx context.Context, req *agentv1.AccountRenameRequest) (*agentv1.AccountRenameResponse, error) {
	ok, err := s.Accounts.Rename(ctx, req.GetOldUsername(), req.GetNewUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AccountRenameResponse{Renamed: ok}, nil
}

// BackupRenameFiles implements agentv1.AgentServiceServer.
func (s *Server) BackupRenameFiles(_ context.Context, req *agentv1.BackupRenameFilesRequest) (*agentv1.BackupRenameFilesResponse, error) {
	n, err := s.Backups.RenameFiles(req.GetOldUsername(), req.GetNewUsername(), req.GetFiles())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.BackupRenameFilesResponse{Moved: int32(n)}, nil //nolint:gosec // G115: a count
}

// AccountRename implements Client: it records the call and keeps the new name in the fake's list of renamed accounts.
func (f *Fake) AccountRename(_ context.Context, req *agentv1.AccountRenameRequest, _ ...grpc.CallOption) (*agentv1.AccountRenameResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.GetOldUsername() == req.GetNewUsername() {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	f.record("AccountRename %s -> %s", req.GetOldUsername(), req.GetNewUsername())
	return &agentv1.AccountRenameResponse{Renamed: true}, nil
}

// BackupRenameFiles implements Client: it moves the fake's stored backups.
func (f *Fake) BackupRenameFiles(_ context.Context, req *agentv1.BackupRenameFilesRequest, _ ...grpc.CallOption) (*agentv1.BackupRenameFilesResponse, error) {
	f.backups.mu.Lock()
	defer f.backups.mu.Unlock()
	f.recordf("BackupRenameFiles %s -> %s (%d)", req.GetOldUsername(), req.GetNewUsername(), len(req.GetFiles()))
	n := 0
	for name, data := range f.backups.files[req.GetOldUsername()] {
		if !slices.Contains(req.GetFiles(), name) {
			continue
		}
		if f.backups.files[req.GetNewUsername()] == nil {
			f.backups.files[req.GetNewUsername()] = map[string][]byte{}
		}
		f.backups.files[req.GetNewUsername()][req.GetNewUsername()+name[len(req.GetOldUsername()):]] = data
		delete(f.backups.files[req.GetOldUsername()], name)
		n++
	}
	return &agentv1.BackupRenameFilesResponse{Moved: int32(n)}, nil //nolint:gosec // G115: a count
}

// PutBackup stores a backup file of an account in the fake, for tests.
func (f *Fake) PutBackup(username, file string, data []byte) {
	f.backups.mu.Lock()
	defer f.backups.mu.Unlock()
	if f.backups.files == nil {
		f.backups.files = map[string]map[string][]byte{}
	}
	if f.backups.files[username] == nil {
		f.backups.files[username] = map[string][]byte{}
	}
	f.backups.files[username][file] = data
}
