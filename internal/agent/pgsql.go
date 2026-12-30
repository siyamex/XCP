package agent

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/validate"
)

// PostgreSQL (ADM-DB-07, USR-DB-08, ADR-0058): xcp-install installs it
// switched off; the admin turns it on. Each database d belongs to a NOLOGIN
// role "xcp:d"; a user with ALL is a member that works as that role inside
// d, a read-only user gets SELECT. The agent runs psql as postgres.
const (
	PsqlPath       = "/usr/bin/psql"
	RunuserPath    = "/usr/sbin/runuser"
	PGConfRoot     = "/etc/postgresql"
	PGStateFile    = "/etc/xcp/postgresql" // "on" while the admin has it on
	PGUnit         = "postgresql.service"
	PGOwnerPrefix  = "xcp:"
	MaxPGDatabase  = 59 // 63 bytes for a name, less the owner role's prefix
	MaxPGUserName  = 63
	pgStartWait    = 30 * time.Second
	pgVerifierIter = 4096
)

// PostgreSQL manages PostgreSQL and the databases and users of accounts.
type PostgreSQL struct {
	Psql      string // PsqlPath; missing means PostgreSQL is not installed
	ConfRoot  string // PGConfRoot: <version>/main holds the cluster's files
	StateFile string
	Run       *execx.Runner
	Services  ServiceManager
	Adminer   string // AdminerFile; missing means Adminer is not installed
	// TicketDir and TicketUser are phpMyAdmin's: Adminer runs in the same PHP pool.
	TicketDir, TicketUser string
	// SQL runs a script in a database as postgres and returns its rows,
	// tab-separated; nil runs psql. Tests set it.
	SQL func(ctx context.Context, db, script string) (string, error)
	mu  sync.Mutex
}

// PGAccount is everything of one account in PostgreSQL.
type PGAccount struct {
	Username  string
	Databases []string
	// IDs are the panel's IDs of the databases, by name. A database is
	// marked with its ID when made; one with another mark was not made for
	// this account (a former account of the same name left it) and is
	// never taken over.
	IDs    map[string]string
	Users  []PGUser
	Locked bool // suspended: users cannot log in
}

// PGUser is a login role with its SCRAM verifier and grants.
type PGUser struct {
	Name     string
	Verifier string
	Grants   []PGGrant
}

// PGGrant gives a user a database: everything, or read-only.
type PGGrant struct {
	Database string
	ReadOnly bool
}

// PGStatus is the server as the admin sees it.
type PGStatus struct {
	Installed bool
	Enabled   bool // the admin turned it on
	Running   bool
	Version   string // major version of the cluster
}

var (
	pgNameRe     = regexp.MustCompile(`^[a-z0-9_]+$`)
	pgIDRe       = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)
	pgVerifierRe = regexp.MustCompile(`^SCRAM-SHA-256\$[0-9]{4,7}:[A-Za-z0-9+/]+={0,2}\$[A-Za-z0-9+/]+={0,2}:[A-Za-z0-9+/]+={0,2}$`)
)

// CheckPGName checks a database or user name of an account.
func CheckPGName(username, name string, maxLen int) error {
	if err := CheckMySQLName(username, name, maxLen); err != nil {
		return err
	}
	if !pgNameRe.MatchString(name) {
		return invalid("%q: use a-z, 0-9 and _", name)
	}
	return nil
}

// ScramVerifier returns PostgreSQL's SCRAM-SHA-256 verifier of password.
func ScramVerifier(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return scramVerifier(password, salt, pgVerifierIter)
}

func scramVerifier(password string, salt []byte, iter int) string {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iter, sha256.Size)
	if err != nil {
		panic(err) // only for bad parameters, which are fixed here
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac(salted, "Client Key"))
	b := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$" + strconv.Itoa(iter) + ":" + b(salt) + "$" + b(stored[:]) + ":" + b(mac(salted, "Server Key"))
}

// CheckPGAccount validates an account's PostgreSQL state.
func CheckPGAccount(a PGAccount) error {
	if err := checkPGAccountName(a.Username); err != nil {
		return err
	}
	dbs := map[string]bool{}
	for _, d := range a.Databases {
		if err := CheckPGName(a.Username, d, MaxPGDatabase); err != nil {
			return err
		}
		if id, ok := a.IDs[d]; ok && !pgIDRe.MatchString(id) {
			return invalid("database %q: bad id", d)
		}
		dbs[d] = true
	}
	seen := map[string]bool{}
	for _, u := range a.Users {
		if err := CheckPGName(a.Username, u.Name, MaxPGUserName); err != nil {
			return err
		}
		if seen[u.Name] {
			return invalid("user %q is listed twice", u.Name)
		}
		seen[u.Name] = true
		if !pgVerifierRe.MatchString(u.Verifier) {
			return invalid("user %q: not a SCRAM-SHA-256 verifier", u.Name)
		}
		for _, g := range u.Grants {
			if !dbs[g.Database] {
				return invalid("user %q: grant on %q, which is not a database of the account", u.Name, g.Database)
			}
		}
	}
	return nil
}

func checkPGAccountName(username string) error {
	if validate.Username(username) != nil {
		return invalid("%q is not an account name", username)
	}
	return nil
}

func pgIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func pgLit(s string) string   { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func pgOwner(db string) string {
	return pgIdent(PGOwnerPrefix + db)
}

// pgState is what PostgreSQL has of an account.
type pgState struct {
	dbs, users, owners map[string]bool
	marks              map[string]string // database -> its comment
}

// pgMark is the comment that ties a database to the panel's database ID.
func pgMark(id string) string { return PGOwnerPrefix + id }

func pgStateQuery(username string) string {
	p := pgLit(username + `\_%`)
	o := pgLit(PGOwnerPrefix + username + `\_%`)
	return "SELECT 'u', rolname FROM pg_roles WHERE rolname LIKE " + p +
		" UNION ALL SELECT 'o', rolname FROM pg_roles WHERE rolname LIKE " + o +
		" UNION ALL SELECT 'd', datname || E'\\t' || coalesce(shobj_description(oid, 'pg_database'), '') FROM pg_database WHERE datname LIKE " + p + ";\n"
}

func parsePGState(out string) pgState {
	s := pgState{dbs: map[string]bool{}, users: map[string]bool{}, owners: map[string]bool{}, marks: map[string]string{}}
	for line := range strings.SplitSeq(out, "\n") {
		kind, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		switch kind {
		case "u":
			s.users[name] = true
		case "o":
			s.owners[strings.TrimPrefix(name, PGOwnerPrefix)] = true
		case "d":
			name, mark, _ := strings.Cut(name, "\t")
			s.dbs[name] = true
			s.marks[name] = mark
		}
	}
	return s
}

// pgPlan is the scripts that make PostgreSQL hold an account: global runs
// in the postgres database first, then perDB in each database, then drop
// in postgres again.
type pgPlan struct {
	global string
	perDB  map[string]string
	drop   string
}

func pgApplyPlan(a PGAccount, have pgState) (pgPlan, error) {
	var g strings.Builder
	for _, d := range a.Databases {
		id, marked := a.IDs[d]
		if have.dbs[d] && marked && have.marks[d] != pgMark(id) {
			return pgPlan{}, invalid("database %s exists already and was not made for this account; the admin must drop it", d)
		}
	}
	for _, d := range a.Databases {
		if !have.owners[d] {
			fmt.Fprintf(&g, "CREATE ROLE %s NOLOGIN;\n", pgOwner(d))
		}
		if !have.dbs[d] {
			fmt.Fprintf(&g, "CREATE DATABASE %s OWNER %s;\n", pgIdent(d), pgOwner(d))
			if id, ok := a.IDs[d]; ok {
				fmt.Fprintf(&g, "COMMENT ON DATABASE %s IS %s;\n", pgIdent(d), pgLit(pgMark(id)))
			}
		} else {
			fmt.Fprintf(&g, "ALTER DATABASE %s OWNER TO %s;\n", pgIdent(d), pgOwner(d))
		}
		fmt.Fprintf(&g, "REVOKE ALL ON DATABASE %s FROM PUBLIC;\n", pgIdent(d))
	}
	login := "LOGIN"
	if a.Locked {
		login = "NOLOGIN"
	}
	want := map[string]bool{}
	for _, u := range a.Users {
		want[u.Name] = true
		verb := "CREATE"
		if have.users[u.Name] {
			verb = "ALTER"
		}
		fmt.Fprintf(&g, "%s ROLE %s WITH %s NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD %s;\n", verb, pgIdent(u.Name), login, pgLit(u.Verifier))
		// Nothing of the account outside the panel: databases left over keep no member.
		wantDB := map[string]bool{}
		for _, d := range a.Databases {
			wantDB[d] = true
		}
		for _, d := range sortedKeys(have.owners) {
			if !wantDB[d] {
				fmt.Fprintf(&g, "REVOKE %s FROM %s;\n", pgOwner(d), pgIdent(u.Name))
			}
		}
		for _, d := range sortedKeys(have.dbs) {
			if !wantDB[d] {
				fmt.Fprintf(&g, "REVOKE CONNECT ON DATABASE %s FROM %s;\n", pgIdent(d), pgIdent(u.Name))
			}
		}
	}
	perDB := map[string]string{}
	for _, d := range a.Databases {
		var s strings.Builder
		s.WriteString("DO $xcp$ BEGIN IF EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'public') THEN\n")
		for _, u := range a.Users {
			ro, all := false, false
			for _, gr := range u.Grants {
				if gr.Database == d {
					ro, all = gr.ReadOnly, !gr.ReadOnly
				}
			}
			ui, oi, di := pgIdent(u.Name), pgOwner(d), pgIdent(d)
			switch {
			case all:
				fmt.Fprintf(&g, "GRANT %s TO %s;\nALTER ROLE %s IN DATABASE %s SET role = %s;\n", oi, ui, ui, di, pgLit(PGOwnerPrefix+d))
			case ro:
				fmt.Fprintf(&g, "REVOKE %s FROM %s;\nALTER ROLE %s IN DATABASE %s RESET role;\nGRANT CONNECT ON DATABASE %s TO %s;\n", oi, ui, ui, di, di, ui)
			default:
				fmt.Fprintf(&g, "REVOKE %s FROM %s;\nALTER ROLE %s IN DATABASE %s RESET role;\nREVOKE CONNECT ON DATABASE %s FROM %s;\n", oi, ui, ui, di, di, ui)
			}
			if ro {
				fmt.Fprintf(&s, "GRANT USAGE ON SCHEMA public TO %[1]s;\nGRANT SELECT ON ALL TABLES IN SCHEMA public TO %[1]s;\nGRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO %[1]s;\n"+
					"ALTER DEFAULT PRIVILEGES FOR ROLE %[2]s IN SCHEMA public GRANT SELECT ON TABLES TO %[1]s;\nALTER DEFAULT PRIVILEGES FOR ROLE %[2]s IN SCHEMA public GRANT SELECT ON SEQUENCES TO %[1]s;\n", ui, oi)
			} else if have.users[u.Name] {
				fmt.Fprintf(&s, "REVOKE SELECT ON ALL TABLES IN SCHEMA public FROM %[1]s;\nREVOKE SELECT ON ALL SEQUENCES IN SCHEMA public FROM %[1]s;\n"+
					"ALTER DEFAULT PRIVILEGES FOR ROLE %[2]s IN SCHEMA public REVOKE SELECT ON TABLES FROM %[1]s;\nALTER DEFAULT PRIVILEGES FOR ROLE %[2]s IN SCHEMA public REVOKE SELECT ON SEQUENCES FROM %[1]s;\n", ui, oi)
			}
		}
		s.WriteString("END IF; END $xcp$;\n")
		perDB[d] = s.String()
	}
	var drop strings.Builder
	for _, u := range sortedKeys(have.users) {
		if want[u] {
			continue
		}
		for d := range perDB {
			perDB[d] += "DROP OWNED BY " + pgIdent(u) + ";\n"
		}
		fmt.Fprintf(&drop, "DROP OWNED BY %[1]s;\nDROP ROLE %[1]s;\n", pgIdent(u))
	}
	// Owner roles stay with their databases: the drop job removes both.
	return pgPlan{global: g.String(), perDB: perDB, drop: drop.String()}, nil
}

func (p *PostgreSQL) psql() string {
	if p.Psql != "" {
		return p.Psql
	}
	return PsqlPath
}

func (p *PostgreSQL) stateFile() string {
	if p.StateFile != "" {
		return p.StateFile
	}
	return PGStateFile
}

func (p *PostgreSQL) confRoot() string {
	if p.ConfRoot != "" {
		return p.ConfRoot
	}
	return PGConfRoot
}

// cluster finds the main cluster's configuration folder and its version.
func (p *PostgreSQL) cluster() (dir, version string, err error) {
	dirs, _ := filepath.Glob(filepath.Join(p.confRoot(), "*", "main", "postgresql.conf"))
	if len(dirs) == 0 {
		return "", "", fmt.Errorf("%w: PostgreSQL has no cluster in %s", ErrNotInstalled, p.confRoot())
	}
	slices.Sort(dirs)
	dir = filepath.Dir(dirs[len(dirs)-1])
	return dir, filepath.Base(filepath.Dir(dir)), nil
}

func (p *PostgreSQL) enabled() bool {
	b, err := os.ReadFile(p.stateFile())
	return err == nil && strings.TrimSpace(string(b)) == "on"
}

// ready refuses work while PostgreSQL is not installed or is off.
func (p *PostgreSQL) ready() error {
	if p.SQL != nil {
		return nil
	}
	if _, err := os.Stat(p.psql()); err != nil {
		return fmt.Errorf("%w: PostgreSQL is not installed", ErrNotInstalled)
	}
	if !p.enabled() {
		return fmt.Errorf("%w: PostgreSQL is off; turn it on in the database settings", ErrNotInstalled)
	}
	return nil
}

func (p *PostgreSQL) sql(ctx context.Context, db, script string) (string, error) {
	if p.SQL != nil {
		return p.SQL(ctx, db, script)
	}
	res, err := p.Run.Run(ctx, execx.Cmd{
		Path:  RunuserPath,
		Args:  []string{"-u", "postgres", "--", p.psql(), "-X", "-q", "-A", "-t", "-F", "\t", "-v", "ON_ERROR_STOP=1", "-d", db, "-f", "-"},
		Stdin: strings.NewReader(script), Dir: "/", Timeout: 10 * time.Minute,
	})
	if err != nil {
		var ee *execx.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("psql: %s", strings.TrimSpace(string(res.Stderr)))
		}
		return "", err
	}
	return string(res.Stdout), nil
}

func (p *PostgreSQL) state(ctx context.Context, username string) (pgState, error) {
	out, err := p.sql(ctx, "postgres", pgStateQuery(username))
	if err != nil {
		return pgState{}, err
	}
	return parsePGState(out), nil
}

// ApplyAccount makes PostgreSQL hold the account's databases, users and
// grants. Databases it does not list stay: dropping one is DropDatabase.
func (p *PostgreSQL) ApplyAccount(ctx context.Context, a PGAccount) error {
	if err := CheckPGAccount(a); err != nil {
		return err
	}
	if err := p.ready(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	have, err := p.state(ctx, a.Username)
	if err != nil {
		return err
	}
	plan, err := pgApplyPlan(a, have)
	if err != nil {
		return err
	}
	if plan.global != "" {
		if _, err := p.sql(ctx, "postgres", plan.global); err != nil {
			return err
		}
	}
	for _, d := range sortedKeys(plan.perDB) {
		if _, err := p.sql(ctx, d, plan.perDB[d]); err != nil {
			return fmt.Errorf("database %s: %w", d, err)
		}
	}
	if plan.drop != "" {
		if _, err := p.sql(ctx, "postgres", plan.drop); err != nil {
			return err
		}
	}
	if a.Locked { // a suspended account signs in nowhere, Adminer included
		_, err = p.dropSignons(ctx, ssoPrefix+a.Username+"_", func(string) bool { return false })
	}
	return err
}

// DatabaseSizes returns the size in bytes of each database of an account.
func (p *PostgreSQL) DatabaseSizes(ctx context.Context, username string) (map[string]int64, error) {
	if err := checkPGAccountName(username); err != nil {
		return nil, err
	}
	if err := p.ready(); err != nil {
		return nil, err
	}
	out, err := p.sql(ctx, "postgres", "SELECT datname, pg_database_size(datname) FROM pg_database WHERE datname LIKE "+pgLit(username+`\_%`)+";\n")
	if err != nil {
		return nil, err
	}
	sizes := map[string]int64{}
	for line := range strings.SplitSeq(out, "\n") {
		name, n, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if v, err := strconv.ParseInt(n, 10, 64); ok && err == nil {
			sizes[name] = v
		}
	}
	return sizes, nil
}

func pgDropDatabase(d string) string {
	return fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE);\nDROP ROLE IF EXISTS %s;\n", pgIdent(d), pgOwner(d))
}

// DropDatabase drops a database of an account with its owner role.
func (p *PostgreSQL) DropDatabase(ctx context.Context, username, name string) (bool, error) {
	if err := CheckPGName(username, name, MaxPGDatabase); err != nil {
		return false, err
	}
	if err := p.ready(); err != nil {
		return false, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	have, err := p.state(ctx, username)
	if err != nil {
		return false, err
	}
	if !have.dbs[name] && !have.owners[name] {
		return false, nil
	}
	_, err = p.sql(ctx, "postgres", pgDropDatabase(name))
	return have.dbs[name], err
}

// RenameDatabase renames a database and its owner role; sessions on it end.
func (p *PostgreSQL) RenameDatabase(ctx context.Context, username, from, to string) error {
	if err := errors.Join(CheckPGName(username, from, MaxPGDatabase), CheckPGName(username, to, MaxPGDatabase)); err != nil {
		return err
	}
	if err := p.ready(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	have, err := p.state(ctx, username)
	if err != nil {
		return err
	}
	switch {
	case !have.dbs[from]:
		return invalid("database %s does not exist", from)
	case have.dbs[to]:
		return invalid("database %s exists already", to)
	}
	script := fmt.Sprintf("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = %s;\nALTER DATABASE %s RENAME TO %s;\n",
		pgLit(from), pgIdent(from), pgIdent(to))
	if have.owners[from] {
		script += fmt.Sprintf("ALTER ROLE %s RENAME TO %s;\n", pgOwner(from), pgOwner(to))
	}
	_, err = p.sql(ctx, "postgres", script)
	return err
}

// RemoveAccount drops every database and role of an account.
func (p *PostgreSQL) RemoveAccount(ctx context.Context, username string) (dbs, users int, err error) {
	if err := checkPGAccountName(username); err != nil {
		return 0, 0, err
	}
	if err := p.ready(); err != nil {
		return 0, 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.dropSignons(ctx, ssoPrefix+username+"_", func(string) bool { return false }); err != nil {
		return 0, 0, err
	}
	have, err := p.state(ctx, username)
	if err != nil {
		return 0, 0, err
	}
	var s strings.Builder
	for _, d := range sortedKeys(have.dbs) {
		s.WriteString(pgDropDatabase(d))
	}
	for _, d := range sortedKeys(have.owners) {
		if !have.dbs[d] {
			fmt.Fprintf(&s, "DROP ROLE IF EXISTS %s;\n", pgOwner(d))
		}
	}
	for _, u := range sortedKeys(have.users) {
		fmt.Fprintf(&s, "DROP OWNED BY %[1]s;\nDROP ROLE %[1]s;\n", pgIdent(u))
	}
	if s.Len() == 0 {
		return 0, 0, nil
	}
	if _, err := p.sql(ctx, "postgres", s.String()); err != nil {
		return 0, 0, err
	}
	return len(have.dbs), len(have.users), nil
}

// Status reports whether PostgreSQL is installed, on and running.
func (p *PostgreSQL) Status(ctx context.Context) (PGStatus, error) {
	var st PGStatus
	if _, err := os.Stat(p.psql()); err != nil {
		return st, nil //nolint:nilerr // not installed is a state, not an error
	}
	_, v, err := p.cluster()
	if err != nil {
		return st, nil //nolint:nilerr // installed without a cluster: shown as not installed
	}
	st.Installed, st.Version, st.Enabled = true, v, p.enabled()
	if us, err := p.Services.Status(ctx, "postgresql@"+v+"-main.service"); err == nil {
		st.Running = us.ActiveState == "active"
	}
	return st, nil
}

// PGHBA is the pg_hba.conf XCP writes: postgres by peer, everyone else by
// password, on this server only.
const PGHBA = `# Managed by XCP (ADR-0058). Changes are overwritten.
# TYPE  DATABASE  USER      ADDRESS        METHOD
local   all       postgres                 peer
local   all       all                      scram-sha-256
host    all       all       127.0.0.1/32   scram-sha-256
host    all       all       ::1/128        scram-sha-256
`

// PGConf is XCP's conf.d file.
const PGConf = `# Managed by XCP (ADR-0058). Changes are overwritten.
listen_addresses = 'localhost'
password_encryption = 'scram-sha-256'
`

// SetEnabled turns PostgreSQL on (XCP's access rules, started and enabled)
// or off (stopped and disabled; the data stays).
func (p *PostgreSQL) SetEnabled(ctx context.Context, on bool) (PGStatus, error) {
	if _, err := os.Stat(p.psql()); err != nil {
		return PGStatus{}, fmt.Errorf("%w: PostgreSQL is not installed", ErrNotInstalled)
	}
	dir, _, err := p.cluster()
	if err != nil {
		return PGStatus{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !on {
		if err := errors.Join(p.Services.Do(ctx, PGUnit, ActionStop), p.Services.Do(ctx, PGUnit, ActionDisable)); err != nil {
			return PGStatus{}, err
		}
		if _, err := writeFile(filepath.Dir(p.stateFile()), filepath.Base(p.stateFile()), "off\n", 0o644, ""); err != nil {
			return PGStatus{}, err
		}
		return p.Status(ctx)
	}
	hba := filepath.Join(dir, "pg_hba.conf")
	orig := hba + ".xcp-orig"
	if b, err := os.ReadFile(hba); err == nil && !bytes.HasPrefix(b, []byte("# Managed by XCP")) {
		if _, err := os.Stat(orig); errors.Is(err, fs.ErrNotExist) {
			if _, err := writeFile(dir, filepath.Base(orig), string(b), 0o640, "postgres"); err != nil {
				return PGStatus{}, err
			}
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "conf.d"), 0o755); err != nil { //nolint:gosec // G301: PostgreSQL reads it
		return PGStatus{}, err
	}
	_, err1 := writeFile(dir, "pg_hba.conf", PGHBA, 0o640, "postgres")
	_, err2 := writeFile(filepath.Join(dir, "conf.d"), "90-xcp.conf", PGConf, 0o644, "")
	if err := errors.Join(err1, err2); err != nil {
		return PGStatus{}, err
	}
	if _, err := writeFile(filepath.Dir(p.stateFile()), filepath.Base(p.stateFile()), "on\n", 0o644, ""); err != nil {
		return PGStatus{}, err
	}
	if err := errors.Join(p.Services.Do(ctx, PGUnit, ActionEnable), p.Services.Do(ctx, PGUnit, ActionRestart)); err != nil {
		return PGStatus{}, err
	}
	// Wait until it answers.
	deadline := time.Now().Add(pgStartWait)
	for {
		_, err := p.sql(ctx, "postgres", "SELECT 1;\n")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return PGStatus{}, fmt.Errorf("PostgreSQL did not start: %w", err)
		}
		select {
		case <-ctx.Done():
			return PGStatus{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return p.Status(ctx)
}
