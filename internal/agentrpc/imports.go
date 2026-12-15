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

// Importing cPanel backups (ADM-MIG-01, ADR-0062).

// ManifestProto converts a manifest.
func ManifestProto(m agent.CPManifest) *agentv1.CPManifest {
	out := &agentv1.CPManifest{
		Source: m.Source, MainDocRoot: m.MainDocRoot, User: m.User, MainDomain: m.MainDomain, Email: m.Email, Plan: m.Plan, Databases: m.Databases,
		Cron: m.Cron, HomeBytes: m.HomeBytes, Warnings: m.Warnings,
	}
	for _, d := range m.Domains {
		out.Domains = append(out.Domains, &agentv1.CPDomainMsg{Name: d.Name, Kind: d.Kind, DocRoot: d.DocRoot, Parent: d.Parent})
	}
	for _, u := range m.DBUsers {
		pu := &agentv1.CPDBUserMsg{Name: u.Name, Hash: u.Hash}
		for _, g := range u.Grants {
			pu.Grants = append(pu.Grants, &agentv1.CPGrantMsg{Database: g.Database, Privileges: g.Privileges})
		}
		out.DbUsers = append(out.DbUsers, pu)
	}
	for _, b := range m.Mailboxes {
		out.Mailboxes = append(out.Mailboxes, &agentv1.CPMailboxMsg{Domain: b.Domain, Local: b.Local, Hash: b.Hash, QuotaMb: b.QuotaMB})
	}
	for _, fw := range m.Forwarders {
		out.Forwarders = append(out.Forwarders, &agentv1.CPForwarderMsg{Domain: fw.Domain, Local: fw.Local, To: fw.To})
	}
	return out
}

// ImportFiles implements agentv1.AgentServiceServer.
func (s *Server) ImportFiles(context.Context, *agentv1.ImportFilesRequest) (*agentv1.ImportFilesResponse, error) {
	files, err := s.Accounts.ImportFiles()
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.ImportFilesResponse{}
	for _, f := range files {
		out.Files = append(out.Files, &agentv1.ImportFileInfo{Name: f.Name, Size: f.Size, Modified: f.Modified.Unix()})
	}
	return out, nil
}

// ImportInspect implements agentv1.AgentServiceServer.
func (s *Server) ImportInspect(ctx context.Context, req *agentv1.ImportFileRequest) (*agentv1.CPManifest, error) {
	m, err := s.Accounts.InspectImport(ctx, req.GetFile())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return ManifestProto(m), nil
}

// ImportRestoreHome implements agentv1.AgentServiceServer.
func (s *Server) ImportRestoreHome(ctx context.Context, req *agentv1.ImportHomeRequest) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.RestoreImportHome(ctx, req.GetFile(), req.GetSource(), req.GetUsername()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// ImportRestoreDatabase implements agentv1.AgentServiceServer.
func (s *Server) ImportRestoreDatabase(ctx context.Context, req *agentv1.ImportDatabaseRequest) (*agentv1.AppsApplyResponse, error) {
	ctx = agent.WithMySQLServer(ctx, req.GetMysqlServer())
	if err := s.Accounts.RestoreImportDatabase(ctx, s.MySQL, s.Accounts.Run, req.GetFile(), req.GetSource(), req.GetUsername(), req.GetFrom(), req.GetTo()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// fakeImports is the fake's import folder: file -> manifest.
type fakeImports struct {
	mu      sync.Mutex
	files   map[string]*agentv1.CPManifest
	uploads map[string][]byte
}

// AddImport puts a backup with this manifest in the fake's import folder (tests).
func (f *Fake) AddImport(file string, m *agentv1.CPManifest) {
	f.imports.mu.Lock()
	defer f.imports.mu.Unlock()
	if f.imports.files == nil {
		f.imports.files = map[string]*agentv1.CPManifest{}
	}
	f.imports.files[file] = m
}

// ImportFiles implements Client.
func (f *Fake) ImportFiles(context.Context, *agentv1.ImportFilesRequest, ...grpc.CallOption) (*agentv1.ImportFilesResponse, error) {
	f.imports.mu.Lock()
	defer f.imports.mu.Unlock()
	out := &agentv1.ImportFilesResponse{}
	for name := range f.imports.files {
		out.Files = append(out.Files, &agentv1.ImportFileInfo{Name: name, Size: 1024})
	}
	return out, nil
}

func (f *Fake) importOf(file string) (*agentv1.CPManifest, error) {
	f.imports.mu.Lock()
	defer f.imports.mu.Unlock()
	m := f.imports.files[file]
	if m == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request: no such backup")
	}
	return m, nil
}

// ImportInspect implements Client.
func (f *Fake) ImportInspect(_ context.Context, req *agentv1.ImportFileRequest, _ ...grpc.CallOption) (*agentv1.CPManifest, error) {
	return f.importOf(req.GetFile())
}

// ImportRestoreHome implements Client.
func (f *Fake) ImportRestoreHome(_ context.Context, req *agentv1.ImportHomeRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	if _, err := f.importOf(req.GetFile()); err != nil {
		return nil, err
	}
	f.recordf("ImportRestoreHome %s %s %s", req.GetFile(), req.GetUsername(), req.GetSource())
	return &agentv1.AppsApplyResponse{}, nil
}

// ImportRestoreDatabase implements Client.
func (f *Fake) ImportRestoreDatabase(_ context.Context, req *agentv1.ImportDatabaseRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	if _, err := f.importOf(req.GetFile()); err != nil {
		return nil, err
	}
	if err := agent.CheckMySQLName(req.GetUsername(), req.GetTo(), agent.MaxDatabaseName); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.recordf("ImportRestoreDatabase %s %s -> %s", req.GetFile(), req.GetFrom(), req.GetTo())
	return &agentv1.AppsApplyResponse{}, nil
}
