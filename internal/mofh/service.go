package mofh

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

const (
	settingKey = "mofh.connection"
	secretAD   = "mofh-connection"
	// MaxAccounts bounds the record: the host allows three accounts a person.
	MaxAccounts = 50
)

var (
	usernameRe = regexp.MustCompile(`^[A-Za-z0-9]{3,16}$`)
	planRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,62}$`)
)

// stored is the connection as it is kept; the password is sealed.
type stored struct {
	User        string    `json:"user"`
	PassSealed  []byte    `json:"pass_sealed"`
	InsecureTLS bool      `json:"insecure_tls"`
	SavedAt     time.Time `json:"saved_at"`
}

// Service keeps the connection and works the remote accounts.
type Service struct {
	db     *store.DB
	audit  *audit.Recorder
	box    *secretbox.Box
	client *Client
	log    *slog.Logger
}

// NewService returns the service, talking to the real API.
func NewService(db *store.DB, rec *audit.Recorder, box *secretbox.Box, log *slog.Logger) *Service {
	return &Service{db: db, audit: rec, box: box, client: NewClient(), log: log}
}

// SetEndpoints points the service at other addresses. It is for tests; nothing in the API reaches it.
func (s *Service) SetEndpoints(base, fallback string) {
	s.client.base, s.client.fallback = base, fallback
}

// Connection is what the admin sees of the stored login: never the password.
type Connection struct {
	Configured  bool       `json:"configured"`
	UserHint    string     `json:"user_hint,omitempty"` // the start of the API user
	InsecureTLS bool       `json:"insecure_tls"`
	SavedAt     *time.Time `json:"saved_at,omitempty"`
}

// ConnectionInput saves or tests a login. An empty password keeps the stored one.
type ConnectionInput struct {
	APIUser     string `json:"api_user"`
	APIPassword string `json:"api_password"`
	InsecureTLS bool   `json:"insecure_tls"`
}

// TestResult is what a test of the connection found.
type TestResult struct {
	OK       bool     `json:"ok"`
	State    string   `json:"state"` // ok, or a kind: unreachable, tls, ip_not_allowed, bad_credentials, failed
	Detail   string   `json:"detail"`
	Version  string   `json:"version,omitempty"` // of the host's API, from the call that needs no login
	SeenIP   string   `json:"seen_ip,omitempty"` // the address the host saw, when it refused this one
	Packages []string `json:"packages"`          // the plans, when the login worked
	Checked  bool     `json:"login_checked"`     // false when only the host's reachability is known
}

// Account is a remote account as the admin sees it.
type Account struct {
	ID         string    `json:"id"`
	Username   string    `json:"username"`
	VPUsername string    `json:"vp_username"`
	Domain     string    `json:"domain"`
	Plan       string    `json:"plan"`
	Email      string    `json:"email"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
}

// CreateInput makes a remote account.
type CreateInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Email    string `json:"email"`
	Domain   string `json:"domain"`
	Plan     string `json:"plan"`
}

func toAccount(a store.MofhAccount) Account {
	return Account{ID: a.ID, Username: a.Username, VPUsername: a.VPUsername, Domain: a.Domain, Plan: a.Plan, Email: a.Email, Status: a.Status, CreatedAt: a.CreatedAt}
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
		TargetType: "mofh", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func (s *Service) load(ctx context.Context) (*stored, Creds, error) {
	var st stored
	if err := s.db.GetSetting(ctx, settingKey, &st); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, Creds{}, apperr.NewConflict("not_connected", "no MyOwnFreeHost login is saved yet")
		}
		return nil, Creds{}, err
	}
	pw, err := s.box.Open(st.PassSealed, []byte(secretAD))
	if err != nil {
		return nil, Creds{}, err
	}
	return &st, Creds{User: st.User, Pass: string(pw), InsecureTLS: st.InsecureTLS}, nil
}

func hint(user string) string {
	if len(user) <= 6 {
		return user[:min(len(user), 2)] + "…"
	}
	return user[:4] + "…"
}

// Get returns the stored connection, without the password.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (Connection, error) {
	if err := admin(p); err != nil {
		return Connection{}, err
	}
	st, _, err := s.load(ctx)
	var c *apperr.Conflict
	if errors.As(err, &c) {
		return Connection{}, nil
	}
	if err != nil {
		return Connection{}, err
	}
	t := st.SavedAt
	return Connection{Configured: true, UserHint: hint(st.User), InsecureTLS: st.InsecureTLS, SavedAt: &t}, nil
}

func checkLogin(in ConnectionInput, haveStored bool) error {
	if in.APIUser == "" || len(in.APIUser) > 400 || strings.ContainsFunc(in.APIUser, unicode.IsControl) || strings.ContainsAny(in.APIUser, ": ") {
		return bad("api_user", "the API user from the reseller panel's API page")
	}
	if in.APIPassword == "" && !haveStored {
		return bad("api_password", "the API password from the reseller panel's API page")
	}
	if len(in.APIPassword) > 400 || strings.ContainsFunc(in.APIPassword, unicode.IsControl) {
		return bad("api_password", "the API password from the reseller panel's API page")
	}
	return nil
}

// Save stores the login. The password is sealed; an empty one keeps the stored one.
func (s *Service) Save(ctx context.Context, cl auth.Client, p *auth.Principal, in ConnectionInput) (Connection, error) {
	if err := admin(p); err != nil {
		return Connection{}, err
	}
	old, oldCreds, err := s.load(ctx)
	have := err == nil
	if err != nil {
		var c *apperr.Conflict
		if !errors.As(err, &c) {
			return Connection{}, err
		}
	}
	if err := checkLogin(in, have); err != nil {
		return Connection{}, err
	}
	pass := in.APIPassword
	if pass == "" {
		pass = oldCreds.Pass
	}
	_ = old
	st := stored{User: in.APIUser, PassSealed: s.box.Seal([]byte(pass), []byte(secretAD)), InsecureTLS: in.InsecureTLS, SavedAt: time.Now().UTC()}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, settingKey, st); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "mofh.connect", "connection", map[string]any{"insecure_tls": in.InsecureTLS}))
	})
	if err != nil {
		return Connection{}, err
	}
	return s.Get(ctx, p)
}

// Delete forgets the login. The accounts already made stay in the record.
func (s *Service) Delete(ctx context.Context, cl auth.Client, p *auth.Principal) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, settingKey); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "mofh.disconnect", "connection", nil))
	})
}

// Test looks at the host without a login, then with one: the entered login, or the stored one when the
// password is left empty. Every answer is HTTP 200, so what it carries decides.
func (s *Service) Test(ctx context.Context, p *auth.Principal, in ConnectionInput) (TestResult, error) {
	if err := admin(p); err != nil {
		return TestResult{}, err
	}
	res := TestResult{State: "failed", Packages: []string{}}
	cr := Creds{User: in.APIUser, Pass: in.APIPassword, InsecureTLS: in.InsecureTLS}
	if in.APIUser == "" || in.APIPassword == "" {
		_, stored, err := s.load(ctx)
		if err != nil {
			return res, err
		}
		if in.APIUser == "" {
			cr.User = stored.User
		}
		if in.APIPassword == "" {
			cr.Pass = stored.Pass
		}
		if in.APIUser == "" && in.APIPassword == "" {
			cr.InsecureTLS = stored.InsecureTLS
		}
	}
	if err := checkLogin(ConnectionInput{APIUser: cr.User, APIPassword: cr.Pass}, false); err != nil {
		return res, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
	defer cancel()
	if r, err := s.client.Call(ctx, Creds{InsecureTLS: cr.InsecureTLS}, http.MethodGet, "version.php", nil); err != nil {
		fail(&res, err)
		return res, nil
	} else if m, ok := r.Body.(map[string]any); ok {
		res.Version, _ = m["version"].(string)
	}
	r, err := s.client.Call(ctx, cr, http.MethodGet, "listpkgs.php", nil)
	if err != nil {
		fail(&res, err)
		return res, nil
	}
	res.OK, res.State, res.Checked = true, "ok", true
	res.Packages = packages(r.Body)
	res.Detail = "the host accepted the login"
	return res, nil
}

func fail(res *TestResult, err error) {
	var e *Error
	if errors.As(err, &e) {
		res.State, res.Detail, res.SeenIP = e.Kind, e.Detail, e.SeenIP
		return
	}
	res.State, res.Detail = KindFailed, "the test could not be run"
}

// asAPIError turns a call's error into one the HTTP layer answers: the host's refusal is a 409 the admin can read.
func asAPIError(err error) error {
	var e *Error
	if errors.As(err, &e) {
		return apperr.NewConflict("mofh_"+e.Kind, e.Detail)
	}
	return err
}

// Packages lists the plans of the reseller.
func (s *Service) Packages(ctx context.Context, p *auth.Principal) ([]string, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	_, cr, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.client.Call(ctx, cr, http.MethodGet, "listpkgs.php", nil)
	if err != nil {
		return nil, asAPIError(err)
	}
	return packages(r.Body), nil
}

// List returns the accounts the panel has made.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Account, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	as, err := s.db.MofhAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Account, len(as))
	for i, a := range as {
		out[i] = toAccount(a)
	}
	return out, nil
}

func checkPassword(pw string) error {
	if len(pw) < 8 || len(pw) > 100 || strings.ContainsFunc(pw, unicode.IsControl) {
		return bad("password", "8 to 100 characters")
	}
	return nil
}

// Create makes an account at the host and records it.
func (s *Service) Create(ctx context.Context, cl auth.Client, p *auth.Principal, in CreateInput) (*Account, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if !usernameRe.MatchString(in.Username) {
		return nil, bad("username", "3 to 16 letters and digits")
	}
	if err := checkPassword(in.Password); err != nil {
		return nil, err
	}
	if a, err := mail.ParseAddress(in.Email); err != nil || a.Address != in.Email || len(in.Email) > 200 {
		return nil, bad("email", "an email address")
	}
	domain, err := validate.Domain(in.Domain)
	if err != nil {
		return nil, validate.WithField(err, "domain")
	}
	if !planRe.MatchString(in.Plan) {
		return nil, bad("plan", "the name of one of the host's plans")
	}
	as, err := s.db.MofhAccounts(ctx)
	if err != nil {
		return nil, err
	}
	if len(as) >= MaxAccounts {
		return nil, apperr.NewConflict("limit_reached", "too many remote accounts are recorded")
	}
	for _, a := range as {
		if strings.EqualFold(a.Username, in.Username) {
			return nil, apperr.NewConflict("name_taken", "an account with this username is recorded already")
		}
	}
	_, cr, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.client.Call(ctx, cr, http.MethodPost, "createacct.php", url.Values{
		"username": {in.Username}, "password": {in.Password}, "contactemail": {in.Email}, "domain": {domain}, "plan": {in.Plan},
	})
	if err != nil {
		return nil, asAPIError(err)
	}
	if ok, msg := succeeded(r.Body); !ok {
		return nil, apperr.NewConflict("mofh_failed", msg)
	}
	a := &store.MofhAccount{
		ID: ids.New(), Username: in.Username, VPUsername: find(r.Body, "vpusername"), Domain: domain, Plan: in.Plan,
		Email: in.Email, Status: store.MofhActive, CreatedBy: p.Login.ID,
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertMofhAccount(ctx, tx, a); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "mofh.account_create", a.ID, map[string]any{"username": a.Username, "domain": domain, "plan": in.Plan}))
	})
	if err != nil {
		return nil, err
	}
	out := toAccount(*a)
	return &out, nil
}

func (s *Service) account(ctx context.Context, id string) (*store.MofhAccount, error) {
	return s.db.MofhAccountByID(ctx, id)
}

// act runs one call on an account and records the change.
func (s *Service) act(ctx context.Context, cl auth.Client, p *auth.Principal, id, script, action string, form func(a *store.MofhAccount) url.Values,
	allowed func(a *store.MofhAccount) error, apply func(ctx context.Context, tx *sql.Tx, a *store.MofhAccount) error, details map[string]any,
) (*Account, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	a, err := s.account(ctx, id)
	if err != nil {
		return nil, err
	}
	if allowed != nil {
		if err := allowed(a); err != nil {
			return nil, err
		}
	}
	_, cr, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.client.Call(ctx, cr, http.MethodPost, script, form(a))
	if err != nil {
		return nil, asAPIError(err)
	}
	if ok, msg := succeeded(r.Body); !ok {
		return nil, apperr.NewConflict("mofh_failed", msg)
	}
	if details == nil {
		details = map[string]any{}
	}
	details["username"] = a.Username
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if apply != nil {
			if err := apply(ctx, tx, a); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, action, a.ID, details))
	})
	if err != nil {
		return nil, err
	}
	if cur, err := s.account(ctx, id); err == nil {
		out := toAccount(*cur)
		return &out, nil
	}
	return nil, nil //nolint:nilnil // removed
}

// Suspend stops an account at the host.
func (s *Service) Suspend(ctx context.Context, cl auth.Client, p *auth.Principal, id, reason string) (*Account, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 200 || strings.ContainsFunc(reason, unicode.IsControl) {
		return nil, bad("reason", "a short reason, up to 200 characters")
	}
	return s.act(ctx, cl, p, id, "suspendacct.php", "mofh.account_suspend",
		func(a *store.MofhAccount) url.Values { return url.Values{"user": {a.Username}, "reason": {reason}} },
		nil,
		func(ctx context.Context, tx *sql.Tx, a *store.MofhAccount) error {
			return store.SetMofhStatus(ctx, tx, a.ID, store.MofhSuspended)
		},
		map[string]any{"reason": reason})
}

// Unsuspend starts it again.
func (s *Service) Unsuspend(ctx context.Context, cl auth.Client, p *auth.Principal, id string) (*Account, error) {
	return s.act(ctx, cl, p, id, "unsuspendacct.php", "mofh.account_unsuspend",
		func(a *store.MofhAccount) url.Values { return url.Values{"user": {a.Username}} },
		nil,
		func(ctx context.Context, tx *sql.Tx, a *store.MofhAccount) error {
			return store.SetMofhStatus(ctx, tx, a.ID, store.MofhActive)
		},
		nil)
}

// Remove deletes the account at the host. The host wants it suspended first.
func (s *Service) Remove(ctx context.Context, cl auth.Client, p *auth.Principal, id string) error {
	_, err := s.act(ctx, cl, p, id, "removeacct.php", "mofh.account_remove",
		func(a *store.MofhAccount) url.Values { return url.Values{"user": {a.Username}} },
		func(a *store.MofhAccount) error {
			if a.Status != store.MofhSuspended {
				return apperr.NewConflict("not_suspended", "the host removes only a suspended account: suspend it first")
			}
			return nil
		},
		func(ctx context.Context, tx *sql.Tx, a *store.MofhAccount) error {
			return store.DeleteMofhAccount(ctx, tx, a.ID)
		},
		nil)
	return err
}

// ChangePassword sets a new password at the host. It is not kept.
func (s *Service) ChangePassword(ctx context.Context, cl auth.Client, p *auth.Principal, id, password string) error {
	if err := checkPassword(password); err != nil {
		return err
	}
	_, err := s.act(ctx, cl, p, id, "passwd.php", "mofh.account_password",
		func(a *store.MofhAccount) url.Values { return url.Values{"user": {a.Username}, "pass": {password}} },
		nil, nil, nil)
	return err
}

// ChangePlan moves the account to another plan. The host wants the name in lower case.
func (s *Service) ChangePlan(ctx context.Context, cl auth.Client, p *auth.Principal, id, plan string) (*Account, error) {
	if !planRe.MatchString(plan) {
		return nil, bad("plan", "the name of one of the host's plans")
	}
	return s.act(ctx, cl, p, id, "changepackage.php", "mofh.account_plan",
		func(a *store.MofhAccount) url.Values {
			return url.Values{"user": {a.Username}, "pkg": {strings.ToLower(plan)}}
		},
		nil,
		func(ctx context.Context, tx *sql.Tx, a *store.MofhAccount) error {
			return store.SetMofhPlan(ctx, tx, a.ID, plan)
		},
		map[string]any{"plan": plan})
}

// DomainCheck asks the host whether a domain can still be used for an account.
func (s *Service) DomainCheck(ctx context.Context, p *auth.Principal, domain string) (available bool, raw string, err error) {
	if err := admin(p); err != nil {
		return false, "", err
	}
	d, err := validate.Domain(domain)
	if err != nil {
		return false, "", validate.WithField(err, "domain")
	}
	_, cr, err := s.load(ctx)
	if err != nil {
		return false, "", err
	}
	r, err := s.client.Call(ctx, cr, http.MethodPost, "checkavailable.php", url.Values{"api_user": {cr.User}, "api_key": {cr.Pass}, "domain": {d}})
	if err != nil {
		return false, "", asAPIError(err)
	}
	return strings.Trim(r.Raw, `" `) == "1", r.Raw, nil
}
