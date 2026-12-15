// Package dbservers keeps the external MariaDB servers an account's databases may live on (ADM-DB-06, ADR-0118). The admin adds a server with
// an admin account on it, tests it, and may make it the default for new accounts. An account keeps the server it was made on: moving
// databases between servers is not offered. The admin account's password is sealed with the master key, never returned and never in the audit log;
// the agent keeps the profiles in a root-only file and connects with them, always over TLS with the certificate checked.
package dbservers

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode"

	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

const (
	// MaxServers bounds the profiles.
	MaxServers = 10
	maxName    = 60
	adPrefix   = "db-server:"
)

// Service manages the servers.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	box   *secretbox.Box
	agent agentrpc.Client
	Log   *slog.Logger
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, box *secretbox.Box, ag agentrpc.Client) *Service {
	return &Service{db: db, audit: rec, box: box, agent: ag}
}

// Server is a server as the admin sees it; the password is never shown.
type Server struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	AdminUser  string `json:"admin_user"`
	CA         string `json:"ca"`
	ClientHost string `json:"client_host"`
	Default    bool   `json:"default"`
	Accounts   int    `json:"accounts"`
}

// Input makes or changes a server. On a change an empty password keeps the saved one.
type Input struct {
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	AdminUser  string `json:"admin_user"`
	Password   string `json:"password"`
	CA         string `json:"ca"`
	ClientHost string `json:"client_host"`
}

// TestResult is what a test found.
type TestResult struct {
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "db_server", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func cleanName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > maxName || strings.ContainsFunc(s, unicode.IsControl) {
		return "", bad("name", "a name of up to 60 characters")
	}
	return s, nil
}

func (s *Service) seal(id, password string) string {
	return base64.StdEncoding.EncodeToString(s.box.Seal([]byte(password), []byte(adPrefix+id)))
}

func (s *Service) open(d store.DBServer) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(d.Password)
	if err != nil {
		return "", err
	}
	b, err := s.box.Open(raw, []byte(adPrefix+d.ID))
	return string(b), err
}

func (s *Service) profile(d store.DBServer) (*agentv1.MySQLServerProfile, error) {
	pw, err := s.open(d)
	if err != nil {
		return nil, fmt.Errorf("the password of %s cannot be read: %w", d.Name, err)
	}
	return &agentv1.MySQLServerProfile{Id: d.ID, Host: d.Host, Port: int32(d.Port), User: d.AdminUser, Password: pw, Ca: d.CA, ClientHost: d.ClientHost}, nil //nolint:gosec // G115: a port
}

// Push gives the agent the servers as they are in the database.
func (s *Service) Push(ctx context.Context) error {
	ds, err := s.db.DBServers(ctx)
	if err != nil {
		return err
	}
	return s.pushList(ctx, ds)
}

func (s *Service) pushList(ctx context.Context, ds []store.DBServer) error {
	req := &agentv1.MySQLServersApplyRequest{}
	for _, d := range ds {
		p, err := s.profile(d)
		if err != nil {
			return err
		}
		req.Servers = append(req.Servers, p)
	}
	_, err := s.agent.MySQLServersApply(ctx, req)
	return err
}

// DefaultID is the server new accounts get; "" is this server's own.
func (s *Service) DefaultID(ctx context.Context) string {
	id, err := s.db.DefaultDBServerID(ctx)
	if err != nil && s.Log != nil {
		s.Log.Warn("default database server", "err", err)
	}
	return id
}

func (s *Service) view(ctx context.Context, d store.DBServer) (Server, error) {
	n, err := s.db.AccountsOnDBServer(ctx, d.ID)
	return Server{ID: d.ID, Name: d.Name, Host: d.Host, Port: d.Port, AdminUser: d.AdminUser, CA: d.CA, ClientHost: d.ClientHost, Default: d.IsDefault, Accounts: n}, err
}

// List returns the servers.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Server, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ds, err := s.db.DBServers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Server, 0, len(ds))
	for _, d := range ds {
		v, err := s.view(ctx, d)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) agentErr(err error) error {
	if err == nil {
		return nil
	}
	return apperr.NewConflict("db_server_refused", status.Convert(err).Message())
}

// Test signs in to a server that is not kept and reports what MariaDB there says.
func (s *Service) Test(ctx context.Context, p *auth.Principal, in Input) (*TestResult, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if in.Password == "" {
		return nil, bad("password", "the admin account's password")
	}
	if err := checkShape(in); err != nil {
		return nil, err
	}
	r, err := s.agent.MySQLServerTest(ctx, &agentv1.MySQLServerTestRequest{Server: &agentv1.MySQLServerProfile{
		Id: "test", Host: strings.TrimSpace(in.Host), Port: int32(in.Port), User: in.AdminUser, Password: in.Password, Ca: in.CA, ClientHost: strings.TrimSpace(in.ClientHost), //nolint:gosec // G115: a port
	}})
	if err != nil {
		return &TestResult{OK: false, Detail: status.Convert(err).Message()}, nil //nolint:nilerr // the answer of the test is the refusal
	}
	return &TestResult{OK: true, Version: r.GetVersion()}, nil
}

// checkShape refuses a profile the agent would refuse, before anything is tried over the network.
func checkShape(in Input) error {
	err := agent.CheckMySQLServer(agent.MySQLServer{ID: "check", Host: strings.TrimSpace(in.Host), Port: in.Port, User: strings.TrimSpace(in.AdminUser), Password: "x", CA: strings.TrimSpace(in.CA), ClientHost: strings.TrimSpace(in.ClientHost)})
	if err != nil {
		return bad("server", strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": "))
	}
	return nil
}

func (s *Service) toStore(id string, in Input) (*store.DBServer, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return nil, err
	}
	return &store.DBServer{ID: id, Name: name, Host: strings.ToLower(strings.TrimSpace(in.Host)), Port: in.Port, AdminUser: strings.TrimSpace(in.AdminUser), CA: strings.TrimSpace(in.CA), ClientHost: strings.TrimSpace(in.ClientHost)}, nil
}

// Create adds a server after signing in to it with the admin account.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in Input) (*Server, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	u := strings.ToLower(ids.New())
	d, err := s.toStore("db"+u[len(u)-10:], in) // the id is the name the agent knows the server by
	if err != nil {
		return nil, err
	}
	if in.Password == "" {
		return nil, bad("password", "the admin account's password")
	}
	existing, err := s.db.DBServers(ctx)
	if err != nil {
		return nil, err
	}
	if len(existing) >= MaxServers {
		return nil, apperr.NewConflict("limit_reached", "at most 10 external database servers")
	}
	d.Password = s.seal(d.ID, in.Password)
	t, err := s.Test(ctx, p, in)
	if err != nil {
		return nil, err
	}
	if !t.OK {
		return nil, apperr.NewConflict("db_server_refused", t.Detail)
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertDBServer(ctx, tx, d); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return apperr.NewConflict("name_taken", "a database server with this name exists")
			}
			return err
		}
		if err := s.pushList(ctx, append(existing, *d)); err != nil {
			return s.agentErr(err)
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "db_server.create", d.ID, map[string]any{"name": d.Name, "host": d.Host, "port": d.Port, "admin_user": d.AdminUser, "client_host": d.ClientHost, "version": t.Version}))
	})
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, *d)
	return &v, err
}

// Update changes a server's address, account or certificate; an empty password keeps the old one. The new settings are tested first.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Input) (*Server, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	old, err := s.db.DBServerByID(ctx, id)
	if err != nil {
		return nil, err
	}
	d, err := s.toStore(id, in)
	if err != nil {
		return nil, err
	}
	d.IsDefault, d.CreatedAt = old.IsDefault, old.CreatedAt
	test := in
	if in.Password == "" {
		d.Password = old.Password
		if test.Password, err = s.open(*old); err != nil {
			return nil, err
		}
	} else {
		d.Password = s.seal(id, in.Password)
	}
	t, err := s.Test(ctx, p, test)
	if err != nil {
		return nil, err
	}
	if !t.OK {
		return nil, apperr.NewConflict("db_server_refused", t.Detail)
	}
	all, err := s.db.DBServers(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			all[i] = *d
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateDBServer(ctx, tx, d); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return apperr.NewConflict("name_taken", "a database server with this name exists")
			}
			return err
		}
		if err := s.pushList(ctx, all); err != nil {
			return s.agentErr(err)
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "db_server.update", id, map[string]any{"name": d.Name, "host": d.Host, "port": d.Port, "admin_user": d.AdminUser, "client_host": d.ClientHost, "password_changed": in.Password != ""}))
	})
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, *d)
	return &v, err
}

// SetDefault makes a server the one new accounts get, or (id empty) this server's own again.
func (s *Service) SetDefault(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDefaultDBServer(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "db_server.default", id, nil))
	})
}

// Delete removes a server that no account is on.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	d, err := s.db.DBServerByID(ctx, id)
	if err != nil {
		return err
	}
	if n, err := s.db.AccountsOnDBServer(ctx, id); err != nil {
		return err
	} else if n > 0 {
		return apperr.NewConflict("in_use", fmt.Sprintf("%d account(s) have their databases on this server", n))
	}
	all, err := s.db.DBServers(ctx)
	if err != nil {
		return err
	}
	rest := all[:0:0]
	for _, x := range all {
		if x.ID != id {
			rest = append(rest, x)
		}
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteDBServer(ctx, tx, id); err != nil {
			return err
		}
		if err := s.pushList(ctx, rest); err != nil {
			return s.agentErr(err)
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "db_server.delete", id, map[string]any{"name": d.Name}))
	})
}
