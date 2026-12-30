package databases

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Job kinds. Apply and drop share the account's lock key, so they run in
// order with each other and with the account's own jobs.
const (
	JobApply    = "mysql.apply"  // make MariaDB hold the account's users, grants and databases
	JobDrop     = "mysql.drop"   // drop one database with its data
	JobMaintain = "db.maintain"  // check, repair or optimize a database's tables
	JobExport   = "db.export"    // dump a database into the account's home
	JobImport   = "db.import"    // run a dump from the account's home in a database
	JobExpire   = "mysql.expire" // drop expired phpMyAdmin sign-on users
)

// ExpireSchedule is how often JobExpire runs.
const ExpireSchedule = "*/10 * * * *"

type applyPayload struct {
	AccountID string `json:"account_id"`
}

type dumpPayload struct {
	AccountID string `json:"account_id"`
	Database  string `json:"database"`
	Engine    string `json:"engine,omitempty"`
	Path      string `json:"path,omitempty"` // import: the dump in the account's home
}

type maintainPayload struct {
	AccountID string `json:"account_id"`
	Database  string `json:"database"`
	Action    string `json:"action"`
}

// TableProblem is a table MariaDB did not just call fine.
type TableProblem struct {
	Table string `json:"table"`
	Type  string `json:"type"` // note, warning or error
	Text  string `json:"text"`
}

// maxProblems bounds the problems kept in a maintenance job's result.
const maxProblems = 100

type dropPayload struct {
	AccountID string `json:"account_id"`
	Engine    string `json:"engine,omitempty"` // empty: mysql (jobs from before ADR-0058)
	Database  string `json:"database"`
}

// RegisterJobs adds the database job handlers to a worker.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobApply, 4, s.applyJob)
	w.Register(JobDrop, 2, s.dropJob)
	w.Register(JobMaintain, 1, s.maintainJob)
	w.Register(JobExport, 1, s.exportJob)
	w.Register(JobImport, 1, s.importJob)
	w.Register(JobExpire, 1, s.expireJob)
}

// Schedule adds the expiry of sign-on users to a scheduler.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every(ExpireSchedule, JobExpire, struct{}{})
}

func (s *Service) enqueueApply(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error) {
	return s.jobs.EnqueueTx(ctx, tx, JobApply, applyPayload{AccountID: accountID}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "account:" + accountID, MaxAttempts: 3, CreatedBy: createdBy,
	})
}

func (s *Service) enqueueDrop(ctx context.Context, tx *sql.Tx, createdBy, accountID, engine, name string) (string, error) {
	return s.jobs.EnqueueTx(ctx, tx, JobDrop, dropPayload{AccountID: accountID, Engine: engine, Database: name}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "account:" + accountID, MaxAttempts: 3, CreatedBy: createdBy,
	})
}

// AccountRequest builds the agent request that makes MariaDB hold the
// account's databases and users as stored, locked if it is suspended.
func (s *Service) AccountRequest(ctx context.Context, a *store.Account) (*agentv1.MySQLAccountApplyRequest, error) {
	dbs, err := s.db.ListDatabases(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	users, err := store.ListDBUsers(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	grants, err := store.AccountGrants(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	req := &agentv1.MySQLAccountApplyRequest{Username: a.Username, Locked: a.Status == store.AccountSuspended, MysqlServer: a.DBServerID}
	if req.RemoteHosts, err = store.DBRemoteHosts(ctx, s.db.R, a.ID); err != nil {
		return nil, err
	}
	name := map[string]string{}
	for _, d := range dbs {
		if d.Engine != store.EngineMySQL {
			continue
		}
		req.Databases = append(req.Databases, d.Name)
		name[d.ID] = d.Name
	}
	byUser := map[string][]*agentv1.MySQLGrant{}
	for _, g := range grants {
		byUser[g.UserID] = append(byUser[g.UserID], &agentv1.MySQLGrant{Database: name[g.DatabaseID], Privileges: g.Privileges})
	}
	for _, u := range users {
		if u.Engine != store.EngineMySQL {
			continue
		}
		hash, err := s.box.Open(u.PasswordEnc, []byte("db-user:"+u.ID))
		if err != nil {
			return nil, fmt.Errorf("database user %s: %w", u.Name, err)
		}
		req.Users = append(req.Users, &agentv1.MySQLUser{Name: u.Name, PasswordHash: string(hash), Grants: byUser[u.ID]})
	}
	return req, nil
}

// PGAccountRequest builds the agent request that makes PostgreSQL hold the
// account's databases and users as stored, locked if it is suspended.
func (s *Service) PGAccountRequest(ctx context.Context, a *store.Account) (*agentv1.PGAccountApplyRequest, error) {
	dbs, err := s.db.ListDatabases(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	users, err := store.ListDBUsers(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	grants, err := store.AccountGrants(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	req := &agentv1.PGAccountApplyRequest{Username: a.Username, Locked: a.Status == store.AccountSuspended, DatabaseIds: map[string]string{}}
	name := map[string]string{}
	for _, d := range dbs {
		if d.Engine == store.EnginePG {
			req.Databases = append(req.Databases, d.Name)
			req.DatabaseIds[d.Name] = d.ID
			name[d.ID] = d.Name
		}
	}
	byUser := map[string][]*agentv1.PGGrant{}
	for _, g := range grants {
		if n, ok := name[g.DatabaseID]; ok {
			byUser[g.UserID] = append(byUser[g.UserID], &agentv1.PGGrant{Database: n, ReadOnly: slices.Equal(g.Privileges, []string{PrivilegeSelect})})
		}
	}
	for _, u := range users {
		if u.Engine != store.EnginePG {
			continue
		}
		v, err := s.box.Open(u.PasswordEnc, []byte("db-user:"+u.ID))
		if err != nil {
			return nil, fmt.Errorf("database user %s: %w", u.Name, err)
		}
		req.Users = append(req.Users, &agentv1.PGUser{Name: u.Name, Verifier: string(v), Grants: byUser[u.ID]})
	}
	return req, nil
}

// applyPG makes PostgreSQL hold the account's databases and users. With
// PostgreSQL off it reports "" when the account has none, a note otherwise.
func (s *Service) applyPG(ctx context.Context, a *store.Account) (string, error) {
	req, err := s.PGAccountRequest(ctx, a)
	if err != nil {
		return "", err
	}
	_, err = s.agent.PGAccountApply(ctx, req)
	switch {
	case status.Code(err) == codes.NotFound && len(req.GetDatabases()) == 0 && len(req.GetUsers()) == 0:
		return "", nil
	case status.Code(err) == codes.NotFound:
		return "PostgreSQL skipped: " + status.Convert(err).Message(), nil
	case err != nil:
		return "", permanentIfRefused(err)
	}
	return fmt.Sprintf("PostgreSQL: %d database(s), %d user(s)", len(req.GetDatabases()), len(req.GetUsers())), nil
}

// permanentIfRefused stops retrying when the agent refused the request
// itself: retrying cannot help.
func permanentIfRefused(err error) error {
	switch status.Code(err) {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.PermissionDenied:
		return jobs.Permanent(err)
	}
	return err
}

// Apply makes MariaDB hold the account's databases and users. It reports
// "skipped" when MariaDB is not installed.
func (s *Service) Apply(ctx context.Context, a *store.Account) (string, error) {
	req, err := s.AccountRequest(ctx, a)
	if err != nil {
		return "", err
	}
	_, err = s.agent.MySQLAccountApply(ctx, req)
	var res string
	switch {
	case status.Code(err) == codes.NotFound:
		res = "skipped: MariaDB is not installed"
	case err != nil:
		return "", permanentIfRefused(err)
	default:
		res = fmt.Sprintf("applied: %d database(s), %d user(s)", len(req.GetDatabases()), len(req.GetUsers()))
	}
	pg, err := s.applyPG(ctx, a)
	if err != nil {
		return "", err
	}
	if pg != "" {
		res += "; " + pg
	}
	return res, nil
}

func (s *Service) applyJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p applyPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if a.Status == store.AccountTerminating {
		return map[string]string{"skipped": "account is being terminated"}, nil
	}
	res, err := s.Apply(ctx, a)
	if err != nil {
		return nil, err
	}
	r.Logf("databases %s", res)
	return map[string]string{"databases": res}, nil
}

func (s *Service) dropJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p dropPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" || p.Database == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil // terminating dropped everything
	}
	if err != nil {
		return nil, err
	}
	if p.Engine == "" {
		p.Engine = store.EngineMySQL
	}
	if _, err := s.db.DatabaseByName(ctx, p.Engine, p.Database); err == nil {
		// Made again after the delete: keep the new one.
		return map[string]string{"skipped": p.Database + " exists again"}, nil
	}
	r.Logf("dropping database %s", p.Database)
	var res interface{ GetDropped() bool }
	if p.Engine == store.EnginePG {
		res, err = s.agent.PGDatabaseDrop(ctx, &agentv1.PGDatabaseDropRequest{Username: a.Username, Database: p.Database})
	} else {
		res, err = s.agent.MySQLDatabaseDrop(ctx, &agentv1.MySQLDatabaseDropRequest{Username: a.Username, MysqlServer: a.DBServerID, Database: p.Database})
	}
	switch {
	case status.Code(err) == codes.NotFound:
		return map[string]string{"skipped": "the database server is not installed or is off"}, nil
	case err != nil:
		return nil, permanentIfRefused(err)
	}
	return map[string]any{"database": p.Database, "dropped": res.GetDropped()}, nil
}

// dumpAccount reads a dump job's payload and finds its account.
func (s *Service) dumpAccount(ctx context.Context, j *jobs.Job) (dumpPayload, *store.Account, error) {
	var p dumpPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" || p.Database == "" {
		return p, nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return p, nil, jobs.Permanent(errors.New("the account is gone"))
	}
	return p, a, err
}

// exportJob dumps a database into the account's home; its result has the path.
func (s *Service) exportJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	p, a, err := s.dumpAccount(ctx, j)
	if err != nil {
		return nil, err
	}
	r.Logf("exporting database %s", p.Database)
	res, err := s.agent.MySQLDatabaseExport(ctx, &agentv1.MySQLDatabaseExportRequest{Username: a.Username, MysqlServer: a.DBServerID, Database: p.Database, Postgresql: p.Engine == store.EnginePG})
	switch {
	case status.Code(err) == codes.NotFound:
		return nil, jobs.Permanent(errors.New("the database server is not installed"))
	case err != nil:
		return nil, permanentIfRefused(err)
	}
	return map[string]any{"database": p.Database, "path": res.GetPath(), "size": res.GetSize()}, nil
}

// importJob runs a dump from the account's home in a database.
func (s *Service) importJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	p, a, err := s.dumpAccount(ctx, j)
	if err != nil {
		return nil, err
	}
	r.Logf("importing %s into database %s", p.Path, p.Database)
	_, err = s.agent.MySQLDatabaseImport(ctx, &agentv1.MySQLDatabaseImportRequest{Username: a.Username, MysqlServer: a.DBServerID, Database: p.Database, Path: p.Path, Postgresql: p.Engine == store.EnginePG})
	switch {
	case status.Code(err) == codes.NotFound:
		return nil, jobs.Permanent(errors.New("the database server is not installed"))
	case err != nil:
		return nil, permanentIfRefused(err)
	}
	return map[string]any{"database": p.Database, "path": p.Path}, nil
}

// maintainJob checks, repairs or optimizes a database's tables. Its result
// names the tables MariaDB had something to say about.
func (s *Service) maintainJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p maintainPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" || p.Database == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	r.Logf("%s of database %s", p.Action, p.Database)
	res, err := s.agent.MySQLDatabaseMaintain(ctx, &agentv1.MySQLDatabaseMaintainRequest{Username: a.Username, MysqlServer: a.DBServerID, Database: p.Database, Action: p.Action})
	switch {
	case status.Code(err) == codes.NotFound:
		return nil, jobs.Permanent(errors.New("MariaDB is not installed"))
	case err != nil:
		return nil, permanentIfRefused(err)
	}
	problems := []TableProblem{}
	errs := 0
	for _, t := range res.GetTables() {
		if t.GetType() == "status" {
			continue
		}
		r.Logf("%s: %s: %s", t.GetTable(), t.GetType(), t.GetText())
		if t.GetType() == "error" {
			errs++
		}
		if len(problems) < maxProblems {
			problems = append(problems, TableProblem{Table: t.GetTable(), Type: t.GetType(), Text: t.GetText()})
		}
	}
	return map[string]any{"database": p.Database, "action": p.Action, "tables": len(res.GetTables()), "errors": errs, "problems": problems}, nil
}

func (s *Service) expireJob(ctx context.Context, _ *jobs.Job, _ jobs.Reporter) (any, error) {
	res, err := s.agent.MySQLSignonExpire(ctx, &agentv1.MySQLSignonExpireRequest{})
	if status.Code(err) == codes.NotFound {
		return map[string]string{"skipped": "MariaDB is not installed"}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]uint32{"dropped": res.GetDropped()}
	// a node makes the sign-on users of its accounts (ADR-0159): they expire there too; a node that does not answer is tried next time
	ns, err := s.db.Nodes(ctx)
	if err != nil {
		return out, err
	}
	for _, n := range ns {
		if n.Status != store.NodeOnline {
			continue
		}
		if r, err := s.agent.MySQLSignonExpire(store.WithNode(ctx, n.ID), &agentv1.MySQLSignonExpireRequest{}); err == nil {
			out["dropped_on_nodes"] += r.GetDropped()
		}
	}
	return out, nil
}

// RemoveAccount drops all databases and users of an account from MariaDB
// and PostgreSQL (when the account is terminated).
func (s *Service) RemoveAccount(ctx context.Context, username string) (string, error) {
	res, err := s.agent.MySQLAccountRemove(ctx, &agentv1.MySQLAccountRemoveRequest{Username: username, MysqlServer: store.DBServerFrom(ctx)})
	var out string
	switch {
	case status.Code(err) == codes.NotFound:
		out = "skipped: MariaDB is not installed"
	case err != nil:
		return "", permanentIfRefused(err)
	default:
		out = fmt.Sprintf("removed %d database(s) and %d user(s)", res.GetDatabases(), res.GetUsers())
	}
	pg, err := s.agent.PGAccountRemove(ctx, &agentv1.PGAccountRemoveRequest{Username: username})
	switch {
	case status.Code(err) == codes.NotFound:
	case err != nil:
		return "", permanentIfRefused(err)
	default:
		out += fmt.Sprintf("; PostgreSQL: removed %d database(s) and %d user(s)", pg.GetDatabases(), pg.GetUsers())
	}
	return out, nil
}
