// Package team is an account's sub-users (USR-DASH-07, ADR-0069): logins
// of the account's owner's choosing, each with the areas of the panel it may
// use. The router enforces the areas (httpapi/subuser.go); this package
// makes, changes and removes them.
package team

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// MaxMembers is the most sub-users an account may have.
const MaxMembers = 20

// Area is one permission.
type Area struct {
	Name string `json:"name"`
	// Full: the area reaches the account's code or data beyond its own
	// pages (files can upload a script and request it; backups hold every
	// mailbox and database dump). The panel says so when it is given.
	Full bool `json:"full"`
}

// Areas are the permissions a sub-user can be given, in the order the
// panel shows them.
var Areas = []Area{
	{"email", false},
	{"dns", false},
	{"websites", false},
	{"databases", false},
	{"stats", false},
	{"security", false},
	{"files", true},
	{"ftp", true},
	{"backups", true},
	{"cron", true},
	{"apps", true},
	{"ssh", true},
}

// AreaNames lists the names of the areas.
func AreaNames() []string {
	out := make([]string, len(Areas))
	for i, a := range Areas {
		out[i] = a.Name
	}
	return out
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9]{0,11}$`)

// Service is the team of an account.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	auth  *auth.Service
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, au *auth.Service) *Service {
	return &Service{db: db, audit: rec, auth: au}
}

// Member is a sub-user as the panel shows it.
type Member struct {
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	Username           string     `json:"username"`
	Email              string     `json:"email"`
	Active             bool       `json:"active"`
	Permissions        []string   `json:"permissions"`
	MustChangePassword bool       `json:"must_change_password"`
	TOTP               bool       `json:"totp"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}

// Team is an account's sub-users and what they can be given.
type Team struct {
	Items []Member `json:"items"`
	Areas []Area   `json:"areas"`
	Max   int      `json:"max"`
}

func memberOf(l *store.Login, accountUsername string) Member {
	return Member{
		ID: l.ID, Name: strings.TrimPrefix(l.Username, accountUsername+"."), Username: l.Username, Email: l.Email,
		Active: l.Status == store.LoginActive, Permissions: append([]string{}, l.Permissions...), MustChangePassword: l.MustChangePassword,
		TOTP: l.TOTPEnabled(), LastLoginAt: l.LastLoginAt, CreatedAt: l.CreatedAt,
	}
}

// access finds the account for a login that may manage its team: an admin,
// or the account's own login, never a sub-user.
func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil || p.Login.IsSubUser() {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		return a, nil
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		return a, nil
	}
	return nil, apperr.ErrForbidden
}

// member loads a sub-user the login may manage, with its account.
func (s *Service) member(ctx context.Context, p *auth.Principal, id string) (*store.Login, *store.Account, error) {
	l, err := s.db.LoginByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if l.Role != store.RoleSubuser {
		return nil, nil, store.ErrNotFound // never another kind of login
	}
	a, err := s.access(ctx, p, l.AccountID)
	if err != nil {
		return nil, nil, err
	}
	return l, a, nil
}

// List returns an account's sub-users.
func (s *Service) List(ctx context.Context, p *auth.Principal, accountID string) (Team, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Team{}, err
	}
	ls, err := s.db.ListSubUsers(ctx, a.ID)
	if err != nil {
		return Team{}, err
	}
	t := Team{Items: make([]Member, 0, len(ls)), Areas: Areas, Max: MaxMembers}
	for i := range ls {
		t.Items = append(t.Items, memberOf(&ls[i], a.Username))
	}
	return t, nil
}

// Normalize checks a list of areas and returns it without repeats, in the
// order of Areas. At least one is needed: a sub-user with none could do nothing.
func Normalize(perms []string) ([]string, error) {
	var out []string
	for _, a := range AreaNames() {
		if slices.Contains(perms, a) {
			out = append(out, a)
		}
	}
	for _, p := range perms {
		if !slices.Contains(out, p) {
			return nil, &validate.Error{Field: "permissions", Code: validate.CodeFormat, Message: "unknown area " + p}
		}
	}
	if len(out) == 0 {
		return nil, &validate.Error{Field: "permissions", Code: validate.CodeRequired, Message: "give at least one area"}
	}
	return out, nil
}

// NewMember is a sub-user to add.
type NewMember struct {
	Name        string   `json:"name"` // the part after the account's name and a dot
	Password    string   `json:"password"`
	Email       string   `json:"email"`
	Permissions []string `json:"permissions"`
}

func (s *Service) event(c auth.Client, p *auth.Principal, action string, l *store.Login, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "login", TargetID: l.ID, AccountID: l.AccountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Add makes a sub-user. It must change its password at the first sign-in.
func (s *Service) Add(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in NewMember) (Member, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Member{}, err
	}
	if a.Status != store.AccountActive {
		return Member{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if !nameRe.MatchString(name) {
		return Member{}, &validate.Error{Field: "name", Code: validate.CodeFormat, Message: "a to z and 0 to 9, starting with a letter, at most 12"}
	}
	perms, err := Normalize(in.Permissions)
	if err != nil {
		return Member{}, err
	}
	if n, err := store.CountSubUsers(ctx, s.db.R, a.ID); err != nil {
		return Member{}, err
	} else if n >= MaxMembers {
		return Member{}, apperr.NewConflict("too_many", "an account can have at most 20 sub-users")
	}
	owner, err := s.db.AccountLogin(ctx, a.ID)
	if err != nil {
		return Member{}, err
	}
	l, err := s.auth.CreateLogin(ctx, c, p, auth.NewLogin{
		Username: a.Username + "." + name, Password: in.Password, Role: store.RoleSubuser, Email: in.Email,
		OwnerID: owner.OwnerID, AccountID: a.ID, MustChangePassword: true, Permissions: perms,
	})
	if err != nil {
		return Member{}, err
	}
	if err := s.audit.Record(ctx, s.event(c, p, "team.add", l, map[string]any{"username": l.Username, "permissions": perms})); err != nil {
		return Member{}, err
	}
	return memberOf(l, a.Username), nil
}

// Change is what to change of a sub-user: only what is set.
type Change struct {
	Permissions *[]string `json:"permissions"`
	Password    *string   `json:"password"`
	Email       *string   `json:"email"`
	Active      *bool     `json:"active"`
	ResetMFA    bool      `json:"reset_2fa"`
}

// Update changes a sub-user. A new password ends its sessions and must be
// changed at the next sign-in; a change of areas takes effect at once.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Change) (Member, error) {
	l, a, err := s.member(ctx, p, id)
	if err != nil {
		return Member{}, err
	}
	var perms []string
	if in.Permissions != nil {
		if perms, err = Normalize(*in.Permissions); err != nil {
			return Member{}, err
		}
	}
	var hash, email string
	if in.Password != nil {
		if hash, err = s.auth.HashPassword(ctx, *in.Password); err != nil {
			return Member{}, err
		}
	}
	if in.Email != nil && *in.Email != "" {
		if email, err = validate.Email(*in.Email); err != nil {
			return Member{}, validate.WithField(err, "email")
		}
	}
	changed := map[string]any{}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if in.Permissions != nil {
			if err := store.SetLoginPermissions(ctx, tx, l.ID, perms); err != nil {
				return err
			}
			changed["permissions"] = perms
			l.Permissions = perms
		}
		if in.Email != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE logins SET email = ?, updated_at = ? WHERE id = ?`, email, store.FormatTime(time.Now()), l.ID); err != nil {
				return err
			}
			changed["email"] = true
			l.Email = email
		}
		if in.Password != nil {
			if err := store.SetLoginPassword(ctx, tx, l.ID, hash, true); err != nil {
				return err
			}
			if err := store.DeleteLoginSessions(ctx, tx, l.ID, nil); err != nil {
				return err
			}
			changed["password"] = true
			l.MustChangePassword = true
		}
		if in.ResetMFA {
			if err := store.SetLoginTOTP(ctx, tx, l.ID, nil, nil); err != nil {
				return err
			}
			if err := store.DeleteLoginPasskeys(ctx, tx, l.ID); err != nil {
				return err
			}
			if err := store.ReplaceRecoveryCodes(ctx, tx, l.ID, nil); err != nil {
				return err
			}
			if err := store.DeleteLoginSessions(ctx, tx, l.ID, nil); err != nil {
				return err
			}
			changed["reset_2fa"] = true
			l.TOTPSecretEnc = nil
		}
		if in.Active != nil {
			status := store.LoginActive
			if !*in.Active {
				status = store.LoginSuspended
			}
			if err := store.SetLoginStatus(ctx, tx, l.ID, status); err != nil {
				return err
			}
			if !*in.Active {
				if err := store.DeleteLoginSessions(ctx, tx, l.ID, nil); err != nil {
					return err
				}
			}
			changed["active"] = *in.Active
			l.Status = status
		}
		if len(changed) == 0 {
			return nil
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "team.update", l, changed)) // never the password itself
	})
	if err != nil {
		return Member{}, err
	}
	return memberOf(l, a.Username), nil
}

// Remove deletes a sub-user: its sessions, API tokens and passkeys go with it.
func (s *Service) Remove(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	l, a, err := s.member(ctx, p, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteSubUser(ctx, tx, a.ID, l.ID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return store.ErrNotFound
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "team.remove", l, map[string]any{"username": l.Username}))
	})
}
