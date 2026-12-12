// Package staff manages the staff logins of the admin's panel: admins that
// may use only some areas of it (ADM-RSL-07, ADR-0089).
package staff

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Service manages staff logins.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	auth  *auth.Service
	areas []string
}

// NewService returns the service; areas are the areas a staff login may be given.
func NewService(db *store.DB, rec *audit.Recorder, au *auth.Service, areas []string) *Service {
	return &Service{db: db, audit: rec, auth: au, areas: areas}
}

// MaxStaff bounds the staff logins.
const MaxStaff = 50

// Member is a staff login as the page shows it.
type Member struct {
	ID          string     `json:"id"`
	Username    string     `json:"username"`
	Email       string     `json:"email"`
	Areas       []string   `json:"areas"`
	Active      bool       `json:"active"`
	TOTP        bool       `json:"totp"`
	MustChange  bool       `json:"must_change_password"`
	LastLoginAt *time.Time `json:"last_login_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

// List is the staff logins and the areas that can be given.
type List struct {
	Items []Member `json:"items"`
	Areas []string `json:"areas"`
	Max   int      `json:"max"`
}

func memberOf(l *store.Login) Member {
	return Member{
		ID: l.ID, Username: l.Username, Email: l.Email, Areas: append([]string{}, l.StaffAreas...), Active: l.Status == store.LoginActive,
		TOTP: l.TOTPEnabled(), MustChange: l.MustChangePassword, LastLoginAt: l.LastLoginAt, CreatedAt: l.CreatedAt,
	}
}

// fullAdmin allows only an admin that is not itself staff: staff cannot
// make staff or give themselves more.
func fullAdmin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin || p.Login.IsStaff() {
		return apperr.ErrForbidden
	}
	return nil
}

func (s *Service) event(c auth.Client, p *auth.Principal, action string, l *store.Login, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "login", TargetID: l.ID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Normalize checks areas: known, without repeats, in the order of the list, at least one.
func (s *Service) Normalize(in []string) ([]string, error) {
	var out []string
	for _, a := range s.areas {
		if slices.Contains(in, a) {
			out = append(out, a)
		}
	}
	for _, a := range in {
		if !slices.Contains(out, a) {
			return nil, &validate.Error{Field: "areas", Code: validate.CodeFormat, Message: "unknown area " + a}
		}
	}
	if len(out) == 0 {
		return nil, &validate.Error{Field: "areas", Code: validate.CodeRequired, Message: "give at least one area"}
	}
	return out, nil
}

// List returns the staff logins.
func (s *Service) List(ctx context.Context, p *auth.Principal) (List, error) {
	if err := fullAdmin(p); err != nil {
		return List{}, err
	}
	ls, err := s.db.StaffLogins(ctx)
	if err != nil {
		return List{}, err
	}
	out := List{Items: make([]Member, 0, len(ls)), Areas: s.areas, Max: MaxStaff}
	for i := range ls {
		if store.IsSupportLogin(ls[i].Username) {
			continue // a helper's login of a support link: its own page
		}
		out.Items = append(out.Items, memberOf(&ls[i]))
	}
	return out, nil
}

// New is a staff login to add.
type New struct {
	Username string   `json:"username"`
	Password string   `json:"password"`
	Email    string   `json:"email"`
	Areas    []string `json:"areas"`
}

// Add makes a staff login. It must change its password at the first sign-in.
func (s *Service) Add(ctx context.Context, c auth.Client, p *auth.Principal, in New) (Member, error) {
	if err := fullAdmin(p); err != nil {
		return Member{}, err
	}
	areas, err := s.Normalize(in.Areas)
	if err != nil {
		return Member{}, err
	}
	if cur, err := s.db.StaffLogins(ctx); err != nil {
		return Member{}, err
	} else if n := len(slices.DeleteFunc(cur, func(l store.Login) bool { return store.IsSupportLogin(l.Username) })); n >= MaxStaff {
		return Member{}, apperr.NewConflict("too_many", "at most 50 staff logins")
	}
	l, err := s.auth.CreateLogin(ctx, c, p, auth.NewLogin{
		Username: strings.TrimSpace(in.Username), Password: in.Password, Role: store.RoleAdmin, Email: in.Email,
		MustChangePassword: true, StaffAreas: areas,
	})
	if err != nil {
		return Member{}, err
	}
	if err := s.audit.Record(ctx, s.event(c, p, "staff.add", l, map[string]any{"username": l.Username, "areas": areas})); err != nil {
		return Member{}, err
	}
	return memberOf(l), nil
}

// Change is what to change of a staff login: only what is set.
type Change struct {
	Areas    *[]string `json:"areas"`
	Password *string   `json:"password"`
	Email    *string   `json:"email"`
	Active   *bool     `json:"active"`
	ResetMFA bool      `json:"reset_2fa"`
}

func (s *Service) staffLogin(ctx context.Context, id string) (*store.Login, error) {
	l, err := s.db.LoginByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !l.IsStaff() {
		return nil, store.ErrNotFound // never another kind of login, and never a full admin
	}
	return l, nil
}

// Update changes a staff login. A new password ends its sessions and must be
// changed at the next sign-in; a change of areas takes effect at once.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Change) (Member, error) {
	if err := fullAdmin(p); err != nil {
		return Member{}, err
	}
	l, err := s.staffLogin(ctx, id)
	if err != nil {
		return Member{}, err
	}
	var areas []string
	if in.Areas != nil {
		if areas, err = s.Normalize(*in.Areas); err != nil {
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
		if in.Areas != nil {
			if err := store.SetStaffAreas(ctx, tx, l.ID, areas); err != nil {
				return err
			}
			changed["areas"] = areas
			l.StaffAreas = areas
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
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "staff.update", l, changed))
	})
	if err != nil {
		return Member{}, err
	}
	return memberOf(l), nil
}

// Delete removes a staff login with its sessions and tokens.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := fullAdmin(p); err != nil {
		return err
	}
	l, err := s.staffLogin(ctx, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteStaffLogin(ctx, tx, l.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "staff.delete", l, map[string]any{"username": l.Username}))
	})
}
