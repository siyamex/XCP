package backups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Job kinds.
const (
	JobCreate   = "backup.create"   // make one backup
	JobSchedule = "backup.schedule" // start the scheduled backups when due
)

// ScheduleCheck is how often JobSchedule looks whether backups are due.
const ScheduleCheck = "5 * * * *"

type createPayload struct {
	BackupID string `json:"backup_id"`
}

// AccountFile is a backup's account.json (ADR-0013).
type AccountFile struct {
	Format  int                 `json:"format"`
	Package string              `json:"package"` // by name: package ids differ between servers
	Export  store.AccountExport `json:"export"`
}

// RegisterJobs adds the backup job handlers to a worker: one backup at a
// time on the server.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobCreate, 1, s.createJob)
	w.Register(JobSchedule, 1, s.scheduleJob)
	w.Register(JobRestore, 1, s.restoreJob)
	w.Register(JobRestoreFiles, 1, s.restoreFilesJob)
	w.Register(JobSystem, 1, s.systemJob)
	w.Register(JobUpload, 2, s.uploadJob)
	w.Register(JobFetch, 1, s.fetchJob)
}

// Schedule adds the hourly check of the backup schedule.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every(ScheduleCheck, JobSchedule, struct{}{})
}

// accountFile builds an account's account.json.
func (s *Service) accountFile(ctx context.Context, a *store.Account) ([]byte, error) {
	e, err := s.db.ExportAccount(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	pk, err := s.db.PackageByID(ctx, a.PackageID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(AccountFile{Format: 1, Package: pk.Name, Export: e})
}

func (s *Service) createJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p createPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.BackupID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	b, err := s.db.BackupByID(ctx, p.BackupID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "the backup was removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	a, err := s.db.AccountByID(ctx, b.AccountID)
	if err != nil {
		return nil, err
	}
	var parent *store.Backup
	if b.ParentID != "" {
		if p, err := s.db.BackupByID(ctx, b.ParentID); err == nil && p.Status == store.BackupOK && p.File != "" {
			parent = p
		} else {
			r.Logf("the backup this one was to build on is gone: making a complete one")
			b.ParentID = ""
			if err := store.ClearBackupParent(ctx, s.db.W, b.ID); err != nil {
				return nil, err
			}
		}
	}
	res, err := s.make(ctx, a, b.Parts, parent)
	if err != nil {
		b.Status, b.Detail = store.BackupFailed, err.Error()
		if ferr := store.FinishBackup(context.WithoutCancel(ctx), s.db.W, b); ferr != nil {
			return nil, ferr
		}
		return nil, jobs.Permanent(err)
	}
	b.Status, b.File, b.Size, b.SHA256 = store.BackupOK, res.GetFile(), res.GetSize(), res.GetSha256()
	if sk := res.GetSkipped(); len(sk) > 0 {
		b.Detail = fmt.Sprintf("%d file(s) could not be read and are not in it: %s", len(sk), strings.Join(sk, "; "))
	}
	if err := store.FinishBackup(ctx, s.db.W, b); err != nil {
		return nil, err
	}
	r.Logf("backup %s: %d bytes", b.File, b.Size)
	if b.Kind == store.BackupScheduled {
		// The server's schedule or the owner's own, whichever made it (ADR-0093).
		sched, serr := s.scheduleOf(ctx, b.OwnerRun)
		if serr != nil {
			r.Logf("read the schedule: %v", serr)
		} else {
			if err := s.prune(ctx, a, b.OwnerRun, sched.Keep); err != nil {
				r.Logf("prune old backups: %v", err)
			}
			// A copy off the server, if the schedule says where, and the destination is still the owner's.
			if sched.DestinationID != "" {
				if _, err := s.destOf(ctx, b.OwnerRun, sched.DestinationID); err != nil {
					r.Logf("the copy's destination: %v", err)
				} else if _, err := s.queueUpload(ctx, b, sched.DestinationID); err != nil {
					r.Logf("queue the copy: %v", err)
				}
			}
		}
	}
	return map[string]any{"file": b.File, "size": b.Size, "skipped": len(res.GetSkipped())}, nil
}

func (s *Service) make(ctx context.Context, a *store.Account, stored string, parent *store.Backup) (*agentv1.BackupCreateResponse, error) {
	parts := partsOf(stored)
	af, err := s.accountFile(ctx, a)
	if err != nil {
		return nil, err
	}
	dbs, err := s.db.ListDatabases(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	req := &agentv1.BackupCreateRequest{
		Username: a.Username, AccountJson: af,
		SkipFiles: !slices.Contains(parts, agent.PartFiles), SkipMail: !slices.Contains(parts, agent.PartMail), MysqlServer: a.DBServerID,
	}
	if !req.SkipMail { // the mailboxes' calendars and address books go along (ADR-0165)
		if req.Calendars, err = store.AccountMailboxAddresses(ctx, s.db.R, a.ID); err != nil {
			return nil, err
		}
	}
	if parent != nil && stored == "" {
		// Two seconds before the parent was started (file times are in whole seconds): what changed after is in this one, whatever the parent read.
		req.ParentFile, req.SinceUnix = parent.File, parent.CreatedAt.Add(-2*time.Second).Unix()
	}
	if slices.Contains(parts, agent.PartDatabases) {
		for _, d := range dbs {
			switch d.Engine {
			case store.EngineMySQL:
				req.Databases = append(req.Databases, d.Name)
			case store.EnginePG:
				req.PgDatabases = append(req.PgDatabases, d.Name)
			}
		}
	}
	return s.agent.BackupCreate(ctx, req)
}

// prune removes the oldest scheduled backups of one schedule (the server's or an
// owner's) beyond its keep.
func (s *Service) prune(ctx context.Context, a *store.Account, owner string, keep int) error {
	bs, err := store.AccountBackups(ctx, s.db.R, a.ID) // newest first
	if err != nil {
		return err
	}
	kept := 0
	var errs []error
	// A backup other backups build on stays until they go (ADR-0098).
	needed := map[string]bool{}
	for _, x := range bs {
		if x.ParentID != "" && x.Status != store.BackupFailed {
			needed[x.ParentID] = true
		}
	}
	for i := range bs {
		b := &bs[i]
		if b.Kind != store.BackupScheduled || b.OwnerRun != owner || b.Status == store.BackupRunning {
			continue
		}
		if b.Status == store.BackupOK && kept < keep {
			kept++
			continue
		}
		if needed[b.ID] {
			continue
		}
		errs = append(errs, s.remove(ctx, b)) // older than the kept ones, or failed
	}
	return errors.Join(errs...)
}

func (s *Service) scheduleJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	srv, err := s.serverScheduleRun(ctx, r)
	if err != nil {
		return nil, err
	}
	n, err := s.ownerScheduleRun(ctx, r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"server": srv, "owners_started": n}, nil
}

// serverScheduleRun starts the admin's scheduled backups when they are due.
func (s *Service) serverScheduleRun(ctx context.Context, r jobs.Reporter) (any, error) {
	sched, err := s.schedule(ctx)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	if !sched.Due(now) {
		return map[string]string{"skipped": "not due"}, nil
	}
	slot := now.Format("2006-01-02T15")
	var last string
	if err := s.db.GetSetting(ctx, lastRunKey, &last); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if last == slot {
		return map[string]string{"skipped": "already started this hour"}, nil
	}
	as, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return nil, err
	}
	n := 0
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for i := range as {
			a := &as[i]
			if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
				continue
			}
			parent := ""
			if sched.Incremental {
				if p, err := pickParent(ctx, tx, a.ID, "", fullEvery(sched.FullEvery), false); err != nil {
					return err
				} else if p != nil {
					parent = p.ID
				}
			}
			b, err := s.startFor(ctx, tx, "schedule", "", parent, a, store.BackupScheduled)
			if err != nil {
				return err
			}
			if err := s.audit.RecordTx(ctx, tx, event(clientNone, nil, "backup.schedule", a.ID, b.ID, nil)); err != nil {
				return err
			}
			n++
		}
		// The server's own backup, with the accounts' (ADM-BAK-05).
		if _, err := s.startSystem(ctx, tx, "schedule", store.BackupScheduled); err != nil {
			return err
		}
		return store.PutSetting(ctx, tx, lastRunKey, slot)
	})
	if err != nil {
		return nil, err
	}
	r.Logf("started %d scheduled backup(s)", n)
	return map[string]int{"started": n}, nil
}

// ownerScheduleRun starts the backups of the resellers' and customers' own
// schedules that are due (ADR-0093). One owner's failure does not stop the others.
func (s *Service) ownerScheduleRun(ctx context.Context, r jobs.Reporter) (int, error) {
	due, scs, slot, err := s.ownerDue(ctx, s.Now())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, owner := range due {
		as, err := s.accountsOf(ctx, owner)
		if err != nil {
			r.Logf("schedule of %s: %v", owner, err)
			continue
		}
		started := 0
		err = s.db.Tx(ctx, func(tx *sql.Tx) error {
			started = 0
			for i := range as {
				a := &as[i]
				if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
					continue
				}
				parent := ""
				if sc := scs[owner]; sc.Incremental {
					if p, err := pickParent(ctx, tx, a.ID, owner, fullEvery(sc.FullEvery), false); err != nil {
						return err
					} else if p != nil {
						parent = p.ID
					}
				}
				b, err := s.startFor(ctx, tx, "schedule", owner, parent, a, store.BackupScheduled)
				if err != nil {
					return err
				}
				if err := s.audit.RecordTx(ctx, tx, event(clientNone, nil, "backup.schedule", a.ID, b.ID, map[string]any{"owner": owner})); err != nil {
					return err
				}
				started++
			}
			return store.MarkOwnerScheduleRun(ctx, tx, owner, slot)
		})
		if err != nil {
			r.Logf("schedule of %s: %v", owner, err)
			continue
		}
		n += started
	}
	if n > 0 {
		r.Logf("started %d backup(s) of owners' own schedules", n)
	}
	return n, nil
}

// Snapshot makes a full backup of an account on the server or node it is on and leaves it there without a record: the copy that is carried
// when the account moves to another node (ADR-0120).
func (s *Service) Snapshot(ctx context.Context, a *store.Account) (*agentv1.BackupCreateResponse, error) {
	return s.make(ctx, a, "", nil)
}

// SnapshotDatabases is Snapshot with the databases only: the copy that is carried when an account's databases move to another database server.
func (s *Service) SnapshotDatabases(ctx context.Context, a *store.Account) (*agentv1.BackupCreateResponse, error) {
	return s.make(ctx, a, agent.PartDatabases, nil)
}
