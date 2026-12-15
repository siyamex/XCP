package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Renaming an account's username (ADM-ACC-07, ADR-0099).

// JobRename renames the Linux side and the rows of an account.
const JobRename = "account.rename"

// RenameInput is the new username.
type RenameInput struct {
	Username string `json:"username"`
}

type renamePayload struct {
	AccountID string `json:"account_id"`
	Old       string `json:"old"`
	New       string `json:"new"`
}

// RenameAccount queues the renaming of an account's username: its Linux user, group
// and home folder, and everything the services keep under the name, which they make again.
// The account's websites, mail and so on are off while it runs, a few minutes. It is
// refused for an account with databases (MariaDB and PostgreSQL cannot rename them,
// and their names start with the username).
func (s *Service) RenameAccount(ctx context.Context, c auth.Client, p *auth.Principal, id string, in RenameInput) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivModify); err != nil {
		return Account{}, err
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return Account{}, err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return Account{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	name := strings.ToLower(strings.TrimSpace(in.Username))
	if err := fieldErr(validate.Username(name), "username"); err != nil {
		return Account{}, err
	}
	if name == a.Username {
		return Account{}, &validate.Error{Field: "username", Code: validate.CodeFormat, Message: "this is the account's name already"}
	}
	dbs, err := s.db.ListDatabases(ctx, a.ID)
	if err != nil {
		return Account{}, err
	}
	users, err := store.CountDBUsers(ctx, s.db.R, a.ID)
	if err != nil {
		return Account{}, err
	}
	if len(dbs) > 0 || users > 0 {
		return Account{}, apperr.NewConflict("has_databases", "an account with databases cannot be renamed: their names start with the username and the database servers cannot rename them")
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		taken, err := store.UsernameTaken(ctx, tx, name)
		if err != nil {
			return err
		}
		if taken {
			return apperr.NewConflict("username_taken", "this username is already used by an account or a login")
		}
		if jobID, err = s.jobs.EnqueueTx(ctx, tx, JobRename, renamePayload{AccountID: a.ID, Old: a.Username, New: name},
			jobs.EnqueueOptions{AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 3, CreatedBy: p.Login.ID}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.rename.start", a.ID, map[string]any{"from": a.Username, "to": name}))
	})
	if err != nil {
		return Account{}, err
	}
	v := s.view(ctx, a)
	v.JobID = jobID
	return v, nil
}

// extrasKept are the services whose state is not removed and made again when an account is renamed.
var extrasKept = []string{"databases", "backups", "ssh"}

func (s *Service) renameJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p renamePayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" || p.Old == "" || p.New == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	switch a.Username {
	case p.New:
		return map[string]string{"skipped": "already renamed"}, nil
	case p.Old:
	default:
		return nil, jobs.Permanent(fmt.Errorf("the account is %s now, not %s", a.Username, p.Old))
	}
	if dbs, err := s.db.ListDatabases(ctx, a.ID); err != nil || len(dbs) > 0 {
		return nil, jobs.Permanent(fmt.Errorf("the account has databases now: not renamed: %w", errors.Join(err)))
	}
	// What the services keep under the old name goes; the home and the data in it stay.
	r.Logf("removing what the services keep under the name %s", p.Old)
	if _, err := s.agent.SiteRemove(ctx, &agentv1.SiteRemoveRequest{Username: p.Old}); err != nil && status.Code(err) != codes.NotFound {
		return nil, permanentIfRefused(err)
	}
	ctx = store.WithDBServer(ctx, a.DBServerID)
	ctx = store.WithNode(ctx, a.NodeID)
	for _, e := range s.extras {
		if slices.Contains(extrasKept, e.name) {
			continue
		}
		res, err := e.svc.RemoveAccount(ctx, p.Old)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.name, err)
		}
		r.Logf("%s: %s", e.name, res)
	}
	r.Progress(40)
	r.Logf("renaming the Linux user %s to %s and moving its home folder", p.Old, p.New)
	if _, err := s.agent.AccountRename(ctx, &agentv1.AccountRenameRequest{OldUsername: p.Old, NewUsername: p.New}); err != nil {
		return nil, permanentIfRefused(err)
	}
	r.Progress(70)
	bs, err := store.AccountBackups(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	var names []string
	for _, b := range bs {
		if strings.HasPrefix(b.File, p.Old+"-") {
			files[b.File] = p.New + strings.TrimPrefix(b.File, p.Old)
			names = append(names, b.File)
		}
	}
	if len(names) > 0 {
		if _, err := s.agent.BackupRenameFiles(ctx, &agentv1.BackupRenameFilesRequest{OldUsername: p.Old, NewUsername: p.New, Files: names}); err != nil {
			return nil, permanentIfRefused(err)
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.RenameAccount(ctx, tx, a.ID, p.Old, p.New, files); err != nil {
			return err
		}
		// Everything is made again under the new name.
		if _, err := s.enqueue(ctx, tx, nil, JobApply, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(auth.Client{}, nil, "account.renamed", a.ID, map[string]any{"from": p.Old, "to": p.New, "backups": len(names)}))
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"from": p.Old, "to": p.New, "backups_moved": len(names)}, nil
}
