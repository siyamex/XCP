package backups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// JobSystem makes one system backup (ADM-BAK-05).
const JobSystem = "backup.system"

// SystemBackup is the API view of a system backup.
type SystemBackup struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	Status       string     `json:"status"`
	File         string     `json:"file"`
	Size         int64      `json:"size"`
	Files        int        `json:"files"`
	Detail       string     `json:"detail"`
	RemoteStatus string     `json:"remote_status"` // the copy to the schedule's destination: "", running, ok, failed
	RemoteDetail string     `json:"remote_detail"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	JobID        string     `json:"job_id,omitempty"`
}

type systemPayload struct {
	ID string `json:"id"`
}

func systemView(b store.SystemBackup) SystemBackup {
	return SystemBackup{
		ID: b.ID, Kind: b.Kind, Status: b.Status, File: b.File, Size: b.Size, Files: b.Files, Detail: b.Detail,
		RemoteStatus: b.RemoteStatus, RemoteDetail: b.RemoteDetail, CreatedAt: b.CreatedAt, FinishedAt: b.FinishedAt, JobID: b.JobID,
	}
}

// snapshotPath is where the database copy goes for the agent.
func (s *Service) snapshotPath() string {
	if s.SnapshotPath != "" {
		return s.SnapshotPath
	}
	return agent.SystemSnapshot
}

// SystemBackups lists the system backups (admins).
func (s *Service) SystemBackups(ctx context.Context, p *auth.Principal) ([]SystemBackup, error) {
	if err := adminOnly(p); err != nil {
		return nil, err
	}
	bs, err := store.SystemBackups(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	out := make([]SystemBackup, 0, len(bs))
	for _, b := range bs {
		out = append(out, systemView(b))
	}
	return out, nil
}

// startSystem records a system backup and queues its job.
func (s *Service) startSystem(ctx context.Context, tx *sql.Tx, createdBy, kind string) (*store.SystemBackup, error) {
	b := &store.SystemBackup{ID: ids.New(), Kind: kind, Status: store.BackupRunning}
	jobID, err := s.jobs.EnqueueTx(ctx, tx, JobSystem, systemPayload{ID: b.ID}, jobs.EnqueueOptions{LockKey: "system-backup", MaxAttempts: 1, CreatedBy: createdBy})
	if err != nil {
		return nil, err
	}
	b.JobID = jobID
	return b, store.InsertSystemBackup(ctx, tx, b)
}

// CreateSystem starts a system backup now (admins).
func (s *Service) CreateSystem(ctx context.Context, c auth.Client, p *auth.Principal) (SystemBackup, error) {
	if err := adminOnly(p); err != nil {
		return SystemBackup{}, err
	}
	var b *store.SystemBackup
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		bs, err := store.SystemBackups(ctx, tx)
		if err != nil {
			return err
		}
		for _, x := range bs {
			if x.Status == store.BackupRunning {
				return apperr.NewConflict("busy", "a system backup is being made")
			}
		}
		if b, err = s.startSystem(ctx, tx, p.Login.ID, store.BackupManual); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "backup.system.create", "", b.ID, nil))
	})
	if err != nil {
		return SystemBackup{}, err
	}
	return systemView(*b), nil
}

func (s *Service) systemJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p systemPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.ID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	b, err := s.db.SystemBackupByID(ctx, p.ID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "the backup was removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	fail := func(err error) (any, error) {
		b.Status, b.Detail = store.BackupFailed, err.Error()
		if ferr := store.FinishSystemBackup(context.WithoutCancel(ctx), s.db.W, b); ferr != nil {
			return nil, ferr
		}
		return nil, jobs.Permanent(err)
	}
	r.Logf("copying the panel's database")
	if err := s.db.Snapshot(ctx, s.snapshotPath()); err != nil {
		return fail(fmt.Errorf("copy the panel's database: %w", err))
	}
	r.Progress(30)
	res, err := s.agent.BackupCreateSystem(ctx, &agentv1.BackupCreateSystemRequest{})
	if err != nil {
		return fail(err)
	}
	b.Status, b.File, b.Size, b.SHA256, b.Files = store.BackupOK, res.GetFile(), res.GetSize(), res.GetSha256(), int(res.GetFiles())
	if sk := res.GetSkipped(); len(sk) > 0 {
		b.Detail = fmt.Sprintf("%d path(s) could not be read and are not in it: %s", len(sk), strings.Join(sk, "; "))
	}
	if err := store.FinishSystemBackup(ctx, s.db.W, b); err != nil {
		return nil, err
	}
	r.Logf("system backup %s: %d files, %d bytes", b.File, b.Files, b.Size)
	r.Progress(70)
	if b.Kind == store.BackupScheduled {
		sched, err := s.schedule(ctx)
		if err == nil {
			s.pruneSystem(ctx, sched.Keep, r)
			if sched.DestinationID != "" {
				s.copySystem(ctx, b, sched.DestinationID, r)
			}
		}
	}
	return map[string]any{"file": b.File, "size": b.Size, "files": b.Files}, nil
}

// copySystem copies a system backup to a destination; a failure is recorded
// (and alerted), not fatal.
func (s *Service) copySystem(ctx context.Context, b *store.SystemBackup, destID string, r jobs.Reporter) {
	_ = store.SetSystemBackupRemote(ctx, s.db.W, b.ID, store.RemoteRunning, "")
	d, err := s.db.BackupDestinationByID(ctx, destID)
	if err == nil {
		var spec *agentv1.RemoteSpec
		if spec, err = s.spec(d); err == nil {
			_, err = s.agent.BackupRemoteUpload(ctx, &agentv1.BackupRemoteFileRequest{Spec: spec, Username: agent.SystemBackupUser, File: b.File})
		}
	}
	if err != nil {
		r.Logf("copy to the destination: %v", err)
		_ = store.SetSystemBackupRemote(context.WithoutCancel(ctx), s.db.W, b.ID, store.RemoteFailed, err.Error())
		return
	}
	r.Logf("copied to %s", d.Name)
	_ = store.SetSystemBackupRemote(ctx, s.db.W, b.ID, store.RemoteOK, d.Name)
	// The schedule's remote keep counts system copies as well.
	if spec, err := s.spec(d); err == nil {
		if _, err := s.pruneRemote(ctx, d, spec, agent.SystemBackupUser); err != nil {
			r.Logf("remove old copies: %v", err)
		}
	}
}

// pruneSystem removes the oldest scheduled system backups beyond keep.
func (s *Service) pruneSystem(ctx context.Context, keep int, r jobs.Reporter) {
	bs, err := store.SystemBackups(ctx, s.db.R) // newest first
	if err != nil {
		return
	}
	kept := 0
	for i := range bs {
		b := &bs[i]
		if b.Kind != store.BackupScheduled || b.Status == store.BackupRunning {
			continue
		}
		if b.Status == store.BackupOK && kept < keep {
			kept++
			continue
		}
		if err := s.removeSystem(ctx, b); err != nil {
			r.Logf("remove old system backup %s: %v", b.File, err)
		}
	}
}

func (s *Service) removeSystem(ctx context.Context, b *store.SystemBackup) error {
	if b.File != "" {
		if _, err := s.agent.BackupDelete(ctx, &agentv1.BackupDeleteRequest{Username: agent.SystemBackupUser, File: b.File}); err != nil {
			return err
		}
	}
	return store.DeleteSystemBackup(ctx, s.db.W, b.ID)
}

// DeleteSystem removes a system backup (admins).
func (s *Service) DeleteSystem(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := adminOnly(p); err != nil {
		return err
	}
	b, err := s.db.SystemBackupByID(ctx, id)
	if err != nil {
		return err
	}
	if b.Status == store.BackupRunning {
		return apperr.NewConflict("busy", "the backup is still being made")
	}
	if err := s.removeSystem(ctx, b); err != nil {
		return err
	}
	return s.audit.Record(ctx, event(c, p, "backup.system.delete", "", b.ID, map[string]any{"file": b.File}))
}

// DownloadSystem writes a finished system backup to w (admins). It holds
// the panel's secrets: the handler asks for a recent password confirmation.
func (s *Service) DownloadSystem(ctx context.Context, c auth.Client, p *auth.Principal, id string, start func(name string, size int64), w io.Writer) error {
	if err := adminOnly(p); err != nil {
		return err
	}
	b, err := s.db.SystemBackupByID(ctx, id)
	if err != nil {
		return err
	}
	if b.Status != store.BackupOK {
		return apperr.NewConflict("not_ready", "the backup is not finished")
	}
	if err := s.audit.Record(ctx, event(c, p, "backup.system.download", "", b.ID, map[string]any{"file": b.File})); err != nil {
		return err
	}
	return s.stream(ctx, agent.SystemBackupUser, b.File, b.Size, start, w)
}
