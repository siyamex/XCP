package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// nodeFakes is an agent client for two servers: a call goes to the fake of the node its context names, and one that names none is noted, because
// the real router would have to look the account up and the move must not depend on that.
type nodeFakes struct {
	agentrpc.Client
	byNode map[string]*agentrpc.Fake

	mu       sync.Mutex
	implicit []string
	failOn   map[string]error // "node:Call" -> the error
	forgot   []string
}

func (n *nodeFakes) pick(ctx context.Context, call string) (*agentrpc.Fake, error) {
	id, ok := store.NodeFrom(ctx)
	n.mu.Lock()
	defer n.mu.Unlock()
	if !ok {
		n.implicit = append(n.implicit, call)
	}
	if err := n.failOn[id+":"+call]; err != nil {
		return nil, err
	}
	return n.byNode[id], nil
}

func (n *nodeFakes) BackupRead(ctx context.Context, r *agentv1.BackupReadRequest, o ...grpc.CallOption) (*agentv1.BackupReadResponse, error) {
	f, err := n.pick(ctx, "BackupRead")
	if err != nil {
		return nil, err
	}
	return f.BackupRead(ctx, r, o...)
}

func (n *nodeFakes) BackupWrite(ctx context.Context, r *agentv1.BackupWriteRequest, o ...grpc.CallOption) (*agentv1.BackupWriteResponse, error) {
	f, err := n.pick(ctx, "BackupWrite")
	if err != nil {
		return nil, err
	}
	return f.BackupWrite(ctx, r, o...)
}

func (n *nodeFakes) BackupResolve(ctx context.Context, r *agentv1.BackupResolveRequest, o ...grpc.CallOption) (*agentv1.BackupResolveResponse, error) {
	f, err := n.pick(ctx, "BackupResolve")
	if err != nil {
		return nil, err
	}
	return f.BackupResolve(ctx, r, o...)
}

func (n *nodeFakes) BackupInspect(ctx context.Context, r *agentv1.BackupInspectRequest, o ...grpc.CallOption) (*agentv1.BackupInspectResponse, error) {
	f, err := n.pick(ctx, "BackupInspect")
	if err != nil {
		return nil, err
	}
	res, err := f.BackupInspect(ctx, r, o...)
	if err == nil {
		res.Databases = []string{r.GetUsername() + "_wp"} // the fake's backups hold none: say there is one
	}
	return res, err
}

func (n *nodeFakes) BackupRestoreHome(ctx context.Context, r *agentv1.BackupRestoreRequest, o ...grpc.CallOption) (*agentv1.BackupRestoreHomeResponse, error) {
	f, err := n.pick(ctx, "BackupRestoreHome")
	if err != nil {
		return nil, err
	}
	return f.BackupRestoreHome(ctx, r, o...)
}

func (n *nodeFakes) BackupRestoreDatabases(ctx context.Context, r *agentv1.BackupRestoreRequest, o ...grpc.CallOption) (*agentv1.BackupRestoreDatabasesResponse, error) {
	f, err := n.pick(ctx, "BackupRestoreDatabases")
	if err != nil {
		return nil, err
	}
	return f.BackupRestoreDatabases(ctx, r, o...)
}

func (n *nodeFakes) BackupDelete(ctx context.Context, r *agentv1.BackupDeleteRequest, o ...grpc.CallOption) (*agentv1.BackupDeleteResponse, error) {
	f, err := n.pick(ctx, "BackupDelete")
	if err != nil {
		return nil, err
	}
	return f.BackupDelete(ctx, r, o...)
}

func (n *nodeFakes) BackupRemoveAccount(ctx context.Context, r *agentv1.BackupRemoveAccountRequest, o ...grpc.CallOption) (*agentv1.BackupRemoveAccountResponse, error) {
	f, err := n.pick(ctx, "BackupRemoveAccount")
	if err != nil {
		return nil, err
	}
	return f.BackupRemoveAccount(ctx, r, o...)
}

func (n *nodeFakes) AccountEnsure(ctx context.Context, r *agentv1.AccountEnsureRequest, o ...grpc.CallOption) (*agentv1.AccountEnsureResponse, error) {
	f, err := n.pick(ctx, "AccountEnsure")
	if err != nil {
		return nil, err
	}
	return f.AccountEnsure(ctx, r, o...)
}

func (n *nodeFakes) AccountSetSuspended(ctx context.Context, r *agentv1.AccountSetSuspendedRequest, o ...grpc.CallOption) (*agentv1.AccountSetSuspendedResponse, error) {
	f, err := n.pick(ctx, "AccountSetSuspended")
	if err != nil {
		return nil, err
	}
	return f.AccountSetSuspended(ctx, r, o...)
}

func (n *nodeFakes) AccountDelete(ctx context.Context, r *agentv1.AccountDeleteRequest, o ...grpc.CallOption) (*agentv1.AccountDeleteResponse, error) {
	f, err := n.pick(ctx, "AccountDelete")
	if err != nil {
		return nil, err
	}
	return f.AccountDelete(ctx, r, o...)
}

func (n *nodeFakes) SiteApply(ctx context.Context, r *agentv1.SiteApplyRequest, o ...grpc.CallOption) (*agentv1.SiteApplyResponse, error) {
	f, err := n.pick(ctx, "SiteApply")
	if err != nil {
		return nil, err
	}
	return f.SiteApply(ctx, r, o...)
}

func (n *nodeFakes) SiteRemove(ctx context.Context, r *agentv1.SiteRemoveRequest, o ...grpc.CallOption) (*agentv1.SiteRemoveResponse, error) {
	f, err := n.pick(ctx, "SiteRemove")
	if err != nil {
		return nil, err
	}
	return f.SiteRemove(ctx, r, o...)
}

// moveEnv is an environment with two servers (this one and node n1; n2 is down) and moving set up.
type moveEnv struct {
	*env
	nf *nodeFakes
	n1 *agentrpc.Fake
}

func newMoveEnv(t *testing.T) *moveEnv {
	t.Helper()
	e := newEnv(t)
	n1 := agentrpc.NewFake()
	for range 10 { // the fakes name backups by a counter: keep the two servers' names apart
		_, _ = n1.BackupCreate(ctx, &agentv1.BackupCreateRequest{Username: "burn", AccountJson: []byte("{}")})
	}
	nf := &nodeFakes{Client: e.fake, byNode: map[string]*agentrpc.Fake{"": e.fake, "n1": n1}, failOn: map[string]error{}}
	e.svc.agent = nf
	e.svc.Nodes = fakeNodes{online: map[string]bool{"n1": true, "n2": false}}
	e.svc.UseMove(MoveDeps{
		Snapshot: func(ctx context.Context, a *store.Account) (*agentv1.BackupCreateResponse, error) {
			f, err := nf.pick(ctx, "BackupCreate")
			if err != nil {
				return nil, err
			}
			return f.BackupCreate(ctx, &agentv1.BackupCreateRequest{Username: a.Username, AccountJson: []byte(`{"format":1}`)})
		},
		SnapshotDatabases: func(ctx context.Context, a *store.Account) (*agentv1.BackupCreateResponse, error) {
			return e.fake.BackupCreate(ctx, &agentv1.BackupCreateRequest{Username: a.Username, AccountJson: []byte(`{"format":1}`)})
		},
		Forget: func(u string) { nf.mu.Lock(); nf.forgot = append(nf.forgot, u); nf.mu.Unlock() },
	})
	return &moveEnv{env: e, nf: nf, n1: n1}
}

// move starts a move and waits for its job.
func (m *moveEnv) move(t *testing.T, id, node string) *jobs.Job {
	t.Helper()
	v, err := m.svc.MoveAccount(ctx, client, m.admin, id, MoveInput{NodeID: node})
	if err != nil {
		t.Fatal(err)
	}
	return m.waitJob(t, v.JobID)
}

func (m *moveEnv) nodeOf(t *testing.T, id string) string {
	t.Helper()
	row, err := m.db.AccountByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return row.NodeID
}

// withBackup gives an account an older finished backup, on this server.
func (m *moveEnv) withBackup(t *testing.T, a Account) string {
	t.Helper()
	res, err := m.fake.BackupCreate(ctx, &agentv1.BackupCreateRequest{Username: a.Username, AccountJson: []byte(`{"format":1,"old":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	b := &store.Backup{ID: "bk-" + a.Username, AccountID: a.ID, Username: a.Username, Kind: "manual", Status: store.BackupOK, File: res.GetFile(), Size: res.GetSize()}
	if err := store.InsertBackup(ctx, m.db.W, b); err != nil {
		t.Fatal(err)
	}
	return res.GetFile()
}

func TestMoveToANodeAndBack(t *testing.T) {
	m := newMoveEnv(t)
	a := m.create(t, "alice", "alice.example")
	m.waitStatus(t, a.ID, store.AccountActive)
	old := m.withBackup(t, a)
	m.nf.implicit = nil

	if j := m.move(t, a.ID, "n1"); j.Status != jobs.StatusSucceeded {
		t.Fatalf("the move: %s %s", j.Status, j.Error)
	}
	if got := m.nodeOf(t, a.ID); got != "n1" {
		t.Fatalf("the account is on %q", got)
	}
	if _, ok := m.n1.User("alice"); !ok {
		t.Error("the account was not made on the node")
	}
	if !slices.ContainsFunc(m.n1.Calls(), func(c string) bool { return strings.HasPrefix(c, "BackupRestoreDatabases alice ") }) {
		t.Errorf("the databases were not restored on the node: %v", m.n1.Calls())
	}
	if _, ok := m.fake.User("alice"); ok {
		t.Error("the account is still on this server")
	}
	if got := m.n1.Backups("alice"); len(got) != 1 || got[old] == nil {
		t.Errorf("the node holds %d backups, want the old one only (the one carried over is removed)", len(got))
	}
	if got := m.fake.Backups("alice"); len(got) != 0 {
		t.Errorf("this server still holds backups of the account: %v", len(got))
	}
	m.nf.mu.Lock()
	implicit, forgot := m.nf.implicit, m.nf.forgot
	m.nf.mu.Unlock()
	if len(implicit) != 0 {
		t.Errorf("calls that did not name their node: %v", implicit)
	}
	if len(forgot) == 0 {
		t.Error("the router was not told")
	}
	var done int
	_ = m.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'account.move'`).Scan(&done)
	if done != 1 {
		t.Errorf("audit entries: %d", done)
	}
	// The account's own rows and its backup settings stay.
	if bs, _ := store.AccountBackups(ctx, m.db.R, a.ID); len(bs) != 1 {
		t.Errorf("the backup records: %d", len(bs))
	}

	// And back to this server: the node lets go of it.
	m.nf.mu.Lock()
	m.nf.implicit = nil
	m.nf.mu.Unlock()
	if j := m.move(t, a.ID, ""); j.Status != jobs.StatusSucceeded {
		t.Fatalf("the move back: %s %s", j.Status, j.Error)
	}
	if got := m.nodeOf(t, a.ID); got != "" {
		t.Errorf("the account is on %q", got)
	}
	if _, ok := m.fake.User("alice"); !ok {
		t.Error("the account is not back on this server")
	}
	if _, ok := m.n1.User("alice"); ok {
		t.Error("the node still has the account")
	}
	if got := m.n1.Backups("alice"); len(got) != 0 {
		t.Errorf("the node still holds backups: %d", len(got))
	}
	if got := m.fake.Backups("alice"); len(got) != 1 || got[old] == nil {
		t.Errorf("this server holds %d backups, want the old one", len(got))
	}
	if len(m.nf.implicit) != 0 {
		t.Errorf("calls that did not name their node: %v", m.nf.implicit)
	}
}

func TestMoveRefusals(t *testing.T) {
	m := newMoveEnv(t)
	a := m.create(t, "bob", "bob.example")
	m.waitStatus(t, a.ID, store.AccountActive)
	var c *apperr.Conflict
	wantCode := func(what, code string, err error) {
		t.Helper()
		if !errors.As(err, &c) || c.Code != code {
			t.Errorf("%s: %v", what, err)
		}
	}
	_, err := m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: ""})
	wantCode("the node it is on", "same_node", err)
	_, err = m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "n2"})
	wantCode("a node that is down", "node_down", err)
	if _, err = m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "nope"}); err == nil {
		t.Error("a node that is not there")
	}
	reseller := &auth.Principal{Login: &store.Login{ID: "R", Role: store.RoleReseller}, Session: &store.Session{}}
	if _, err = m.svc.MoveAccount(ctx, client, reseller, a.ID, MoveInput{NodeID: "n1"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	// What does not work on a node yet (mail, lists and calendars go along since ADR-0165).
	if _, err := m.db.W.ExecContext(ctx, `INSERT INTO databases (id, account_id, engine, name, created_at) VALUES ('pg1', ?, 'pgsql', 'bob_pg', '2026-01-01T00:00:00Z')`, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err = m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "n1"})
	wantCode("an account with a PostgreSQL database", "move_unsupported", err)
	if err == nil || !errors.As(err, &c) || c.Message == "" {
		t.Errorf("the refusal says nothing: %v", err)
	}
	if _, err := m.db.W.ExecContext(ctx, `DELETE FROM databases WHERE id = 'pg1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.W.ExecContext(ctx, `UPDATE accounts SET db_server_id = 'db1' WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err = m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "n1"})
	wantCode("an external database server", "move_unsupported", err)
	if _, err := m.db.W.ExecContext(ctx, `UPDATE accounts SET db_server_id = '', status = 'terminating' WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err = m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "n1"})
	wantCode("an account being terminated", "bad_status", err)
	if m.nodeOf(t, a.ID) != "" {
		t.Error("a refused move changed the account")
	}
}

func TestMoveFailureLeavesTheAccountWhereItWas(t *testing.T) {
	for name, fail := range map[string]string{
		"before the switch: the copy":     "n1:BackupWrite",
		"before the switch: the check":    "n1:BackupInspect",
		"after the switch: making it":     "n1:AccountEnsure",
		"after the switch: the files":     "n1:BackupRestoreHome",
		"after the switch: the databases": "n1:BackupRestoreDatabases",
		"before the switch: the backup":   ":BackupCreate",
		"before the switch: reading it":   ":BackupRead",
	} {
		t.Run(name, func(t *testing.T) {
			m := newMoveEnv(t)
			a := m.create(t, "carol", "carol.example")
			m.waitStatus(t, a.ID, store.AccountActive)
			old := m.withBackup(t, a)
			m.nf.mu.Lock()
			m.nf.failOn[fail] = fmt.Errorf("injected: %s", fail)
			m.nf.mu.Unlock()
			// The databases are restored only when the backup has some: give the fake's backup a name that says so.
			j := m.move(t, a.ID, "n1")
			if j.Status != jobs.StatusFailed {
				t.Fatalf("the move: %s", j.Status)
			}
			if got := m.nodeOf(t, a.ID); got != "" {
				t.Errorf("the account is on %q after a failed move", got)
			}
			if _, ok := m.fake.User("carol"); !ok {
				t.Error("the account is gone from this server")
			}
			if _, ok := m.n1.User("carol"); ok {
				t.Error("the node was left with the account")
			}
			if got := m.n1.Backups("carol"); len(got) != 0 {
				t.Errorf("the node was left with %d backups", len(got))
			}
			got := m.fake.Backups("carol")
			if len(got) != 1 || got[old] == nil {
				t.Errorf("this server holds %d backups, want only the old one", len(got))
			}
			acc, _ := m.svc.Get(ctx, m.admin, a.ID)
			if acc.Status != store.AccountActive {
				t.Errorf("the account is %s", acc.Status)
			}
		})
	}
}

func TestMoveCleanupFailureDoesNotFailTheMove(t *testing.T) {
	m := newMoveEnv(t)
	a := m.create(t, "dave", "dave.example")
	m.waitStatus(t, a.ID, store.AccountActive)
	m.nf.mu.Lock()
	m.nf.failOn[":AccountDelete"] = errors.New("the old server is busy")
	m.nf.mu.Unlock()
	j := m.move(t, a.ID, "n1")
	if j.Status != jobs.StatusSucceeded {
		t.Fatalf("the move: %s %s", j.Status, j.Error)
	}
	if got := m.nodeOf(t, a.ID); got != "n1" {
		t.Errorf("the account is on %q", got)
	}
	if _, ok := m.n1.User("dave"); !ok {
		t.Error("not on the node")
	}
	if !contains(string(j.Result), "cleanup_error") {
		t.Errorf("the leftover is not reported: %s", j.Result)
	}
}

func TestMoveWhileBusyIsRefused(t *testing.T) {
	m := newMoveEnv(t)
	a := m.create(t, "erin", "erin.example")
	m.waitStatus(t, a.ID, store.AccountActive)
	m.nf.mu.Lock()
	m.nf.failOn["n1:BackupWrite"] = errors.New("slow") // irrelevant: the second request is refused at once
	m.nf.mu.Unlock()
	if _, err := m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "n1"}); err != nil {
		t.Fatal(err)
	}
	_, err := m.svc.MoveAccount(ctx, client, m.admin, a.ID, MoveInput{NodeID: "n1"})
	var c *apperr.Conflict
	if err != nil && (!errors.As(err, &c) || c.Code != "busy") {
		t.Errorf("a second move: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestMoveDatabasesToAnotherServer(t *testing.T) {
	m := newMoveEnv(t)
	a := m.create(t, "frank", "frank.example")
	m.waitStatus(t, a.ID, store.AccountActive)
	if err := m.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.InsertDBServer(ctx, tx, &store.DBServer{ID: "db1", Name: "DB1", Host: "db1.example", Port: 3306, AdminUser: "x", Password: "x", ClientHost: "192.0.2.1"})
	}); err != nil {
		t.Fatal(err)
	}
	var c *apperr.Conflict
	if _, err := m.svc.MoveDatabases(ctx, client, m.admin, a.ID, DBMoveInput{DBServerID: ""}); !errors.As(err, &c) || c.Code != "same_server" {
		t.Errorf("the server it uses: %v", err)
	}
	if _, err := m.svc.MoveDatabases(ctx, client, m.admin, a.ID, DBMoveInput{DBServerID: "nope"}); !errors.As(err, &c) || c.Code != "no_such_server" {
		t.Errorf("an unknown server: %v", err)
	}
	reseller := &auth.Principal{Login: &store.Login{ID: "R", Role: store.RoleReseller}, Session: &store.Session{}}
	if _, err := m.svc.MoveDatabases(ctx, client, reseller, a.ID, DBMoveInput{DBServerID: "db1"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	v, err := m.svc.MoveDatabases(ctx, client, m.admin, a.ID, DBMoveInput{DBServerID: "db1"})
	if err != nil {
		t.Fatal(err)
	}
	if j := m.waitJob(t, v.JobID); j.Status != jobs.StatusSucceeded {
		t.Fatalf("the move: %s %s", j.Status, j.Error)
	}
	if row, _ := m.db.AccountByID(ctx, a.ID); row.DBServerID != "db1" {
		t.Errorf("the account uses %q", row.DBServerID)
	}
	calls := strings.Join(m.fake.Calls(), "\n")
	if !strings.Contains(calls, "MySQLAccountRemove frank") || !strings.Contains(calls, "BackupRestoreDatabases frank") {
		t.Errorf("the databases were not loaded and dropped:\n%s", calls)
	}
	if got := m.fake.Backups("frank"); len(got) != 0 {
		t.Errorf("the dump was left: %d", len(got))
	}
	// A failure while loading puts the account back on the server it was on.
	m.nf.mu.Lock()
	m.nf.failOn[":BackupRestoreDatabases"] = errors.New("injected")
	m.nf.mu.Unlock()
	v, err = m.svc.MoveDatabases(ctx, client, m.admin, a.ID, DBMoveInput{DBServerID: ""})
	if err != nil {
		t.Fatal(err)
	}
	if j := m.waitJob(t, v.JobID); j.Status != jobs.StatusFailed {
		t.Fatalf("the failing move: %s", j.Status)
	}
	if row, _ := m.db.AccountByID(ctx, a.ID); row.DBServerID != "db1" {
		t.Errorf("after a failed move the account uses %q", row.DBServerID)
	}
	// An account on a node keeps its databases on the node.
	if _, err := m.db.W.ExecContext(ctx, `UPDATE accounts SET node_id = 'n1' WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.svc.MoveDatabases(ctx, client, m.admin, a.ID, DBMoveInput{DBServerID: ""}); !errors.As(err, &c) || c.Code != "move_unsupported" {
		t.Errorf("an account on a node: %v", err)
	}
}
