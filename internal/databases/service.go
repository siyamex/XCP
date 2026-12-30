// Package databases manages the MariaDB and PostgreSQL databases and users
// of accounts (USR-DB-01..04, 08, ADM-DB-07..09; ADR-0006, ADR-0058). The
// panel database is the source of truth; jobs make the servers match it
// through the agent (jobs.go).
package databases

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Features of the feature list that switch database management on.
const (
	FeatureMySQL      = "mysql"
	FeaturePHPMyAdmin = "phpmyadmin"
	FeaturePostgreSQL = "postgresql"
)

// PrivilegeSelect is PostgreSQL's read-only grant; ALL is the other one.
const PrivilegeSelect = "SELECT"

// Access is one user's privileges on one database.
type Access struct {
	ID         string   `json:"id"`   // the other side: the user's ID in a Database, the database's in a User
	Name       string   `json:"name"` // its name
	Privileges []string `json:"privileges"`
}

// Database is the API view of a database.
type Database struct {
	ID        string    `json:"id"`
	AccountID string    `json:"account_id"`
	Engine    string    `json:"engine"` // mysql or pgsql
	Name      string    `json:"name"`
	SizeBytes *int64    `json:"size_bytes"` // nil: the database server did not say
	Users     []Access  `json:"users"`
	CreatedAt time.Time `json:"created_at"`
	JobID     string    `json:"job_id,omitempty"`
}

// User is the API view of a database user.
type User struct {
	ID        string    `json:"id"`
	AccountID string    `json:"account_id"`
	Engine    string    `json:"engine"`
	Name      string    `json:"name"`
	Databases []Access  `json:"databases"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	JobID     string    `json:"job_id,omitempty"`
}

// Overview is everything the databases page shows.
type Overview struct {
	Prefix     string     `json:"prefix"` // "<username>_": every name starts with it
	Databases  []Database `json:"databases"`
	Users      []User     `json:"users"`
	Privileges []string   `json:"privileges"` // what a grant may list, besides "ALL"
	MaxDBs     *int64     `json:"max_databases"`
	MaxUsers   *int64     `json:"max_users"`
	Server     string     `json:"server"`                    // "ok", or why sizes are missing
	Host       string     `json:"host"`                      // what applications connect to
	Port       int        `json:"port"`                      // 0: the default of the server (3306), or the socket for localhost
	External   string     `json:"external_server,omitempty"` // the name of the external server the databases are on (ADM-DB-06)
	PHPMyAdmin bool       `json:"phpmyadmin"`
	PostgreSQL bool       `json:"postgresql"` // the account may make PostgreSQL databases
	PGHost     string     `json:"pg_host"`
	Adminer    bool       `json:"adminer"` // the caller may open Adminer, for PostgreSQL databases
}

// GrantInput sets a user's privileges on a database.
type GrantInput struct {
	Privileges []string `json:"privileges"` // ["ALL"] or names from Overview.Privileges
}

// WizardInput creates a database and a user with privileges on it in one step (USR-DB-03).
type WizardInput struct {
	Engine     string   `json:"engine"` // mysql (default) or pgsql
	Database   string   `json:"database"`
	User       string   `json:"user"`
	Password   string   `json:"password"`
	Privileges []string `json:"privileges"` // empty: ALL
}

// WizardResult is what an application needs to connect.
type WizardResult struct {
	Database Database `json:"database"`
	User     User     `json:"user"`
	Host     string   `json:"host"`
	Port     int      `json:"port"` // 0: the default; set for databases on an external server
	JobID    string   `json:"job_id"`
}

// Status is the database server as the admin sees it.
type Status struct {
	Installed  bool   `json:"installed"`
	Version    string `json:"version,omitempty"`
	PHPMyAdmin string `json:"phpmyadmin,omitempty"` // installed version
	Detail     string `json:"detail,omitempty"`
	Remote     bool   `json:"remote"` // MariaDB listens on every address
}

// ConnectHost is where applications on this server reach MariaDB;
// PGConnectHost PostgreSQL (by password on the loopback).
const (
	ConnectHost   = "localhost"
	PGConnectHost = "127.0.0.1"
)

// Service manages databases and database users.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	jobs  *jobs.Queue
	agent agentrpc.Client
	box   *secretbox.Box
}

// NewService returns a databases service. box encrypts the stored password hashes.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, box: box}
}

func badField(field, code, msg string) error {
	return &validate.Error{Field: field, Code: code, Message: msg}
}

func event(c auth.Client, p *auth.Principal, action, accountID, targetType, targetID string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: targetType, TargetID: targetID, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// access loads an account the caller may manage: admins the admin-owned
// accounts, users their own account if its feature list has feature.
// Anything else looks like "not found".
func (s *Service) access(ctx context.Context, p *auth.Principal, accountID, feature string) (*store.Account, plans.Limits, error) {
	if p == nil {
		return nil, plans.Limits{}, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, plans.Limits{}, err
	}
	lim, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, plans.Limits{}, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, plans.Limits{}, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, plans.Limits{}, store.ErrNotFound
		}
		if !slices.Contains(features, feature) {
			return nil, plans.Limits{}, apperr.ErrForbidden
		}
	default:
		return nil, plans.Limits{}, apperr.ErrForbidden
	}
	return a, lim, nil
}

// changeable refuses changes while the account is being set up or removed.
func changeable(a *store.Account) error {
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	return nil
}

func featureOf(engine string) string {
	if engine == store.EnginePG {
		return FeaturePostgreSQL
	}
	return FeatureMySQL
}

func (s *Service) forChange(ctx context.Context, p *auth.Principal, accountID, engine string) (*store.Account, plans.Limits, error) {
	a, lim, err := s.access(ctx, p, accountID, featureOf(engine))
	if err != nil {
		return nil, lim, err
	}
	return a, lim, changeable(a)
}

// engineOf checks an engine given by the caller; empty is MariaDB.
func engineOf(in string) (string, error) {
	switch in {
	case "", store.EngineMySQL:
		return store.EngineMySQL, nil
	case store.EnginePG:
		return store.EnginePG, nil
	}
	return "", badField("engine", validate.CodeFormat, "engine must be mysql or pgsql")
}

// pgOn reports whether the admin turned PostgreSQL on.
func (s *Service) pgOn(ctx context.Context) bool {
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := s.agent.PGStatus(sctx, &agentv1.PGStatusRequest{})
	return err == nil && st.GetEnabled()
}

// forCreate is forChange for making something of an engine, which for
// PostgreSQL must be on.
func (s *Service) forCreate(ctx context.Context, p *auth.Principal, accountID, in string) (*store.Account, plans.Limits, string, error) {
	engine, err := engineOf(in)
	if err != nil {
		return nil, plans.Limits{}, "", err
	}
	a, lim, err := s.forChange(ctx, p, accountID, engine)
	if err != nil {
		return nil, lim, "", err
	}
	if engine == store.EnginePG && !s.pgOn(ctx) {
		return nil, lim, "", apperr.NewConflict("pg_off", "PostgreSQL is off on this server")
	}
	return a, lim, engine, nil
}

func maxNames(engine string) (dbName, userName int) {
	if engine == store.EnginePG {
		return agent.MaxPGDatabase, agent.MaxPGUserName
	}
	return agent.MaxDatabaseName, agent.MaxDBUserName
}

// fullName turns what the user typed ("shop", or "alice_shop") into the
// name on the server, and checks it.
func fullName(username, in, field string, maxLen int) (string, error) {
	n := strings.ToLower(strings.TrimSpace(in))
	if n == "" {
		return "", badField(field, validate.CodeRequired, "a name is required")
	}
	if !strings.HasPrefix(n, username+"_") {
		n = username + "_" + n
	}
	if agent.CheckMySQLName(username, n, maxLen) != nil {
		return "", badField(field, validate.CodeFormat, "use a-z, 0-9 and _; with the prefix "+username+
			"_ the name has at most "+strconv.Itoa(maxLen)+" characters")
	}
	return n, nil
}

// privileges checks a privilege list of an engine; empty means ALL.
// PostgreSQL has ALL or SELECT (read-only).
func privileges(engine string, in []string) ([]string, error) {
	if len(in) == 0 {
		return []string{agent.PrivilegeAll}, nil
	}
	if engine == store.EnginePG {
		if len(in) == 1 {
			switch p := strings.ToUpper(strings.TrimSpace(in[0])); p {
			case agent.PrivilegeAll, PrivilegeSelect:
				return []string{p}, nil
			}
		}
		return nil, badField("privileges", validate.CodeFormat, "PostgreSQL takes ALL or SELECT (read-only)")
	}
	all := agent.MySQLPrivileges()
	out := make([]string, 0, len(in))
	for _, p := range in {
		p = strings.ToUpper(strings.TrimSpace(p))
		switch {
		case p == agent.PrivilegeAll && len(in) == 1:
		case slices.Contains(all, p):
		default:
			return nil, badField("privileges", validate.CodeFormat, "unknown privilege "+p+" (or ALL alone)")
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	// Every privilege listed is ALL.
	if len(out) == len(all) {
		return []string{agent.PrivilegeAll}, nil
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Index(all, a) - slices.Index(all, b) })
	return out, nil
}

func (s *Service) sealHash(engine, userID, password string) []byte {
	h := agent.NativePasswordHash(password)
	if engine == store.EnginePG {
		h = agent.ScramVerifier(password)
	}
	return s.box.Seal([]byte(h), []byte("db-user:"+userID))
}

// checkLimit refuses one more when the account has n and the package allows limit.
func checkLimit(n int, err error, limit *int64, what string) error {
	if err != nil || limit == nil {
		return err
	}
	if int64(n) >= *limit {
		return apperr.NewConflict("limit_reached", "the package allows no more "+what)
	}
	return nil
}

// Overview returns an account's databases, users and grants, with sizes
// from the database server when it answers.
func (s *Service) Overview(ctx context.Context, p *auth.Principal, accountID string) (Overview, error) {
	a, lim, err := s.access(ctx, p, accountID, FeatureMySQL)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{
		Prefix: a.Username + "_", Privileges: agent.MySQLPrivileges(), MaxDBs: lim.Databases, MaxUsers: lim.DBUsers,
		Host: ConnectHost, PGHost: PGConnectHost, Server: "ok",
	}
	pgFeature, tools := true, true
	if p.Login.Role != store.RoleAdmin {
		if _, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID); err != nil {
			tools = false
		} else {
			tools, pgFeature = slices.Contains(features, FeaturePHPMyAdmin), slices.Contains(features, FeaturePostgreSQL)
		}
	}
	o.PHPMyAdmin = tools
	if a.DBServerID != "" { // on an external MariaDB server: applications connect there, and phpMyAdmin does not reach it
		if d, err := s.db.DBServerByID(ctx, a.DBServerID); err == nil {
			o.Host, o.Port, o.External, o.PHPMyAdmin = d.Host, d.Port, d.Name, false
		}
	}
	o.PostgreSQL = pgFeature && s.pgOn(ctx)
	o.Adminer = o.PostgreSQL && tools
	dbs, err := s.db.ListDatabases(ctx, a.ID)
	if err != nil {
		return o, err
	}
	users, err := store.ListDBUsers(ctx, s.db.R, a.ID)
	if err != nil {
		return o, err
	}
	grants, err := store.AccountGrants(ctx, s.db.R, a.ID)
	if err != nil {
		return o, err
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sizes, err := s.agent.MySQLDatabaseSizes(sctx, &agentv1.MySQLDatabaseSizesRequest{Username: a.Username, MysqlServer: a.DBServerID})
	switch {
	case status.Code(err) == codes.NotFound:
		o.Server = "MariaDB is not installed"
	case err != nil:
		o.Server = "the database server did not answer: " + status.Convert(err).Message()
	}
	all := map[string]int64{} // "<engine>:<name>"
	for n, v := range sizes.GetSizes() {
		all[store.EngineMySQL+":"+n] = v
	}
	if slices.ContainsFunc(dbs, func(d store.Database) bool { return d.Engine == store.EnginePG }) {
		if pg, err := s.agent.PGDatabaseSizes(sctx, &agentv1.PGDatabaseSizesRequest{Username: a.Username}); err == nil {
			for n, v := range pg.GetSizes() {
				all[store.EnginePG+":"+n] = v
			}
		}
	}
	dbName, userName := map[string]string{}, map[string]string{}
	for _, d := range dbs {
		dbName[d.ID] = d.Name
	}
	for _, u := range users {
		userName[u.ID] = u.Name
	}
	byDB, byUser := map[string][]Access{}, map[string][]Access{}
	for _, g := range grants {
		byDB[g.DatabaseID] = append(byDB[g.DatabaseID], Access{ID: g.UserID, Name: userName[g.UserID], Privileges: g.Privileges})
		byUser[g.UserID] = append(byUser[g.UserID], Access{ID: g.DatabaseID, Name: dbName[g.DatabaseID], Privileges: g.Privileges})
	}
	o.Databases = make([]Database, 0, len(dbs))
	for _, d := range dbs {
		v := dbView(d, byDB[d.ID])
		if size, ok := all[d.Engine+":"+d.Name]; ok {
			v.SizeBytes = &size
		}
		o.Databases = append(o.Databases, v)
	}
	o.Users = make([]User, 0, len(users))
	for _, u := range users {
		o.Users = append(o.Users, userView(u, byUser[u.ID]))
	}
	return o, nil
}

func dbView(d store.Database, users []Access) Database {
	if users == nil {
		users = []Access{}
	}
	slices.SortFunc(users, func(a, b Access) int { return strings.Compare(a.Name, b.Name) })
	return Database{ID: d.ID, AccountID: d.AccountID, Engine: d.Engine, Name: d.Name, Users: users, CreatedAt: d.CreatedAt}
}

func userView(u store.DBUser, dbs []Access) User {
	if dbs == nil {
		dbs = []Access{}
	}
	slices.SortFunc(dbs, func(a, b Access) int { return strings.Compare(a.Name, b.Name) })
	return User{ID: u.ID, AccountID: u.AccountID, Engine: u.Engine, Name: u.Name, Databases: dbs, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt}
}

// insertDatabase adds a database row inside tx, within the package limit.
func insertDatabase(ctx context.Context, tx *sql.Tx, a *store.Account, lim plans.Limits, d *store.Database) error {
	n, err := store.CountDatabases(ctx, tx, a.ID)
	if err := checkLimit(n, err, lim.Databases, "databases"); err != nil {
		return err
	}
	if err := store.InsertDatabase(ctx, tx, d); errors.Is(err, store.ErrConflict) {
		return apperr.NewConflict("name_taken", "the account has a database "+d.Name+" already")
	} else if err != nil {
		return err
	}
	return nil
}

// CreateDatabase adds a database of an engine ("" is MariaDB).
func (s *Service) CreateDatabase(ctx context.Context, c auth.Client, p *auth.Principal, accountID, engine, name string) (Database, error) {
	a, lim, engine, err := s.forCreate(ctx, p, accountID, engine)
	if err != nil {
		return Database{}, err
	}
	d := &store.Database{ID: ids.New(), AccountID: a.ID, Engine: engine}
	maxDB, _ := maxNames(engine)
	if d.Name, err = fullName(a.Username, name, "name", maxDB); err != nil {
		return Database{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := insertDatabase(ctx, tx, a, lim, d); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "database.create", a.ID, "database", d.ID, map[string]any{"name": d.Name, "engine": engine}))
	})
	if err != nil {
		return Database{}, err
	}
	v := dbView(*d, nil)
	v.JobID = jobID
	return v, nil
}

func (s *Service) ownDatabase(ctx context.Context, p *auth.Principal, id string) (*store.Database, *store.Account, plans.Limits, error) {
	d, err := s.db.DatabaseByID(ctx, id)
	if err != nil {
		return nil, nil, plans.Limits{}, err
	}
	a, lim, err := s.forChange(ctx, p, d.AccountID, d.Engine)
	return d, a, lim, err
}

// mysqlOnly refuses what only MariaDB databases have yet (ADR-0058).
func mysqlOnly(d *store.Database) error {
	if d.Engine != store.EngineMySQL {
		return apperr.NewConflict("not_supported", "not available for PostgreSQL databases yet")
	}
	return nil
}

// RenameDatabase gives a database a new name. MariaDB moves the tables
// now, so the answer tells whether it worked; the job that follows moves
// the users' privileges to the new name.
func (s *Service) RenameDatabase(ctx context.Context, c auth.Client, p *auth.Principal, id, name string) (Database, error) {
	d, a, _, err := s.ownDatabase(ctx, p, id)
	if err != nil {
		return Database{}, err
	}
	maxDB, _ := maxNames(d.Engine)
	to, err := fullName(a.Username, name, "name", maxDB)
	if err != nil {
		return Database{}, err
	}
	if to == d.Name {
		return dbView(*d, nil), nil
	}
	if _, err := s.db.DatabaseByName(ctx, d.Engine, to); err == nil {
		return Database{}, apperr.NewConflict("name_taken", "the account has a database "+to+" already")
	}
	if d.Engine == store.EnginePG {
		_, err = s.agent.PGDatabaseRename(ctx, &agentv1.PGDatabaseRenameRequest{Username: a.Username, From: d.Name, To: to})
	} else {
		_, err = s.agent.MySQLDatabaseRename(ctx, &agentv1.MySQLDatabaseRenameRequest{Username: a.Username, MysqlServer: a.DBServerID, From: d.Name, To: to})
	}
	switch {
	case status.Code(err) == codes.InvalidArgument:
		return Database{}, apperr.NewConflict("rename_refused", status.Convert(err).Message())
	case status.Code(err) == codes.NotFound:
		return Database{}, apperr.NewConflict("no_server", "the database server is not installed or is off: "+status.Convert(err).Message())
	case err != nil:
		return Database{}, err
	}
	from := d.Name
	d.Name = to
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.RenameDatabase(ctx, tx, d.ID, to); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "database.rename", a.ID, "database", d.ID, map[string]any{"from": from, "to": to}))
	})
	if err != nil {
		return Database{}, err
	}
	v := dbView(*d, nil)
	v.JobID = jobID
	return v, nil
}

// DeleteDatabase removes a database with all its data.
func (s *Service) DeleteDatabase(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	d, a, _, err := s.ownDatabase(ctx, p, id)
	if err != nil {
		return "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteDatabase(ctx, tx, d.ID); err != nil { // its grants go with it
			return err
		}
		if _, err := s.enqueueDrop(ctx, tx, p.Login.ID, a.ID, d.Engine, d.Name); err != nil {
			return err
		}
		// The apply runs after the drop (same lock key): its end is the end.
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "database.delete", a.ID, "database", d.ID, map[string]any{"name": d.Name}))
	})
	return jobID, err
}

// insertUser adds a database user row inside tx, within the package limit.
func (s *Service) insertUser(ctx context.Context, tx *sql.Tx, a *store.Account, lim plans.Limits, u *store.DBUser) error {
	n, err := store.CountDBUsers(ctx, tx, a.ID)
	if err := checkLimit(n, err, lim.DBUsers, "database users"); err != nil {
		return err
	}
	if err := store.InsertDBUser(ctx, tx, u); errors.Is(err, store.ErrConflict) {
		return apperr.NewConflict("name_taken", "the account has a database user "+u.Name+" already")
	} else if err != nil {
		return err
	}
	return nil
}

func (s *Service) newUser(a *store.Account, engine, name, password, field string) (*store.DBUser, error) {
	u := &store.DBUser{ID: ids.New(), AccountID: a.ID, Engine: engine}
	_, maxUser := maxNames(engine)
	var err error
	if u.Name, err = fullName(a.Username, name, field, maxUser); err != nil {
		return nil, err
	}
	if err := validate.Password(password); err != nil {
		return nil, validate.WithField(err, "password")
	}
	u.PasswordEnc = s.sealHash(engine, u.ID, password)
	return u, nil
}

// ImportUser adds a MariaDB user that keeps the native password hash it had
// on another server (ADR-0062).
func (s *Service) ImportUser(ctx context.Context, c auth.Client, p *auth.Principal, accountID, name, nativeHash string) (User, error) {
	if err := agent.CheckNativeHash(nativeHash); err != nil {
		return User{}, badField("password", validate.CodeFormat, "not a MariaDB password hash")
	}
	a, lim, engine, err := s.forCreate(ctx, p, accountID, store.EngineMySQL)
	if err != nil {
		return User{}, err
	}
	u, err := s.newUser(a, engine, name, "placeholder password 0", "name")
	if err != nil {
		return User{}, err
	}
	u.PasswordEnc = s.box.Seal([]byte(nativeHash), []byte("db-user:"+u.ID))
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.insertUser(ctx, tx, a, lim, u); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dbuser.import", a.ID, "db_user", u.ID, map[string]any{"name": u.Name}))
	})
	if err != nil {
		return User{}, err
	}
	v := userView(*u, nil)
	v.JobID = jobID
	return v, nil
}

// CreateUser adds a database user of an engine ("" is MariaDB).
func (s *Service) CreateUser(ctx context.Context, c auth.Client, p *auth.Principal, accountID, engine, name, password string) (User, error) {
	a, lim, engine, err := s.forCreate(ctx, p, accountID, engine)
	if err != nil {
		return User{}, err
	}
	u, err := s.newUser(a, engine, name, password, "name")
	if err != nil {
		return User{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.insertUser(ctx, tx, a, lim, u); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dbuser.create", a.ID, "db_user", u.ID, map[string]any{"name": u.Name, "engine": engine}))
	})
	if err != nil {
		return User{}, err
	}
	v := userView(*u, nil)
	v.JobID = jobID
	return v, nil
}

func (s *Service) ownUser(ctx context.Context, p *auth.Principal, id string) (*store.DBUser, *store.Account, error) {
	u, err := s.db.DBUserByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	a, _, err := s.forChange(ctx, p, u.AccountID, u.Engine)
	return u, a, err
}

// SetPassword changes a database user's password.
func (s *Service) SetPassword(ctx context.Context, c auth.Client, p *auth.Principal, id, password string) (string, error) {
	u, a, err := s.ownUser(ctx, p, id)
	if err != nil {
		return "", err
	}
	if err := validate.Password(password); err != nil {
		return "", validate.WithField(err, "password")
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDBUserPassword(ctx, tx, u.ID, s.sealHash(u.Engine, u.ID, password)); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dbuser.password", a.ID, "db_user", u.ID, map[string]any{"name": u.Name}))
	})
	return jobID, err
}

// DeleteUser removes a database user.
func (s *Service) DeleteUser(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	u, a, err := s.ownUser(ctx, p, id)
	if err != nil {
		return "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteDBUser(ctx, tx, u.ID); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dbuser.delete", a.ID, "db_user", u.ID, map[string]any{"name": u.Name}))
	})
	return jobID, err
}

// SetGrant gives a user privileges on a database of the same account,
// replacing the ones it had there.
func (s *Service) SetGrant(ctx context.Context, c auth.Client, p *auth.Principal, userID, databaseID string, in GrantInput) (string, error) {
	u, a, err := s.ownUser(ctx, p, userID)
	if err != nil {
		return "", err
	}
	d, err := s.db.DatabaseByID(ctx, databaseID)
	if err != nil || d.AccountID != a.ID {
		return "", store.ErrNotFound
	}
	if d.Engine != u.Engine {
		return "", apperr.NewConflict("engine_mismatch", u.Name+" is a user of the other database server")
	}
	privs, err := privileges(d.Engine, in.Privileges)
	if err != nil {
		return "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetGrant(ctx, tx, store.DBGrant{UserID: u.ID, DatabaseID: d.ID, Privileges: privs}); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dbgrant.set", a.ID, "db_user", u.ID, map[string]any{
			"user": u.Name, "database": d.Name, "privileges": privs,
		}))
	})
	return jobID, err
}

// RevokeGrant takes a user's privileges on a database away.
func (s *Service) RevokeGrant(ctx context.Context, c auth.Client, p *auth.Principal, userID, databaseID string) (string, error) {
	u, a, err := s.ownUser(ctx, p, userID)
	if err != nil {
		return "", err
	}
	d, err := s.db.DatabaseByID(ctx, databaseID)
	if err != nil || d.AccountID != a.ID {
		return "", store.ErrNotFound
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteGrant(ctx, tx, u.ID, d.ID); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dbgrant.delete", a.ID, "db_user", u.ID, map[string]any{"user": u.Name, "database": d.Name}))
	})
	return jobID, err
}

// Wizard creates a database, a user and the user's privileges on it in one step.
func (s *Service) Wizard(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in WizardInput) (WizardResult, error) {
	a, lim, engine, err := s.forCreate(ctx, p, accountID, in.Engine)
	if err != nil {
		return WizardResult{}, err
	}
	d := &store.Database{ID: ids.New(), AccountID: a.ID, Engine: engine}
	maxDB, _ := maxNames(engine)
	if d.Name, err = fullName(a.Username, in.Database, "database", maxDB); err != nil {
		return WizardResult{}, err
	}
	u, err := s.newUser(a, engine, in.User, in.Password, "user")
	if err != nil {
		return WizardResult{}, err
	}
	privs, err := privileges(engine, in.Privileges)
	if err != nil {
		return WizardResult{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := insertDatabase(ctx, tx, a, lim, d); err != nil {
			return err
		}
		if err := s.insertUser(ctx, tx, a, lim, u); err != nil {
			return err
		}
		if err := store.SetGrant(ctx, tx, store.DBGrant{UserID: u.ID, DatabaseID: d.ID, Privileges: privs}); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "database.wizard", a.ID, "database", d.ID, map[string]any{
			"database": d.Name, "user": u.Name, "privileges": privs, "engine": engine,
		}))
	})
	if err != nil {
		return WizardResult{}, err
	}
	host, port := ConnectHost, 0
	if engine == store.EnginePG {
		host = PGConnectHost
	} else if a.DBServerID != "" {
		if d, err := s.db.DBServerByID(ctx, a.DBServerID); err == nil {
			host, port = d.Host, d.Port
		}
	}
	return WizardResult{
		Database: dbView(*d, []Access{{ID: u.ID, Name: u.Name, Privileges: privs}}),
		User:     userView(*u, []Access{{ID: d.ID, Name: d.Name, Privileges: privs}}),
		Host:     host, Port: port, JobID: jobID,
	}, nil
}

// Signon opens phpMyAdmin (USR-DB-04), or Adminer for PostgreSQL (ADR-0257), for an account's databases: the
// agent makes a temporary user and a one-time ticket, whose ID it returns.
func (s *Service) Signon(ctx context.Context, c auth.Client, p *auth.Principal, accountID, engine string) (ticket, host string, err error) {
	tool, feature := "phpMyAdmin", FeatureMySQL
	if engine == store.EnginePG {
		tool, feature = "Adminer", FeaturePostgreSQL
	}
	a, _, err := s.access(ctx, p, accountID, FeaturePHPMyAdmin)
	if err != nil {
		return "", "", err
	}
	if p.Login.Role == store.RoleUser {
		if _, _, err := s.access(ctx, p, accountID, feature); err != nil {
			return "", "", err
		}
	}
	if a.Status != store.AccountActive {
		return "", "", apperr.NewConflict("bad_status", tool+" opens only for an active account")
	}
	if a.NodeID != "" {
		// The node serves its own phpMyAdmin on its host name (ADR-0159); the ticket is made there, since the call names the account.
		n, err := s.db.NodeByID(ctx, a.NodeID)
		if err != nil {
			return "", "", err
		}
		switch {
		case n.Outbound:
			return "", "", apperr.NewConflict("node_unreachable", tool+" is not available for an account on a node behind NAT: browsers cannot reach the node")
		case n.Hostname == "":
			return "", "", apperr.NewConflict("node_unreachable", "the node has not told its host name yet; try again in a minute")
		}
		host = n.Hostname
	}
	if a.DBServerID != "" && engine == store.EngineMySQL {
		return "", "", apperr.NewConflict("external_server", "phpMyAdmin does not reach databases on an external database server: connect with a MariaDB client")
	}
	dbs, err := s.db.ListDatabases(ctx, a.ID)
	if err != nil {
		return "", "", err
	}
	names := make([]string, 0, len(dbs))
	for _, d := range dbs {
		if d.Engine == engine {
			names = append(names, d.Name)
		}
	}
	var res *agentv1.MySQLSignonResponse
	if engine == store.EnginePG {
		if len(names) == 0 {
			return "", "", apperr.NewConflict("no_databases", "make a PostgreSQL database first")
		}
		res, err = s.agent.PGSignon(ctx, &agentv1.PGSignonRequest{Username: a.Username, Databases: names})
	} else {
		res, err = s.agent.MySQLSignon(ctx, &agentv1.MySQLSignonRequest{Username: a.Username, MysqlServer: a.DBServerID, Databases: names})
	}
	if status.Code(err) == codes.NotFound {
		return "", "", apperr.NewConflict("not_installed", status.Convert(err).Message())
	}
	if err != nil {
		return "", "", err
	}
	_ = s.audit.Record(ctx, event(c, p, engine+".signon", a.ID, "account", a.ID, map[string]any{"databases": len(names)}))
	return res.GetTicket(), host, nil
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

// Status reports the database server and phpMyAdmin (admins only).
func (s *Service) Status(ctx context.Context, p *auth.Principal) (Status, error) {
	if err := admin(p); err != nil {
		return Status{}, err
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := s.agent.MySQLStatus(sctx, &agentv1.MySQLStatusRequest{})
	switch {
	case status.Code(err) == codes.NotFound:
		return Status{Detail: status.Convert(err).Message()}, nil
	case err != nil:
		return Status{Installed: true, Detail: "the database server did not answer: " + status.Convert(err).Message(), Remote: s.remoteEnabled(ctx)}, nil
	}
	return Status{Installed: true, Version: res.GetVersion(), PHPMyAdmin: res.GetPhpmyadmin(), Remote: s.remoteEnabled(ctx)}, nil
}

// SetRootPassword lets MariaDB's root in with this password (ADM-DB-09).
// Root on the server keeps getting in through the socket.
func (s *Service) SetRootPassword(ctx context.Context, c auth.Client, p *auth.Principal, password string) error {
	if err := admin(p); err != nil {
		return err
	}
	if err := validate.Password(password); err != nil {
		return validate.WithField(err, "password")
	}
	_, err := s.agent.MySQLRootPassword(ctx, &agentv1.MySQLRootPasswordRequest{PasswordHash: agent.NativePasswordHash(password)})
	if status.Code(err) == codes.NotFound {
		return apperr.NewConflict("not_installed", status.Convert(err).Message())
	}
	if err != nil {
		return err
	}
	return s.audit.Record(ctx, event(c, p, "mysql.root_password", "", "server", "mysql", nil))
}

// Maintain queues a check, repair or optimize of every table of a database
// (USR-DB-06, ADM-DB-04) and returns the job's ID; the job's result names
// the tables with a note, a warning or an error.
func (s *Service) Maintain(ctx context.Context, c auth.Client, p *auth.Principal, id, action string) (string, error) {
	d, a, _, err := s.ownDatabase(ctx, p, id)
	if err != nil {
		return "", err
	}
	if err := mysqlOnly(d); err != nil {
		return "", err
	}
	if err := agent.CheckMaintainAction(action); err != nil {
		return "", badField("action", validate.CodeFormat, "action must be check, repair or optimize")
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		// The account's lock key: after a pending create or rename of the database.
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobMaintain, maintainPayload{AccountID: a.ID, Database: d.Name, Action: action}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "database."+action, a.ID, "database", d.ID, map[string]any{"name": d.Name}))
	})
	return jobID, err
}

func (s *Service) enqueueDump(ctx context.Context, c auth.Client, p *auth.Principal, kind, action string, a *store.Account, d *store.Database, path string) (string, error) {
	var jobID string
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, kind, dumpPayload{AccountID: a.ID, Database: d.Name, Engine: d.Engine, Path: path}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		details := map[string]any{"name": d.Name}
		if path != "" {
			details["path"] = path
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, a.ID, "database", d.ID, details))
	})
	return jobID, err
}

// Export queues a dump of a database into the folder db-dumps of the
// account's home (USR-DB-07). The job's result has the file's path and size.
func (s *Service) Export(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	d, a, _, err := s.ownDatabase(ctx, p, id)
	if err != nil {
		return "", err
	}
	return s.enqueueDump(ctx, c, p, JobExport, "database.export", a, d, "")
}

// Import queues running a dump (.sql, .sql.gz, .sql.zst) from the account's
// home in a database. What the dump drops and creates is replaced; other
// tables stay.
func (s *Service) Import(ctx context.Context, c auth.Client, p *auth.Principal, id, path string) (string, error) {
	d, a, _, err := s.ownDatabase(ctx, p, id)
	if err != nil {
		return "", err
	}
	if err := changeable(a); err != nil {
		return "", err
	}
	clean, err := agent.CheckDumpPath(path)
	if err != nil {
		return "", badField("path", validate.CodeFormat, "give a .sql, .sql.gz or .sql.zst file in the home folder")
	}
	return s.enqueueDump(ctx, c, p, JobImport, "database.import", a, d, clean)
}
