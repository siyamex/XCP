package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// JobDBMove moves an account's MariaDB databases to another database server (ADR-0124).
const JobDBMove = "account.dbmove"

// DBMoveInput names the database server the databases go to; "" is this server's own.
type DBMoveInput struct {
	DBServerID string `json:"db_server_id"`
}

type dbMovePayload struct {
	AccountID string `json:"account_id"`
	From      string `json:"from"`
	To        string `json:"to"`
}

// MoveDatabases queues the move of an account's MariaDB databases and their users to another database server (or back to this one with ""). Admin
// only; refused for an account on a node (its databases are on the node's own server) and for a server that does not exist. Changes made to the
// databases after their dump was taken are lost.
func (s *Service) MoveDatabases(ctx context.Context, c auth.Client, p *auth.Principal, id string, in DBMoveInput) (Account, error) {
	if err := adminOnly(p); err != nil {
		return Account{}, err
	}
	if s.move == nil || s.move.SnapshotDatabases == nil {
		return Account{}, apperr.NewConflict("move_off", "moving databases is not set up on this server")
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return Account{}, err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return Account{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	if a.NodeID != "" {
		return Account{}, apperr.NewConflict("move_unsupported", "the databases of an account on a node are on the node's own server")
	}
	to := strings.TrimSpace(in.DBServerID)
	if to == a.DBServerID {
		return Account{}, apperr.NewConflict("same_server", "the databases are there already")
	}
	if to != "" {
		if _, err := s.db.DBServerByID(ctx, to); err != nil {
			return Account{}, apperr.NewConflict("no_such_server", "no such database server")
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if jobID, err = s.jobs.EnqueueTx(ctx, tx, JobDBMove, dbMovePayload{AccountID: a.ID, From: a.DBServerID, To: to},
			jobs.EnqueueOptions{AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, Unique: true, CreatedBy: p.Login.ID}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.dbmove.start", a.ID, map[string]any{"from": a.DBServerID, "to": to}))
	})
	if errors.Is(err, jobs.ErrDuplicate) {
		return Account{}, apperr.NewConflict("busy", "something else is being done to this account: wait for it to finish")
	}
	if err != nil {
		return Account{}, err
	}
	v := s.view(ctx, a)
	v.JobID = jobID
	return v, nil
}

func serverName(id string) string {
	if id == "" {
		return "this server's MariaDB"
	}
	return "database server " + id
}

// dbMoveJob dumps the databases where they are, switches the account to the other server, makes the databases and their users there and loads the
// dump, and last drops them from the old server. Until the switch nothing changes; after it a failure switches back and drops what was made on the
// new server. A failed drop on the old server is reported and does not fail the move.
func (s *Service) dbMoveJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p dbMovePayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" || p.From == p.To {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	if s.move == nil || s.move.SnapshotDatabases == nil {
		return nil, jobs.Permanent(errors.New("moving databases is not set up"))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if a.DBServerID != p.From || a.NodeID != "" {
		return nil, jobs.Permanent(fmt.Errorf("the databases are on %s, not %s", serverName(a.DBServerID), serverName(p.From)))
	}
	src, dst := store.WithDBServer(ctx, p.From), store.WithDBServer(ctx, p.To)
	user := a.Username
	r.Logf("dumping the databases of %s on %s", user, serverName(p.From))
	snap, err := s.move.SnapshotDatabases(src, a)
	if err != nil {
		return nil, jobs.Permanent(fmt.Errorf("the dump: %w", err))
	}
	drop := func() {
		_, _ = s.agent.BackupDelete(ctx, &agentv1.BackupDeleteRequest{Username: user, File: snap.GetFile()})
	}
	defer drop()
	plan, err := s.agent.BackupInspect(ctx, &agentv1.BackupInspectRequest{Username: user, File: snap.GetFile()})
	if err != nil {
		return nil, jobs.Permanent(fmt.Errorf("the dump did not check out: %w", err))
	}
	r.Progress(30)
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error { return store.SetAccountDBServer(ctx, tx, a.ID, p.To) }); err != nil {
		return nil, err
	}
	back := func(err error) (any, error) {
		berr := s.db.Tx(ctx, func(tx *sql.Tx) error { return store.SetAccountDBServer(ctx, tx, a.ID, p.From) })
		_, derr := s.agent.MySQLAccountRemove(dst, &agentv1.MySQLAccountRemoveRequest{Username: user, MysqlServer: p.To}) // what was made there
		return nil, jobs.Permanent(fmt.Errorf("%w (the databases stay on %s)", errors.Join(err, berr, derr), serverName(p.From)))
	}
	r.Logf("making the databases and their users on %s", serverName(p.To))
	if err := s.ApplyNow(dst, a.ID); err != nil {
		return back(fmt.Errorf("make them there: %w", err))
	}
	r.Progress(60)
	if len(plan.GetDatabases()) > 0 {
		if _, err := s.agent.BackupRestoreDatabases(dst, &agentv1.BackupRestoreRequest{Username: user, File: snap.GetFile(), MysqlServer: p.To}); err != nil {
			return back(fmt.Errorf("load the dump: %w", err))
		}
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		return s.audit.RecordTx(ctx, tx, event(auth.Client{}, nil, "account.dbmove", a.ID, map[string]any{"username": user, "from": p.From, "to": p.To}))
	}); err != nil {
		return back(err)
	}
	result := map[string]any{"username": user, "from": p.From, "to": p.To, "databases": plan.GetDatabases()}
	r.Logf("dropping them from %s", serverName(p.From))
	if _, err := s.agent.MySQLAccountRemove(src, &agentv1.MySQLAccountRemoveRequest{Username: user, MysqlServer: p.From}); err != nil {
		r.Logf("%s still holds the old copy (the account uses %s): %v", serverName(p.From), serverName(p.To), err)
		result["cleanup_error"] = err.Error()
	}
	return result, nil
}
