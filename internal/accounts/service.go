// Package accounts manages hosting accounts (ADM-ACC-01..06, 09, 11). An
// account is a Linux user with a home folder and resource limits from its
// package, plus a panel login with the "user" role. Changes to the system
// run as jobs through the agent (jobs.go).
package accounts

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

// Account is the API view of an account.
type Account struct {
	ID            string    `json:"id"`
	Username      string    `json:"username"`
	UID           int       `json:"uid"`
	PrimaryDomain string    `json:"primary_domain"`
	Email         string    `json:"email"`
	PHPVersion    string    `json:"php_version"` // "" = server default
	PackageID     string    `json:"package_id"`
	PackageName   string    `json:"package_name"`
	Status        string    `json:"status"`
	StatusDetail  string    `json:"status_detail"`
	NodeID        string    `json:"node_id,omitempty"` // the node it lives on; empty: this server (ADR-0119)
	Demo          bool      `json:"demo"`              // read-only for its own logins (ADM-ACC-13)
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	OwnerID       string    `json:"owner_id,omitempty"` // the reseller who owns it; empty: the admins
	Tags          []string  `json:"tags,omitempty"`     // internal, for admins only
	JobID         string    `json:"job_id,omitempty"`   // the job started by the last change, if any
}

// CreateInput creates an account.
type CreateInput struct {
	Username   string `json:"username"`
	Domain     string `json:"domain"`
	PackageID  string `json:"package_id"`
	Email      string `json:"email"`
	Password   string `json:"password"`
	PHPVersion string `json:"php_version"`
	// NodeID places the account on another server (admin only, ADR-0119); empty: this server.
	NodeID string `json:"node_id"`
}

// UpdateInput changes an account's package, contact email and PHP version.
type UpdateInput struct {
	PackageID  string `json:"package_id"`
	Email      string `json:"email"`
	PHPVersion string `json:"php_version"`
}

// Job kinds.
const (
	JobApply     = "account.apply"     // create or update the Linux side to match the DB
	JobTerminate = "account.terminate" // remove the Linux side and the account
)

// Service manages accounts.
type Service struct {
	db      *store.DB
	audit   *audit.Recorder
	auth    *auth.Service
	plans   *plans.Service
	jobs    *jobs.Queue
	agent   agentrpc.Client
	domains *domains.Service
	zones   *zones.Service
	extras  []extra
	// skeleton returns the files a new account of an owner starts with.
	skeleton func(ctx context.Context, ownerID string) ([]byte, error)
	// defaultTasks is the server's process limit for accounts whose package
	// has none (fork-bomb protection, ADM-SEC-09); 0: none.
	defaultTasks func(ctx context.Context) int

	onActivated  func(ctx context.Context, a *store.Account)
	onStatus     func(ctx context.Context, a *store.Account, kind, reason string)
	onTerminated func(ctx context.Context, a *store.Account)
	// DefaultDBServer is the external MariaDB server new accounts get; empty or nil: this server's own (ADM-DB-06).
	DefaultDBServer func(ctx context.Context) string
	// Nodes answers for the nodes accounts may be placed on; nil: there are none.
	Nodes interface {
		Exists(ctx context.Context, id string) bool
		Online(ctx context.Context, id string) (bool, error)
		Full(ctx context.Context, id string) (bool, error)
		Pick(ctx context.Context, group string) (string, error) // "" when no node of the group has room
	}
	hooks Hooks
	move  *MoveDeps // moving accounts between nodes (ADR-0120); nil: not set up
}

// Extra is a service that keeps per-account state on the server beyond the
// Linux user and its websites, such as databases and mail.
type Extra interface {
	// Apply makes the server hold the account's state (a suspended account
	// included); the result is a short summary for the job.
	Apply(ctx context.Context, a *store.Account) (string, error)
	// RemoveAccount removes it when the account is terminated.
	RemoveAccount(ctx context.Context, username string) (string, error)
}

type extra struct {
	name string
	svc  Extra
}

// NewService returns an accounts service.
func NewService(db *store.DB, rec *audit.Recorder, a *auth.Service, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client,
	dom *domains.Service, zs *zones.Service,
) *Service {
	return &Service{db: db, audit: rec, auth: a, plans: pl, jobs: q, agent: ag, domains: dom, zones: zs}
}

// UseSkeletons sets where new accounts' home skeletons come from (ADM-ACC-15).
func (s *Service) UseSkeletons(f func(ctx context.Context, ownerID string) ([]byte, error)) {
	s.skeleton = f
}

// UseDefaultTasks sets the server's process limit for packages without one.
func (s *Service) UseDefaultTasks(f func(ctx context.Context) int) { s.defaultTasks = f }

// OnActivated sets a function called once when a new account becomes active.
func (s *Service) OnActivated(f func(ctx context.Context, a *store.Account)) { s.onActivated = f }

// OnStatus sets a function called after an account was suspended or reactivated
// (kind "suspended" or "unsuspended", with the reason for the first).
func (s *Service) OnStatus(f func(ctx context.Context, a *store.Account, kind, reason string)) {
	s.onStatus = f
}

// OnTerminated sets a function called after an account and its Linux user were removed; it gets what the
// account was.
func (s *Service) OnTerminated(f func(ctx context.Context, a *store.Account)) { s.onTerminated = f }

func (s *Service) announce(ctx context.Context, id, kind, reason string) {
	if s.onStatus == nil {
		return
	}
	if a, err := s.db.AccountByID(ctx, id); err == nil {
		s.onStatus(ctx, a, kind, reason)
	}
}

// Hooks runs the admin's hook programs around an account action (ADR-0094).
type Hooks interface {
	// Pre runs the pre-hooks; an error means the action must not go on.
	Pre(ctx context.Context, c auth.Client, p *auth.Principal, event string, data map[string]any) error
	// Post queues the post-hooks.
	Post(ctx context.Context, p *auth.Principal, event string, data map[string]any)
}

// SetHooks connects the hooks; without them nothing runs.
func (s *Service) SetHooks(h Hooks) { s.hooks = h }

func (s *Service) pre(ctx context.Context, c auth.Client, p *auth.Principal, event string, data map[string]any) error {
	if s.hooks == nil {
		return nil
	}
	return s.hooks.Pre(ctx, c, p, event, data)
}

func (s *Service) post(ctx context.Context, p *auth.Principal, event string, data map[string]any) {
	if s.hooks != nil {
		s.hooks.Post(ctx, p, event, data)
	}
}

// Attach connects a service whose account state the account jobs apply
// and remove too, in the order attached.
func (s *Service) Attach(name string, e Extra) { s.extras = append(s.extras, extra{name, e}) }

// scope returns the owner filter for p: admins manage admin-owned accounts
// (resellers get their own in P2).
func scope(p *auth.Principal) (string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return "", nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return p.Login.ID, nil
	}
	return "", apperr.ErrForbidden
}

// visible is the owner filter for what p may look at and manage: admins see
// every account, resellers their own customers' (ADR-0023).
func visible(p *auth.Principal) (string, error) {
	own, err := scope(p)
	if err == nil && p.Login.Role == store.RoleAdmin {
		return "*", nil
	}
	return own, err
}

func event(c auth.Client, p *auth.Principal, action, accountID string, details map[string]any) audit.Event {
	e := audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "account", TargetID: accountID, AccountID: accountID, Details: details, Role: "system",
	}
	if p != nil {
		e.ActorID, e.ImpersonatorID, e.Role = p.Login.ID, p.Session.ImpersonatorID, p.Login.Role
	}
	return e
}

func (s *Service) view(ctx context.Context, a *store.Account) Account {
	v := Account{
		ID: a.ID, Username: a.Username, UID: a.UID, PrimaryDomain: a.PrimaryDomain, Email: a.Email,
		OwnerID: a.OwnerID, PHPVersion: a.PHPVersion, PackageID: a.PackageID, Status: a.Status, StatusDetail: a.StatusDetail, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Demo: a.Demo, NodeID: a.NodeID,
	}
	if pk, err := s.db.PackageByID(ctx, a.PackageID); err == nil {
		v.PackageName = pk.Name
	}
	return v
}

// account loads an account the caller may manage; others look like "not found".
func (s *Service) account(ctx context.Context, p *auth.Principal, id string) (*store.Account, error) {
	own, err := visible(p)
	if err != nil {
		return nil, err
	}
	a, err := s.db.AccountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if own != "*" && a.OwnerID != own {
		return nil, store.ErrNotFound
	}
	return a, nil
}

// List returns the caller's accounts, newest first.
func (s *Service) List(ctx context.Context, p *auth.Principal, search, status string) ([]Account, error) {
	own, err := visible(p)
	if err != nil {
		return nil, err
	}
	list, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: own, Search: search, Status: status})
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(list))
	for i := range list {
		out = append(out, s.view(ctx, &list[i]))
	}
	if adminOnly(p) == nil {
		tags, err := s.db.AccountTags(ctx)
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i].Tags = tags[out[i].ID]
		}
	}
	return out, nil
}

// WithTag keeps the accounts that have the tag ("" keeps all). Only admins
// get tags, so for others a tag matches nothing.
func WithTag(list []Account, tag string) []Account {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" {
		return list
	}
	return slices.DeleteFunc(list, func(a Account) bool { return !slices.Contains(a.Tags, tag) })
}

// Impersonate signs the caller in as the account's user (admins, and
// resellers for their own customers) and returns the session token. The
// caller must have confirmed its password just now.
func (s *Service) Impersonate(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	if err := s.allowed(ctx, p, store.PrivImpersonate); err != nil {
		return "", err
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return "", err
	}
	if a.Status != store.AccountActive {
		return "", apperr.NewConflict("not_active", "the account is "+a.Status+": only active accounts can be entered")
	}
	l, err := s.db.AccountLogin(ctx, a.ID)
	if err != nil {
		return "", err
	}
	return s.auth.Impersonate(ctx, c, p, l)
}

// Get returns one account.
func (s *Service) Get(ctx context.Context, p *auth.Principal, id string) (Account, error) {
	a, err := s.account(ctx, p, id)
	if err != nil {
		return Account{}, err
	}
	v := s.view(ctx, a)
	if adminOnly(p) == nil {
		n, err := s.db.AccountNoteByID(ctx, a.ID)
		if err != nil {
			return Account{}, err
		}
		v.Tags = n.Tags
	}
	return v, nil
}

func fieldErr(err error, name string) error { return validate.WithField(err, name) }

// PHPVersions returns the PHP versions installed on the server.
func (s *Service) PHPVersions(ctx context.Context, p *auth.Principal) ([]string, error) {
	if _, err := scope(p); err != nil {
		return nil, err
	}
	res, err := s.agent.PHPVersions(ctx, &agentv1.PHPVersionsRequest{})
	if err != nil {
		return nil, err
	}
	return res.GetVersions(), nil
}

// checkPHP accepts "" (server default) or an installed version the package allows.
func (s *Service) checkPHP(ctx context.Context, version string, lim plans.Limits) error {
	if version == "" {
		return nil
	}
	bad := func(msg string) error {
		return &validate.Error{Field: "php_version", Code: validate.CodeFormat, Message: msg}
	}
	if len(lim.PHPVersions) > 0 && !slices.Contains(lim.PHPVersions, version) {
		return bad("the package does not allow PHP " + version)
	}
	res, err := s.agent.PHPVersions(ctx, &agentv1.PHPVersionsRequest{})
	if err != nil {
		return err
	}
	if !slices.Contains(res.GetVersions(), version) {
		return bad("PHP " + version + " is not installed on this server")
	}
	return nil
}

// Create adds an account and its login, and queues the job that creates
// the Linux user. The account starts in status "creating".
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in CreateInput) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivCreate); err != nil {
		return Account{}, err
	}
	own, err := scope(p)
	if err != nil {
		return Account{}, err
	}
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if err := fieldErr(validate.Username(username), "username"); err != nil {
		return Account{}, err
	}
	domain, err := validate.Domain(in.Domain)
	if err != nil {
		return Account{}, fieldErr(err, "domain")
	}
	email := ""
	if strings.TrimSpace(in.Email) != "" {
		if email, err = validate.Email(in.Email); err != nil {
			return Account{}, fieldErr(err, "email")
		}
	}
	pk, err := s.plans.GetPackage(ctx, p, in.PackageID)
	if errors.Is(err, store.ErrNotFound) {
		return Account{}, &validate.Error{Field: "package_id", Code: validate.CodeFormat, Message: "no such package"}
	} else if err != nil {
		return Account{}, err
	}
	if err := s.checkPHP(ctx, in.PHPVersion, pk.Limits); err != nil {
		return Account{}, err
	}
	if err := s.checkQuota(ctx, own, in.PackageID, ""); err != nil {
		return Account{}, err
	}
	node, err := s.placement(ctx, p, in.NodeID, pk.Limits.ServerGroup)
	if err != nil {
		return Account{}, err
	}
	if err := s.pre(ctx, c, p, "account.create", map[string]any{
		"username": username, "domain": domain, "email": email, "package_id": in.PackageID, "package": pk.Name, "owner_id": own,
	}); err != nil {
		return Account{}, err
	}
	hash, err := s.auth.HashPassword(ctx, in.Password) // slow: done before taking the write lock
	if err != nil {
		return Account{}, err
	}

	a := &store.Account{
		ID: ids.New(), Username: username, OwnerID: own, PackageID: in.PackageID,
		PrimaryDomain: domain, Email: email, PHPVersion: in.PHPVersion, Status: store.AccountCreating, DBServerID: s.defaultDBServer(ctx), NodeID: node,
	}
	if node != "" {
		a.DBServerID = "" // its databases are on the node's own MariaDB
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		taken, err := store.UsernameTaken(ctx, tx, username)
		if err != nil {
			return err
		}
		if taken {
			return apperr.NewConflict("username_taken", "this username is already used by an account or a login")
		}
		if a.UID, err = store.NextAccountUID(ctx, tx); err != nil {
			return err
		}
		if err := store.InsertAccount(ctx, tx, a); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("domain_taken", "another account already uses this domain")
		} else if err != nil {
			return err
		}
		primary := &store.Domain{ID: ids.New(), AccountID: a.ID, Name: domain, Kind: store.DomainPrimary, DocRoot: "public_html"}
		if err := store.InsertDomain(ctx, tx, primary); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("domain_taken", "another account already uses this domain")
		} else if err != nil {
			return err
		}
		apply, err := s.zones.DomainAdded(ctx, tx, primary)
		if err != nil {
			return err
		}
		if err := s.zones.Enqueue(ctx, tx, p.Login.ID, nil, apply); err != nil {
			return err
		}
		login := &store.Login{
			ID: ids.New(), Username: username, Role: store.RoleUser, PasswordHash: hash,
			Email: email, AccountID: a.ID, OwnerID: p.Login.ID,
		}
		if err := store.CreateLogin(ctx, tx, login); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, JobApply, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.create", a.ID, map[string]any{
			"username": username, "domain": domain, "package_id": in.PackageID, "uid": a.UID,
		}))
	})
	if err != nil {
		return Account{}, err
	}
	s.post(ctx, p, "account.create", map[string]any{"id": a.ID, "username": username, "domain": domain, "email": email, "package_id": in.PackageID, "owner_id": own, "uid": a.UID})
	v := s.view(ctx, a)
	v.JobID = jobID
	return v, nil
}

func (s *Service) enqueue(ctx context.Context, tx *sql.Tx, p *auth.Principal, kind, accountID string) (string, error) {
	opt := jobs.EnqueueOptions{AccountID: accountID, LockKey: "account:" + accountID, MaxAttempts: 3}
	if p != nil {
		opt.CreatedBy = p.Login.ID
	}
	return s.jobs.EnqueueTx(ctx, tx, kind, jobPayload{AccountID: accountID}, opt)
}

// change loads an account, checks it is in one of the allowed states, runs
// fn in a transaction and queues an apply (or terminate) job.
func (s *Service) change(ctx context.Context, p *auth.Principal, id string, allowed []string, kind string,
	fn func(tx *sql.Tx, a *store.Account) error,
) (Account, error) {
	return s.changeEvent(ctx, auth.Client{}, p, id, allowed, kind, "", nil, fn)
}

// accountData is what a hook is told about an account (never a password).
func accountData(a *store.Account, extra map[string]any) map[string]any {
	d := map[string]any{"id": a.ID, "username": a.Username, "domain": a.PrimaryDomain, "email": a.Email, "owner_id": a.OwnerID, "package_id": a.PackageID, "status": a.Status}
	for k, v := range extra {
		d[k] = v
	}
	return d
}

// changeEvent is change with the hooks of an event (when not empty) run around it:
// the pre-hooks before anything is changed, and the post-hooks once it has been.
func (s *Service) changeEvent(ctx context.Context, c auth.Client, p *auth.Principal, id string, allowed []string, kind, event string, extra map[string]any,
	fn func(tx *sql.Tx, a *store.Account) error,
) (Account, error) {
	a, err := s.account(ctx, p, id)
	if err != nil {
		return Account{}, err
	}
	ok := false
	for _, st := range allowed {
		ok = ok || a.Status == st
	}
	if !ok {
		return Account{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	data := accountData(a, extra)
	if event != "" {
		if err := s.pre(ctx, c, p, event, data); err != nil {
			return Account{}, err
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := fn(tx, a); err != nil {
			return err
		}
		if err := store.UpdateAccount(ctx, tx, a); err != nil {
			return err
		}
		if kind == "" {
			return nil
		}
		jobID, err = s.enqueue(ctx, tx, p, kind, a.ID)
		return err
	})
	if err != nil {
		return Account{}, err
	}
	if event != "" {
		s.post(ctx, p, event, data)
	}
	v := s.view(ctx, a)
	v.JobID = jobID
	return v, nil
}

var editable = []string{store.AccountActive, store.AccountSuspended, store.AccountError}

// Update changes the package and contact email, then re-applies limits.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in UpdateInput) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivModify); err != nil {
		return Account{}, err
	}
	email := ""
	if strings.TrimSpace(in.Email) != "" {
		var err error
		if email, err = validate.Email(in.Email); err != nil {
			return Account{}, fieldErr(err, "email")
		}
	}
	pk, err := s.plans.GetPackage(ctx, p, in.PackageID)
	if errors.Is(err, store.ErrNotFound) {
		return Account{}, &validate.Error{Field: "package_id", Code: validate.CodeFormat, Message: "no such package"}
	} else if err != nil {
		return Account{}, err
	}
	if err := s.checkPHP(ctx, in.PHPVersion, pk.Limits); err != nil {
		return Account{}, err
	}
	if cur, err := s.account(ctx, p, id); err == nil && cur.PackageID != in.PackageID {
		if err := s.checkQuota(ctx, cur.OwnerID, in.PackageID, cur.ID); err != nil {
			return Account{}, err
		}
	}
	return s.change(ctx, p, id, editable, JobApply, func(tx *sql.Tx, a *store.Account) error {
		before := a.PackageID
		a.PackageID, a.Email, a.PHPVersion = in.PackageID, email, in.PHPVersion
		if a.Status == store.AccountError {
			a.Status, a.StatusDetail = store.AccountCreating, "" // retry the failed setup
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.update", a.ID, map[string]any{
			"package_from": before, "package_to": in.PackageID, "email": email, "php_version": in.PHPVersion,
		}))
	})
}

// Suspend blocks the account: its login is disabled, its sessions end and
// its Linux user is locked with all processes stopped.
func (s *Service) Suspend(ctx context.Context, c auth.Client, p *auth.Principal, id, reason string) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivSuspend); err != nil {
		return Account{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 500 {
		return Account{}, &validate.Error{Field: "reason", Code: validate.CodeTooLong, Message: "reason must be at most 500 characters"}
	}
	acc, err := s.changeEvent(ctx, c, p, id, []string{store.AccountActive}, JobApply, "account.suspend", map[string]any{"reason": reason}, func(tx *sql.Tx, a *store.Account) error {
		a.Status, a.StatusDetail = store.AccountSuspended, reason
		if err := s.setLogin(ctx, tx, a.ID, store.LoginSuspended); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.suspend", a.ID, map[string]any{"reason": reason}))
	})
	if err == nil {
		s.announce(ctx, id, "suspended", reason)
	}
	return acc, err
}

// Unsuspend restores a suspended account.
func (s *Service) Unsuspend(ctx context.Context, c auth.Client, p *auth.Principal, id string) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivSuspend); err != nil {
		return Account{}, err
	}
	acc, err := s.changeEvent(ctx, c, p, id, []string{store.AccountSuspended}, JobApply, "account.unsuspend", nil, func(tx *sql.Tx, a *store.Account) error {
		a.Status, a.StatusDetail = store.AccountActive, ""
		if err := s.setLogin(ctx, tx, a.ID, store.LoginActive); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.unsuspend", a.ID, nil))
	})
	if err == nil {
		s.announce(ctx, id, "unsuspended", "")
	}
	return acc, err
}

// setLogin changes the account login's status and ends its sessions when blocking.
func (s *Service) setLogin(ctx context.Context, tx *sql.Tx, accountID, status string) error {
	l, err := s.db.AccountLogin(ctx, accountID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := store.SetLoginStatus(ctx, tx, l.ID, status); err != nil {
		return err
	}
	if status != store.LoginActive {
		return store.DeleteLoginSessions(ctx, tx, l.ID, nil)
	}
	return nil
}

// SetPassword sets the account login's password and ends its sessions.
func (s *Service) SetPassword(ctx context.Context, c auth.Client, p *auth.Principal, id, password string, mustChange bool) error {
	if err := s.allowed(ctx, p, store.PrivPassword); err != nil {
		return err
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return err
	}
	hash, err := s.auth.HashPassword(ctx, password)
	if err != nil {
		return err
	}
	l, err := s.db.AccountLogin(ctx, a.ID)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetLoginPassword(ctx, tx, l.ID, hash, mustChange); err != nil {
			return err
		}
		if err := store.DeleteLoginSessions(ctx, tx, l.ID, nil); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.password", a.ID, map[string]any{"must_change": mustChange}))
	})
}

// SignIn is how an account's login signs in, for its admin or reseller (RSL-ACC-06).
type SignIn struct {
	TOTP               bool       `json:"totp"`
	Passkeys           int        `json:"passkeys"`
	RecoveryCodes      int        `json:"recovery_codes"`
	MustChangePassword bool       `json:"must_change_password"`
	LastLoginAt        *time.Time `json:"last_login_at"`
}

// SignInState reports the account login's 2FA and forced password change.
func (s *Service) SignInState(ctx context.Context, p *auth.Principal, id string) (SignIn, error) {
	if err := s.allowed(ctx, p, store.PrivPassword); err != nil {
		return SignIn{}, err
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return SignIn{}, err
	}
	l, err := s.db.AccountLogin(ctx, a.ID)
	if err != nil {
		return SignIn{}, err
	}
	out := SignIn{TOTP: l.TOTPEnabled(), MustChangePassword: l.MustChangePassword, LastLoginAt: l.LastLoginAt}
	if out.Passkeys, err = store.CountPasskeys(ctx, s.db.R, l.ID); err != nil {
		return SignIn{}, err
	}
	if out.RecoveryCodes, err = store.CountRecoveryCodes(ctx, s.db.R, l.ID); err != nil {
		return SignIn{}, err
	}
	return out, nil
}

// RequirePasswordChange makes the account login choose a new password at its
// next sign-in, keeping the current one, and ends its sessions.
func (s *Service) RequirePasswordChange(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	return s.signInChange(ctx, c, p, id, "account.password_change_required", func(tx *sql.Tx, l *store.Login) error {
		return store.SetLoginMustChange(ctx, tx, l.ID, true)
	})
}

// ResetMFA turns off the account login's 2FA: its authenticator app, passkeys
// and recovery codes go, and its sessions end. A policy that requires 2FA
// makes it enrol again at the next sign-in.
func (s *Service) ResetMFA(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	return s.signInChange(ctx, c, p, id, "account.2fa_reset", func(tx *sql.Tx, l *store.Login) error {
		if err := store.SetLoginTOTP(ctx, tx, l.ID, nil, nil); err != nil {
			return err
		}
		if err := store.DeleteLoginPasskeys(ctx, tx, l.ID); err != nil {
			return err
		}
		return store.ReplaceRecoveryCodes(ctx, tx, l.ID, nil)
	})
}

func (s *Service) signInChange(ctx context.Context, c auth.Client, p *auth.Principal, id, action string, change func(*sql.Tx, *store.Login) error) error {
	if err := s.allowed(ctx, p, store.PrivPassword); err != nil {
		return err
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return err
	}
	l, err := s.db.AccountLogin(ctx, a.ID)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := change(tx, l); err != nil {
			return err
		}
		if err := store.DeleteLoginSessions(ctx, tx, l.ID, nil); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, a.ID, nil))
	})
}

// Terminate starts removing an account. confirm must equal the username.
func (s *Service) Terminate(ctx context.Context, c auth.Client, p *auth.Principal, id, confirm string) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivTerminate); err != nil {
		return Account{}, err
	}
	all := []string{store.AccountCreating, store.AccountActive, store.AccountSuspended, store.AccountError}
	if a, err := s.account(ctx, p, id); err == nil && confirm != a.Username {
		// Before the hooks: a wrong confirmation is not an attempt to terminate.
		return Account{}, &validate.Error{Field: "confirm", Code: validate.CodeFormat, Message: "type the account's username to confirm"}
	}
	return s.changeEvent(ctx, c, p, id, all, JobTerminate, "account.terminate", nil, func(tx *sql.Tx, a *store.Account) error {
		if confirm != a.Username {
			return &validate.Error{Field: "confirm", Code: validate.CodeFormat, Message: "type the account's username to confirm"}
		}
		a.Status, a.StatusDetail = store.AccountTerminating, ""
		if err := s.setLogin(ctx, tx, a.ID, store.LoginLocked); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.terminate", a.ID, map[string]any{"username": a.Username}))
	})
}

// IsDemo reports whether an account is in demo mode (read-only for its own logins, ADR-0102).
func (s *Service) IsDemo(ctx context.Context, accountID string) bool {
	a, err := s.db.AccountByID(ctx, accountID)
	return err == nil && a.Demo
}

// SetDemo turns demo mode of an account on or off (admins and the account's reseller).
func (s *Service) SetDemo(ctx context.Context, c auth.Client, p *auth.Principal, id string, demo bool) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivModify); err != nil {
		return Account{}, err
	}
	a, err := s.account(ctx, p, id)
	if err != nil {
		return Account{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAccountDemo(ctx, tx, a.ID, demo); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.demo", a.ID, map[string]any{"demo": demo}))
	})
	if err != nil {
		return Account{}, err
	}
	a.Demo = demo
	return s.view(ctx, a), nil
}

func (s *Service) defaultDBServer(ctx context.Context) string {
	if s.DefaultDBServer == nil {
		return ""
	}
	return s.DefaultDBServer(ctx)
}

// placement checks the node a new account is to live on: the admin's choice, a node that exists, answered at its last look and has room.
// Without a choice, a package's server group picks the least-loaded node of it (ADR-0227); no group: this server.
func (s *Service) placement(ctx context.Context, p *auth.Principal, id, group string) (string, error) {
	if id == "" {
		if group == "" {
			return "", nil
		}
		if s.Nodes != nil {
			picked, err := s.Nodes.Pick(ctx, group)
			if err != nil || picked != "" {
				return picked, err
			}
		}
		return "", apperr.NewConflict("no_capacity", "no server of the package's group is online with room for another account")
	}
	if p == nil || p.Login.Role != store.RoleAdmin {
		return "", &validate.Error{Field: "node_id", Code: validate.CodeFormat, Message: "only an admin places an account on a node"}
	}
	if s.Nodes == nil || !s.Nodes.Exists(ctx, id) {
		return "", &validate.Error{Field: "node_id", Code: validate.CodeFormat, Message: "no such node"}
	}
	if ok, err := s.Nodes.Online(ctx, id); err != nil {
		return "", err
	} else if !ok {
		return "", apperr.NewConflict("node_down", "the node did not answer at its last look: an account is made on a node that is online")
	}
	if full, err := s.Nodes.Full(ctx, id); err != nil {
		return "", err
	} else if full {
		return "", apperr.NewConflict("node_full", "the node has as many accounts as it takes")
	}
	return id, nil
}
