package backups

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// JobRestoreFiles puts chosen files and databases of a backup back into
// its account (USR-FILE-08).
const JobRestoreFiles = "backup.restore_files"

// Entry is a file or folder in a backup.
type Entry struct {
	Name     string    `json:"name"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Link     string    `json:"link,omitempty"`
}

// Listing is one folder of a backup, and the databases it holds.
type Listing struct {
	Path      string   `json:"path"`
	Entries   []Entry  `json:"entries"`
	Truncated bool     `json:"truncated"`
	Databases []string `json:"databases"`
	Parts     []string `json:"parts"`
}

// RestoreFilesInput chooses what to put back.
type RestoreFilesInput struct {
	Paths     []string `json:"paths"`     // files and folders, relative to the home
	Overwrite bool     `json:"overwrite"` // replace files that exist; false keeps them
	Databases []string `json:"databases"` // databases to load from the backup
}

type restoreFilesPayload struct {
	BackupID string `json:"backup_id"`
	RestoreFilesInput
}

// accountBackup loads a finished backup of an existing account the caller manages.
func (s *Service) accountBackup(ctx context.Context, p *auth.Principal, id string) (*store.Backup, *store.Account, error) {
	b, err := s.own(ctx, p, id)
	if err != nil {
		return nil, nil, err
	}
	if b.AccountID == "" {
		return nil, nil, apperr.NewConflict("no_account", "the account of this backup was removed: restore it whole")
	}
	if b.Status != store.BackupOK {
		return nil, nil, apperr.NewConflict("not_ready", "the backup is not finished")
	}
	a, err := s.db.AccountByID(ctx, b.AccountID)
	if err != nil {
		return nil, nil, err
	}
	return b, a, nil
}

// Browse lists one folder of a backup ("" for the home folder).
func (s *Service) Browse(ctx context.Context, p *auth.Principal, id, dir string) (Listing, error) {
	b, _, err := s.accountBackup(ctx, p, id)
	if err != nil {
		return Listing{}, err
	}
	res, err := s.agent.BackupList(ctx, &agentv1.BackupListRequest{Username: b.Username, File: b.File, Dir: dir})
	if status.Code(err) == codes.InvalidArgument {
		return Listing{}, &validate.Error{Field: "path", Code: validate.CodeFormat, Message: strings.TrimPrefix(status.Convert(err).Message(), agent.ErrInvalidRequest.Error()+": ")}
	}
	if err != nil {
		return Listing{}, err
	}
	out := Listing{Path: strings.Trim(dir, "/"), Entries: []Entry{}, Truncated: res.GetTruncated(), Databases: res.GetDatabases(), Parts: res.GetParts()}
	if out.Databases == nil {
		out.Databases = []string{}
	}
	if len(out.Parts) == 0 {
		out.Parts = slices.Clone(AllParts)
	}
	for _, e := range res.GetEntries() {
		out.Entries = append(out.Entries, Entry{Name: e.GetName(), Dir: e.GetDir(), Size: e.GetSize(), Modified: time.Unix(e.GetModifiedUnix(), 0).UTC(), Link: e.GetLink()})
	}
	return out, nil
}

// RestoreFiles starts putting chosen files, folders and databases of a
// backup back into its account. Databases must still be the account's: a
// database removed since is made again first.
func (s *Service) RestoreFiles(ctx context.Context, c auth.Client, p *auth.Principal, id string, in RestoreFilesInput) (string, error) {
	b, a, err := s.accountBackup(ctx, p, id)
	if err != nil {
		return "", err
	}
	if a.Status != store.AccountActive {
		return "", apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	if len(in.Paths) == 0 && len(in.Databases) == 0 {
		return "", &validate.Error{Field: "paths", Code: validate.CodeRequired, Message: "choose files, folders or databases"}
	}
	if len(in.Paths) > 0 {
		clean, err := agent.CleanRestorePaths(in.Paths)
		if err != nil {
			return "", &validate.Error{Field: "paths", Code: validate.CodeFormat, Message: strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": ")}
		}
		in.Paths = clean
	}
	if len(in.Databases) > 0 {
		dbs, err := s.db.ListDatabases(ctx, a.ID)
		if err != nil {
			return "", err
		}
		for _, d := range in.Databases {
			engine, name := store.EngineMySQL, d
			if n, ok := strings.CutPrefix(d, agent.PGDumpPrefix); ok {
				engine, name = store.EnginePG, n
			}
			if !slices.ContainsFunc(dbs, func(x store.Database) bool { return x.Engine == engine && x.Name == name }) {
				return "", &validate.Error{Field: "databases", Code: validate.CodeFormat, Message: d + " is not a database of this account any more: make it again first"}
			}
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobRestoreFiles, restoreFilesPayload{BackupID: b.ID, RestoreFilesInput: in}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "backup.restore_files", a.ID, b.ID, map[string]any{
			"file": b.File, "paths": in.Paths, "overwrite": in.Overwrite, "databases": in.Databases,
		}))
	})
	return jobID, err
}

func (s *Service) restoreFilesJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p restoreFilesPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.BackupID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	b, err := s.db.BackupByID(ctx, p.BackupID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	out := map[string]any{}
	if len(p.Paths) > 0 {
		r.Logf("restoring %d file(s) or folder(s) from %s", len(p.Paths), b.File)
		res, err := s.agent.BackupRestoreHome(ctx, &agentv1.BackupRestoreRequest{Username: b.Username, File: b.File, Paths: p.Paths, Overwrite: p.Overwrite})
		if err != nil {
			return nil, jobs.Permanent(fmt.Errorf("restore the files: %w", err))
		}
		out["entries"] = res.GetEntries()
	}
	r.Progress(50)
	if len(p.Databases) > 0 {
		r.Logf("restoring %d database(s)", len(p.Databases))
		res, err := s.agent.BackupRestoreDatabases(ctx, &agentv1.BackupRestoreRequest{Username: b.Username, File: b.File, Databases: p.Databases, MysqlServer: s.dbServerOf(ctx, b.AccountID)})
		if err != nil {
			return nil, jobs.Permanent(fmt.Errorf("restore the databases: %w", err))
		}
		missing := []string{}
		for _, d := range p.Databases {
			if !slices.Contains(res.GetDatabases(), d) {
				missing = append(missing, d)
			}
		}
		if len(missing) > 0 {
			return nil, jobs.Permanent(fmt.Errorf("the backup has no dump of %s", strings.Join(missing, ", ")))
		}
		out["databases"] = res.GetDatabases()
	}
	return out, nil
}

// dbServerOf is the external MariaDB server an account's databases are on ("" for this server's own).
func (s *Service) dbServerOf(ctx context.Context, accountID string) string {
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return ""
	}
	return a.DBServerID
}
