package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/validate"
)

// Getting backups into the import folder (ADM-MIG-06): in chunks from the
// browser, or downloaded from an address by a job.

// JobFetch downloads a backup.
const JobFetch = "import.fetch"

// ChunkMax is the largest chunk of an upload.
const ChunkMax = agent.ImportChunkMax

func refused(err error, field string) error {
	if status.Code(err) == codes.InvalidArgument {
		return &validate.Error{Field: field, Code: validate.CodeFormat, Message: strings.TrimPrefix(status.Convert(err).Message(), agent.ErrInvalidRequest.Error()+": ")}
	}
	return err
}

func (s *Service) record(ctx context.Context, c auth.Client, p *auth.Principal, action string, details map[string]any) {
	_ = s.audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "import_file", Details: details, ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	})
}

// StartUpload returns the ID of a new upload.
func (s *Service) StartUpload(p *auth.Principal) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	return ids.New(), nil
}

// WriteUpload adds a chunk at offset and returns the upload's size.
func (s *Service) WriteUpload(ctx context.Context, p *auth.Principal, id string, offset int64, data []byte) (int64, error) {
	if err := admin(p); err != nil {
		return 0, err
	}
	r, err := s.agent.ImportUploadWrite(ctx, &agentv1.ImportUploadWriteRequest{Id: id, Offset: offset, Data: data})
	if err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return 0, apperr.NewConflict("bad_offset", strings.TrimPrefix(status.Convert(err).Message(), agent.ErrInvalidRequest.Error()+": "))
		}
		return 0, err
	}
	return r.GetSize(), nil
}

// FinishUpload names a complete upload.
func (s *Service) FinishUpload(ctx context.Context, c auth.Client, p *auth.Principal, id, name string) (int64, error) {
	if err := admin(p); err != nil {
		return 0, err
	}
	r, err := s.agent.ImportUploadFinish(ctx, &agentv1.ImportUploadFinishRequest{Id: id, Name: name})
	if err != nil {
		return 0, refused(err, "name")
	}
	s.record(ctx, c, p, "import.upload", map[string]any{"file": name, "size": r.GetSize()})
	return r.GetSize(), nil
}

// AbortUpload drops an upload.
func (s *Service) AbortUpload(ctx context.Context, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	_, err := s.agent.ImportUploadAbort(ctx, &agentv1.ImportUploadAbortRequest{Id: id})
	return refused(err, "id")
}

type fetchPayload struct {
	URL  string `json:"url"`
	Name string `json:"name"`
}

// Fetch queues downloading a backup into the import folder.
func (s *Service) Fetch(ctx context.Context, c auth.Client, p *auth.Principal, url, name string) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	if err := agent.CheckFetchURL(url); err != nil {
		return "", &validate.Error{Field: "url", Code: validate.CodeFormat, Message: "an http or https address"}
	}
	if err := agent.CheckImportFile(name); err != nil {
		return "", &validate.Error{Field: "name", Code: validate.CodeFormat, Message: "a name ending in .tar.gz, .tgz, .tar.zst or .tar"}
	}
	id, err := s.jobs.Enqueue(ctx, JobFetch, fetchPayload{URL: url, Name: name}, jobs.EnqueueOptions{MaxAttempts: 1, CreatedBy: p.Login.ID})
	if err != nil {
		return "", err
	}
	// The address may hold a token: only its host is recorded.
	host := url
	if i := strings.Index(url, "://"); i >= 0 {
		host, _, _ = strings.Cut(url[i+3:], "/")
	}
	s.record(ctx, c, p, "import.fetch", map[string]any{"file": name, "host": host})
	return id, nil
}

func (s *Service) fetchJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p fetchPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.URL == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload"))
	}
	r.Logf("downloading %s", p.Name)
	res, err := s.agent.ImportFetch(ctx, &agentv1.ImportFetchRequest{Url: p.URL, Name: p.Name})
	if err != nil {
		return nil, jobs.Permanent(fmt.Errorf("%s", status.Convert(err).Message()))
	}
	return map[string]any{"file": p.Name, "size": res.GetSize()}, nil
}

// DeleteFile removes a backup from the import folder.
func (s *Service) DeleteFile(ctx context.Context, c auth.Client, p *auth.Principal, name string) error {
	if err := admin(p); err != nil {
		return err
	}
	if _, err := s.agent.ImportDelete(ctx, &agentv1.ImportFileRequest{File: name}); err != nil {
		return refused(err, "name")
	}
	s.record(ctx, c, p, "import.delete", map[string]any{"file": name})
	return nil
}
