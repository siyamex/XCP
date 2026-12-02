package agentrpc

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// Getting backups into the import folder (ADM-MIG-06).

// ImportUploadWrite implements agentv1.AgentServiceServer. On a refusal the
// message says how far the upload got.
func (s *Server) ImportUploadWrite(_ context.Context, req *agentv1.ImportUploadWriteRequest) (*agentv1.ImportUploadResponse, error) {
	n, err := s.Accounts.ImportUploadWrite(req.GetId(), req.GetOffset(), req.GetData())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ImportUploadResponse{Size: n}, nil
}

// ImportUploadFinish implements agentv1.AgentServiceServer.
func (s *Server) ImportUploadFinish(_ context.Context, req *agentv1.ImportUploadFinishRequest) (*agentv1.ImportUploadResponse, error) {
	n, err := s.Accounts.ImportUploadFinish(req.GetId(), req.GetName())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ImportUploadResponse{Size: n}, nil
}

// ImportUploadAbort implements agentv1.AgentServiceServer.
func (s *Server) ImportUploadAbort(_ context.Context, req *agentv1.ImportUploadAbortRequest) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.ImportUploadAbort(req.GetId()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// ImportFetch implements agentv1.AgentServiceServer.
func (s *Server) ImportFetch(ctx context.Context, req *agentv1.ImportFetchRequest) (*agentv1.ImportUploadResponse, error) {
	n, err := s.Accounts.ImportFetch(ctx, req.GetUrl(), req.GetName())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ImportUploadResponse{Size: n}, nil
}

// ImportDelete implements agentv1.AgentServiceServer.
func (s *Server) ImportDelete(_ context.Context, req *agentv1.ImportFileRequest) (*agentv1.AppsApplyResponse, error) {
	if err := s.Accounts.ImportDelete(req.GetFile()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.AppsApplyResponse{}, nil
}

// The fake keeps uploads in memory and puts finished ones in its import folder.

func (f *Fake) uploadsOf() map[string][]byte {
	if f.imports.uploads == nil {
		f.imports.uploads = map[string][]byte{}
	}
	return f.imports.uploads
}

// ImportUploadWrite implements Client.
func (f *Fake) ImportUploadWrite(_ context.Context, req *agentv1.ImportUploadWriteRequest, _ ...grpc.CallOption) (*agentv1.ImportUploadResponse, error) {
	f.imports.mu.Lock()
	defer f.imports.mu.Unlock()
	u := f.uploadsOf()
	if int64(len(u[req.GetId()])) != req.GetOffset() {
		return nil, status.Errorf(codes.InvalidArgument, "invalid request: the upload has %d bytes", len(u[req.GetId()]))
	}
	u[req.GetId()] = append(u[req.GetId()], req.GetData()...)
	return &agentv1.ImportUploadResponse{Size: int64(len(u[req.GetId()]))}, nil
}

// ImportUploadFinish implements Client.
func (f *Fake) ImportUploadFinish(_ context.Context, req *agentv1.ImportUploadFinishRequest, _ ...grpc.CallOption) (*agentv1.ImportUploadResponse, error) {
	if err := agent.CheckImportFile(req.GetName()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	f.imports.mu.Lock()
	u := f.uploadsOf()
	data, ok := u[req.GetId()]
	delete(u, req.GetId())
	f.imports.mu.Unlock()
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "invalid request: nothing was uploaded")
	}
	f.AddImport(req.GetName(), &agentv1.CPManifest{Source: agent.SourceCPanel, User: "uploaded", MainDomain: "uploaded.example"})
	f.recordf("ImportUploadFinish %s %d", req.GetName(), len(data))
	return &agentv1.ImportUploadResponse{Size: int64(len(data))}, nil
}

// ImportUploadAbort implements Client.
func (f *Fake) ImportUploadAbort(_ context.Context, req *agentv1.ImportUploadAbortRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	f.imports.mu.Lock()
	defer f.imports.mu.Unlock()
	delete(f.uploadsOf(), req.GetId())
	return &agentv1.AppsApplyResponse{}, nil
}

// ImportFetch implements Client: addresses on "fail" are not found.
func (f *Fake) ImportFetch(_ context.Context, req *agentv1.ImportFetchRequest, _ ...grpc.CallOption) (*agentv1.ImportUploadResponse, error) {
	if err := agent.CheckFetchURL(req.GetUrl()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if strings.Contains(req.GetUrl(), "fail") {
		return nil, status.Error(codes.Internal, "download: 404 Not Found")
	}
	f.AddImport(req.GetName(), &agentv1.CPManifest{Source: agent.SourceCPanel, User: "fetched", MainDomain: "fetched.example"})
	f.recordf("ImportFetch %s %s", req.GetUrl(), req.GetName())
	return &agentv1.ImportUploadResponse{Size: 100}, nil
}

// ImportDelete implements Client.
func (f *Fake) ImportDelete(_ context.Context, req *agentv1.ImportFileRequest, _ ...grpc.CallOption) (*agentv1.AppsApplyResponse, error) {
	f.imports.mu.Lock()
	defer f.imports.mu.Unlock()
	if _, ok := f.imports.files[req.GetFile()]; !ok {
		return nil, status.Error(codes.InvalidArgument, "invalid request: no backup "+req.GetFile())
	}
	delete(f.imports.files, req.GetFile())
	return &agentv1.AppsApplyResponse{}, nil
}
