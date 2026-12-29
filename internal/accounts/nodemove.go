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

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// JobMove moves an account to another node, or back to this server (ADR-0120).
const JobMove = "account.move"

// MoveDeps are what moving an account needs from other services.
type MoveDeps struct {
	// Snapshot makes a full backup of the account on the node it is on now: the copy that is carried over and checked.
	Snapshot func(ctx context.Context, a *store.Account) (*agentv1.BackupCreateResponse, error)
	// SnapshotDatabases is the same with the databases only.
	SnapshotDatabases func(ctx context.Context, a *store.Account) (*agentv1.BackupCreateResponse, error)
	// Forget drops what the agent router remembers of an account's node.
	Forget func(username string)
	// Lists makes the account's mailing lists on the server it moves to; finish removes them from the one it left (ADR-0165). Nil: none.
	Lists func(ctx context.Context, a *store.Account, from, to string) (finish, undo func(), err error)
}

// UseMove connects moving accounts to the services it needs; without it nothing moves.
func (s *Service) UseMove(d MoveDeps) { s.move = &d }

// MoveInput names the node an account goes to; "" is this server.
type MoveInput struct {
	NodeID string `json:"node_id"`
}

type movePayload struct {
	AccountID string `json:"account_id"`
	From      string `json:"from"`
	To        string `json:"to"`
}

// MoveAccount queues the move of an account to another node (or to this server with ""): its files, databases, websites and cron jobs. Only an
// admin can; what does not work on a node yet (PostgreSQL databases; mail, lists, calendars and certificates go along since ADR-0165) is refused
// first, and so is a node that is not online. The
// account keeps working where it is until the copy is checked; changes made to it after the copy was taken are not carried over.
func (s *Service) MoveAccount(ctx context.Context, c auth.Client, p *auth.Principal, id string, in MoveInput) (Account, error) {
	if err := adminOnly(p); err != nil {
		return Account{}, err
	}
	if s.move == nil {
		return Account{}, apperr.NewConflict("move_off", "moving accounts is not set up on this server")
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return Account{}, err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return Account{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	to := strings.TrimSpace(in.NodeID)
	if to == a.NodeID {
		return Account{}, apperr.NewConflict("same_node", "the account is there already")
	}
	if to != "" {
		if _, err := s.placement(ctx, p, to, ""); err != nil {
			return Account{}, err
		}
		if a.DBServerID != "" {
			return Account{}, apperr.NewConflict("move_unsupported", "an account whose databases are on an external database server cannot be moved to a node: move its databases to this server first (Move the databases)")
		}
		bl, err := store.MoveBlockers(ctx, s.db.R, a.ID)
		if err != nil {
			return Account{}, err
		}
		if len(bl) > 0 {
			return Account{}, apperr.NewConflict("move_unsupported", "an account with "+strings.Join(bl, ", ")+" cannot be moved to a node yet: they do not work there")
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if jobID, err = s.jobs.EnqueueTx(ctx, tx, JobMove, movePayload{AccountID: a.ID, From: a.NodeID, To: to},
			jobs.EnqueueOptions{AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, Unique: true, CreatedBy: p.Login.ID}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.move.start", a.ID, map[string]any{"from": a.NodeID, "to": to}))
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

func nodeName(id string) string {
	if id == "" {
		return "this server"
	}
	return "node " + id
}

// moveJob carries an account to its new node: a backup of it where it is, the backups it has, a check of the copy, the switch, the account made
// there and the copy put in, the DNS, and last the old node cleaned. Until the switch the old node is untouched and the job leaves nothing but
// partial files; after it, a failure switches back and removes what was made on the new node.
func (s *Service) moveJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p movePayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" || p.From == p.To {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	if s.move == nil {
		return nil, jobs.Permanent(errors.New("moving accounts is not set up"))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if a.NodeID != p.From {
		return nil, jobs.Permanent(fmt.Errorf("the account is on %s, not %s", nodeName(a.NodeID), nodeName(p.From)))
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return nil, jobs.Permanent(fmt.Errorf("the account is %s", a.Status))
	}
	src := store.WithDBServer(store.WithNode(ctx, p.From), a.DBServerID)
	dst := store.WithDBServer(store.WithNode(ctx, p.To), a.DBServerID)
	user := a.Username
	if p.To != "" && s.Nodes != nil {
		if ok, err := s.Nodes.Online(ctx, p.To); err != nil || !ok {
			return nil, jobs.Permanent(fmt.Errorf("%s is not online", nodeName(p.To)))
		}
	}

	r.Logf("making a backup of %s on %s", user, nodeName(p.From))
	snap, err := s.move.Snapshot(src, a)
	if err != nil {
		return nil, jobs.Permanent(fmt.Errorf("the backup: %w", err))
	}
	r.Progress(15)
	drop := func() {
		_, _ = s.agent.BackupDelete(src, &agentv1.BackupDeleteRequest{Username: user, File: snap.GetFile()}) // the copy made for the move
	}
	fail := func(err error) (any, error) {
		drop()
		_ = s.removeBackupsOn(dst, user) // what the copy left there; nothing else was made there yet
		return nil, jobs.Permanent(err)
	}
	// Its other backups go along, the oldest first (an incremental one needs its parent), so that they are where the account is.
	files, err := s.backupFiles(ctx, a.ID)
	if err != nil {
		return fail(err)
	}
	files = append(files, snap.GetFile())
	for i, f := range files {
		r.Logf("copying %s to %s (%d of %d)", f, nodeName(p.To), i+1, len(files))
		if err := s.copyBackup(src, dst, user, f); err != nil {
			return fail(fmt.Errorf("copy %s: %w", f, err))
		}
	}
	r.Progress(50)
	plan, err := s.agent.BackupInspect(dst, &agentv1.BackupInspectRequest{Username: user, File: snap.GetFile()})
	if err != nil {
		return fail(fmt.Errorf("the copy did not check out on %s: %w", nodeName(p.To), err))
	}
	r.Logf("the copy is whole (%d files, %d databases)", plan.GetFiles(), len(plan.GetDatabases()))

	// The switch: from here the account is on the new node.
	if err := s.setNode(ctx, a.ID, user, p.To, nil); err != nil {
		return fail(err)
	}
	back := func(err error) (any, error) {
		drop()
		if berr := s.setNode(ctx, a.ID, user, p.From, nil); berr != nil {
			err = errors.Join(err, fmt.Errorf("and the account could not be switched back: %w", berr))
		}
		_ = s.removeFrom(dst, a, nopReporter{}) // what was made on the new node
		return nil, jobs.Permanent(fmt.Errorf("%w (the account stays on %s)", err, nodeName(p.From)))
	}
	r.Logf("creating the account on %s", nodeName(p.To))
	if err := s.ApplyNow(dst, a.ID); err != nil {
		return back(fmt.Errorf("make the account there: %w", err))
	}
	r.Progress(70)
	cals, err := store.AccountMailboxAddresses(ctx, s.db.R, a.ID) // the mailboxes' calendars move too (ADR-0165)
	if err != nil {
		return back(err)
	}
	if _, err := s.agent.BackupRestoreHome(dst, &agentv1.BackupRestoreRequest{Username: user, File: snap.GetFile(), Calendars: cals}); err != nil {
		return back(fmt.Errorf("restore the files: %w", err))
	}
	if len(plan.GetDatabases()) > 0 {
		if _, err := s.agent.BackupRestoreDatabases(dst, &agentv1.BackupRestoreRequest{Username: user, File: snap.GetFile(), MysqlServer: a.DBServerID}); err != nil {
			return back(fmt.Errorf("restore the databases: %w", err))
		}
	}
	finishLists, undoLists := func() {}, func() {}
	if s.move.Lists != nil {
		r.Logf("making its mailing lists on %s", nodeName(p.To))
		if finishLists, undoLists, err = s.move.Lists(ctx, a, p.From, p.To); err != nil {
			return back(fmt.Errorf("its mailing lists: %w", err))
		}
	}
	r.Progress(85)
	if err := s.setNode(ctx, a.ID, user, p.To, func(tx *sql.Tx) error {
		// the records of its websites point to the address of the node it is on now
		if _, err := s.zones.AccountMoved(ctx, tx, "move", a.ID, p.From, p.To); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(auth.Client{}, nil, "account.move", a.ID, map[string]any{"username": user, "from": p.From, "to": p.To}))
	}); err != nil {
		undoLists()
		return back(err)
	}

	// Done: the copies carried over are not needed, and the old node lets go of the account.
	result := map[string]any{"username": user, "from": p.From, "to": p.To, "files": plan.GetFiles(), "databases": plan.GetDatabases()}
	for _, c := range []context.Context{src, dst} {
		if _, err := s.agent.BackupDelete(c, &agentv1.BackupDeleteRequest{Username: user, File: snap.GetFile()}); err != nil {
			r.Logf("the carried copy %s was not removed: %v", snap.GetFile(), err)
		}
	}
	finishLists()
	r.Logf("removing the account from %s", nodeName(p.From))
	if err := s.removeFrom(src, a, r); err != nil {
		r.Logf("%s still holds the old copy (the account works on %s): %v", nodeName(p.From), nodeName(p.To), err)
		result["cleanup_error"] = err.Error()
	}
	return result, nil
}

// setNode records the account's node (and what else is to change with it, in the same transaction) and tells the router.
func (s *Service) setNode(ctx context.Context, id, user, nodeID string, also func(tx *sql.Tx) error) error {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAccountNode(ctx, tx, id, nodeID); err != nil {
			return err
		}
		if also != nil {
			return also(tx)
		}
		return nil
	})
	if s.move != nil && s.move.Forget != nil {
		s.move.Forget(user)
	}
	return err
}

func (s *Service) removeBackupsOn(ctx context.Context, user string) error {
	_, err := s.agent.BackupRemoveAccount(ctx, &agentv1.BackupRemoveAccountRequest{Username: user})
	return err
}

// removeFrom takes an account off the server or node in ctx: its websites, databases, cron jobs, FTP and so on and its Linux user with the home,
// and the backups kept there. The account's rows stay: it lives elsewhere now. The backups' own settings stay too.
func (s *Service) removeFrom(ctx context.Context, a *store.Account, r jobs.Reporter) error {
	var errs []error
	if _, err := s.agent.SiteRemove(ctx, &agentv1.SiteRemoveRequest{Username: a.Username}); err != nil && status.Code(err) != codes.NotFound {
		errs = append(errs, fmt.Errorf("website: %w", err))
	}
	for _, e := range s.extras {
		if e.name == "backups" { // its RemoveAccount drops the account's backup settings, which stay
			continue
		}
		res, err := e.svc.RemoveAccount(ctx, a.Username)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", e.name, err))
			continue
		}
		r.Logf("%s: %s", e.name, res)
	}
	if _, err := s.agent.AccountDelete(ctx, &agentv1.AccountDeleteRequest{Username: a.Username}); err != nil {
		errs = append(errs, fmt.Errorf("the Linux user: %w", err))
	}
	if err := s.removeBackupsOn(ctx, a.Username); err != nil {
		errs = append(errs, fmt.Errorf("backups: %w", err))
	}
	return errors.Join(errs...)
}

// backupFiles are the account's finished backups, the oldest first.
func (s *Service) backupFiles(ctx context.Context, accountID string) ([]string, error) {
	bs, err := store.AccountBackups(ctx, s.db.R, accountID)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(bs, func(x, y store.Backup) int { return x.CreatedAt.Compare(y.CreatedAt) })
	var out []string
	for _, b := range bs {
		if b.Status == store.BackupOK && b.File != "" {
			out = append(out, b.File)
		}
	}
	return out, nil
}

// copyBackup reads a backup file where the account is and writes it where it is going, a part at a time. A file that is on the other side
// already is never replaced.
func (s *Service) copyBackup(src, dst context.Context, user, file string) error {
	first, err := s.agent.BackupRead(src, &agentv1.BackupReadRequest{Username: user, File: file, Offset: 0, Length: agent.BackupMaxRead})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil // a backup the node no longer has: nothing to carry
		}
		return err
	}
	size := first.GetSize()
	var off int64
	chunk := first
	for {
		data := chunk.GetData()
		last := off+int64(len(data)) >= size
		if _, err := s.agent.BackupWrite(dst, &agentv1.BackupWriteRequest{Username: user, File: file, Offset: off, Data: data, Last: last}); err != nil {
			_, _ = s.agent.BackupWrite(dst, &agentv1.BackupWriteRequest{Username: user, File: file, Abort: true})
			return err
		}
		off += int64(len(data))
		if last {
			break
		}
		if len(data) == 0 {
			_, _ = s.agent.BackupWrite(dst, &agentv1.BackupWriteRequest{Username: user, File: file, Abort: true})
			return errors.New("the backup ended early")
		}
		if chunk, err = s.agent.BackupRead(src, &agentv1.BackupReadRequest{Username: user, File: file, Offset: off, Length: agent.BackupMaxRead}); err != nil {
			_, _ = s.agent.BackupWrite(dst, &agentv1.BackupWriteRequest{Username: user, File: file, Abort: true})
			return err
		}
	}
	got, err := s.agent.BackupResolve(dst, &agentv1.BackupResolveRequest{Username: user, File: file})
	if err != nil {
		return err
	}
	if got.GetSize() != size {
		return fmt.Errorf("%d bytes arrived of %d", got.GetSize(), size)
	}
	return nil
}
