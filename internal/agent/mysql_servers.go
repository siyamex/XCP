package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// External MariaDB servers (ADM-DB-06, ADR-0118). An account's databases may live on one: its calls to the agent name the server, and
// the agent connects to it over the network with the admin account the panel gave, instead of the socket of this server. The
// server is carried in the context (WithMySQLServer), so the account-level calls need no new parameter; the calls that are about this
// server's own MariaDB (tuning, processes, upgrade, listening) never take one.

// MySQLServersFile holds the profiles, root-only (it has the admin accounts' passwords).
const MySQLServersFile = "/etc/xcp/secrets/db-servers.json" //nolint:gosec // G101: a file path, not a credential

// MySQLServer is an external MariaDB server.
type MySQLServer struct {
	ID       string `json:"id"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	// CA is the PEM of the authority that signed the server's certificate; empty trusts the system's authorities. The certificate is always verified.
	CA string `json:"ca,omitempty"`
	// ClientHost is this web server as the database server sees it (an IP address or a network): the host the accounts' users are made for.
	ClientHost string `json:"client_host"`
}

type serverKey struct{}

// WithMySQLServer makes the account-level calls made with the returned context go to the server with this id ("" is this server's own).
func WithMySQLServer(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, serverKey{}, id)
}

func serverOf(ctx context.Context) string {
	id, _ := ctx.Value(serverKey{}).(string)
	return id
}

var serverIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// remote is the connection state of one external server.
type remote struct {
	mu  sync.Mutex // one statement at a time on this server, and not on the others: a slow server stalls nothing but its own accounts
	srv MySQLServer
	db  *sql.DB
}

// CheckMySQLServer validates a profile. The fake agent uses it too.
func CheckMySQLServer(s MySQLServer) error {
	if !serverIDRe.MatchString(s.ID) {
		return invalid("a database server id is lowercase letters, digits and dashes")
	}
	if _, err := validate.IP(s.Host); err != nil {
		if d, err := validate.Domain(s.Host); err != nil || d != s.Host {
			return invalid("%q is not a host name or an IP address", s.Host)
		}
	}
	if s.Port < 1 || s.Port > 65535 {
		return invalid("the port is 1 to 65535")
	}
	if !userRe.MatchString(s.User) || len(s.User) > 32 {
		return invalid("the admin user is letters, digits and underscores, up to 32 characters")
	}
	if s.Password == "" || len(s.Password) > 256 || strings.ContainsAny(s.Password, "\x00\r\n") {
		return invalid("the admin password is required, on one line")
	}
	if s.ClientHost == "" || s.ClientHost == anyHost {
		return invalid("give the address this server has toward the database server (an IP address or a network), not %%")
	}
	if err := CheckRemoteHost(s.ClientHost); err != nil {
		return err
	}
	if s.CA != "" {
		if len(s.CA) > 64<<10 || !x509.NewCertPool().AppendCertsFromPEM([]byte(s.CA)) {
			return invalid("the CA certificate is not PEM")
		}
	}
	return nil
}

var userRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func (s MySQLServer) dsnConfig() (*mysql.Config, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd = s.User, s.Password
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	cfg.InterpolateParams = true
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 10*time.Second, 10*time.Minute, 10*time.Minute
	tc := &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}
	if s.CA != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(s.CA)) {
			return nil, errors.New("the CA certificate is not PEM")
		}
		tc.RootCAs = pool
	}
	cfg.TLS = tc
	return cfg, nil
}

func (s MySQLServer) open() (*sql.DB, error) {
	cfg, err := s.dsnConfig()
	if err != nil {
		return nil, err
	}
	c, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(time.Minute)
	return db, nil
}

// SetServers replaces the profiles and keeps them in the servers file. A profile that did not change keeps its connection.
func (m *MySQL) SetServers(list []MySQLServer) error {
	seen := map[string]bool{}
	for _, s := range list {
		if err := CheckMySQLServer(s); err != nil {
			return err
		}
		if seen[s.ID] {
			return invalid("database server %s is listed twice", s.ID)
		}
		seen[s.ID] = true
	}
	if err := m.saveServers(list); err != nil {
		return err
	}
	m.applyServers(list)
	return nil
}

func (m *MySQL) applyServers(list []MySQLServer) {
	m.serversMu.Lock()
	defer m.serversMu.Unlock()
	next := map[string]*remote{}
	for _, s := range list {
		if old, ok := m.remotes[s.ID]; ok && old.srv == s {
			next[s.ID] = old
			continue
		}
		next[s.ID] = &remote{srv: s}
	}
	for id, old := range m.remotes {
		if cur, ok := next[id]; !ok || cur != old {
			old.mu.Lock()
			if old.db != nil {
				_ = old.db.Close()
			}
			old.mu.Unlock()
		}
	}
	m.remotes = next
}

func (m *MySQL) serversFile() string {
	if m.ServersFile != "" {
		return m.ServersFile
	}
	return MySQLServersFile
}

func (m *MySQL) saveServers(list []MySQLServer) error {
	if list == nil {
		list = []MySQLServer{}
	}
	b, err := json.Marshal(list) //nolint:gosec // G117: the file is the point: root-only, 0600, and holds the admin passwords
	if err != nil {
		return err
	}
	dir, err := fsx.OpenRoot(filepath.Dir(m.serversFile()))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.WriteFileAtomic(filepath.Base(m.serversFile()), b, 0o600)
}

// LoadServers reads the profiles kept by SetServers; a missing file is no profiles.
func (m *MySQL) LoadServers() error {
	b, err := os.ReadFile(m.serversFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []MySQLServer
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("%s: %w", m.serversFile(), err)
	}
	for _, s := range list {
		if err := CheckMySQLServer(s); err != nil {
			return fmt.Errorf("%s: %w", m.serversFile(), err)
		}
	}
	m.applyServers(list)
	return nil
}

func (m *MySQL) remoteFor(id string) *remote {
	m.serversMu.RLock()
	defer m.serversMu.RUnlock()
	return m.remotes[id]
}

// lock takes the lock of the server the context names (this one's, or an external one's) and returns its release.
func (m *MySQL) lock(ctx context.Context) func() {
	if id := serverOf(ctx); id != "" {
		if r := m.remoteFor(id); r != nil {
			r.mu.Lock()
			return r.mu.Unlock
		}
		return func() {} // unknown: the connection will say so
	}
	m.mu.Lock()
	return m.mu.Unlock
}

// clientHost is the host the users of the context's server are made for: "localhost" here, the profile's address elsewhere.
func (m *MySQL) clientHost(ctx context.Context) string {
	if id := serverOf(ctx); id != "" {
		if r := m.remoteFor(id); r != nil {
			return r.srv.ClientHost
		}
	}
	return "localhost"
}

// connectRemote returns a connection to an external server. The caller holds its lock.
func (m *MySQL) connectRemote(ctx context.Context, id string) (*sql.Conn, error) {
	r := m.remoteFor(id)
	if r == nil {
		return nil, invalid("there is no database server %q", id)
	}
	if r.db == nil {
		db, err := r.srv.open()
		if err != nil {
			return nil, err
		}
		r.db = db
	}
	c, err := r.db.Conn(ctx)
	if err != nil {
		_ = r.db.Close() // a new connection next time: the server may have been restarted or its address changed
		r.db = nil
		return nil, fmt.Errorf("database server %s: %w", id, err)
	}
	return c, nil
}

// TestServer connects with a profile that is not kept, and returns what MariaDB there says its version is.
func (m *MySQL) TestServer(ctx context.Context, s MySQLServer) (string, error) {
	if err := CheckMySQLServer(s); err != nil {
		return "", err
	}
	db, err := s.open()
	if err != nil {
		return "", err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var version string
	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return "", fmt.Errorf("cannot sign in to %s:%d: %w", s.Host, s.Port, err)
	}
	var grants int
	// The admin account must be able to make databases and users.
	rows, err := db.QueryContext(ctx, "SHOW GRANTS")
	if err != nil {
		return version, err
	}
	defer rows.Close()
	var all bool
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return version, err
		}
		grants++
		up := strings.ToUpper(g)
		if strings.Contains(up, "GRANT ALL PRIVILEGES ON *.*") && strings.Contains(up, "WITH GRANT OPTION") {
			all = true
		}
	}
	if !all {
		return version, invalid("the admin account needs ALL PRIVILEGES on *.* with GRANT OPTION")
	}
	return version, nil
}

// ServerIDs lists the profiles' ids (sorted).
func (m *MySQL) ServerIDs() []string {
	m.serversMu.RLock()
	defer m.serversMu.RUnlock()
	ids := make([]string, 0, len(m.remotes))
	for id := range m.remotes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// remoteClient gives the command line flags and environment that make a MariaDB client program (mariadb, mariadb-dump) talk to the
// context's server as user (the admin account when user is empty). For this server's own MariaDB it is nothing: the programs run as root over
// the socket. The password goes in the environment, not in the arguments, where every user of the server could read it. cleanup removes the
// temporary CA file; call it when the program has ended.
func (m *MySQL) remoteClient(ctx context.Context, user, password string) (args, env []string, cleanup func(), err error) {
	cleanup = func() {}
	id := serverOf(ctx)
	if id == "" {
		return nil, nil, cleanup, nil
	}
	r := m.remoteFor(id)
	if r == nil {
		return nil, nil, cleanup, invalid("there is no database server %q", id)
	}
	if user == "" {
		user, password = r.srv.User, r.srv.Password
	}
	args = []string{"--host=" + r.srv.Host, "--port=" + strconv.Itoa(r.srv.Port), "--user=" + user, "--ssl", "--ssl-verify-server-cert"}
	if r.srv.CA != "" {
		f, err := os.CreateTemp("", "xcp-dbca-*.pem") //nolint:forbidigo // removed after the command
		if err != nil {
			return nil, nil, cleanup, err
		}
		cleanup = func() { _ = os.Remove(f.Name()) }
		// A CA certificate is no secret, and a client that runs a dump reads it as the account.
		_, werr := f.WriteString(r.srv.CA)
		if err := errors.Join(werr, f.Chmod(0o644)); err != nil {
			f.Close()
			cleanup()
			return nil, nil, func() {}, err
		}
		f.Close()
		args = append(args, "--ssl-ca="+f.Name())
	}
	return args, append(slices.Clone(execx.SafeEnv), "MYSQL_PWD="+password), cleanup, nil
}
