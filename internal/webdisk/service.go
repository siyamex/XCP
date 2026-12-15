// Package webdisk gives an account WebDAV logins to a folder of its home (USR-FILE-07, ADR-0110): Windows,
// macOS, Linux and phone apps can then open the folder like a disk. Each login has its own password, folder
// and a read-only switch. The files are reached through the same helper as the file manager, so they are
// reached as the account's user and never outside its home.
package webdisk

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/pwhash"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Feature switches Web Disk on in a feature list.
const Feature = "webdisk"

// MaxUsers bounds the logins of an account.
const MaxUsers = 10

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// Service manages the logins and serves WebDAV.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	files Files
	davState
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, f Files) *Service {
	s := &Service{db: db, audit: rec, plans: pl, files: f}
	s.initDAV()
	return s
}

// User is a Web Disk login as the account sees it.
type User struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Login      string     `json:"login"` // what a client signs in with: account.name
	Folder     string     `json:"folder"`
	ReadOnly   bool       `json:"read_only"`
	Enabled    bool       `json:"enabled"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// Overview is what the Web Disk card shows.
type Overview struct {
	Users []User `json:"users"`
	Max   int    `json:"max"`
}

// Input makes or changes a login. On a change, an empty password keeps the old one.
type Input struct {
	Name     string  `json:"name"`
	Password string  `json:"password"`
	Folder   *string `json:"folder"`
	ReadOnly *bool   `json:"read_only"`
	Enabled  *bool   `json:"enabled"`
}

func toUser(u store.WebdiskUser, account string) User {
	return User{ID: u.ID, Name: u.Name, Login: account + "." + u.Name, Folder: u.Folder, ReadOnly: u.ReadOnly, Enabled: u.Enabled, CreatedAt: u.CreatedAt, LastUsedAt: u.LastUsedAt}
}

func event(c auth.Client, p *auth.Principal, action, accountID, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "webdisk_user", TargetID: target, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

// access loads an account the caller may manage: an admin the admin-owned accounts, a customer its own when its feature list has Web Disk.
func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if gerr := apperr.NotOnNode(a.NodeID, "Web Disk"); gerr != nil {
		return nil, gerr
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		_, feats, err := s.plans.Entitlements(ctx, a.PackageID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(feats, Feature) {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	return a, nil
}

func (s *Service) own(ctx context.Context, a *store.Account, id string) (*store.WebdiskUser, error) {
	u, err := s.db.WebdiskUserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.AccountID != a.ID {
		return nil, store.ErrNotFound
	}
	return u, nil
}

// List returns an account's Web Disk logins.
func (s *Service) List(ctx context.Context, p *auth.Principal, accountID string) (Overview, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Overview{}, err
	}
	us, err := s.db.AccountWebdiskUsers(ctx, a.ID)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Users: make([]User, len(us)), Max: MaxUsers}
	for i, u := range us {
		o.Users[i] = toUser(u, a.Username)
	}
	return o, nil
}

// cleanFolder checks a folder of the home and that it is one that is there.
func (s *Service) cleanFolder(ctx context.Context, a *store.Account, folder string) (string, error) {
	folder = strings.Trim(strings.TrimSpace(folder), "/")
	if folder == "" || folder == "." {
		return "", nil
	}
	c, err := fsx.CleanRel(folder)
	if err != nil || len(folder) > 400 {
		return "", bad("folder", "a folder in your home, like public_html or documents")
	}
	e, err := s.files.Stat(ctx, s.files.ForAccount(a, "webdisk"), c)
	if err != nil || e.Type != "dir" {
		return "", bad("folder", "a folder that exists in your home")
	}
	return c, nil
}

func checkPassword(pw string) error {
	if err := validate.Password(pw); err != nil {
		return validate.WithField(err, "password")
	}
	return nil
}

// Create makes a login.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Input) (*User, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	if a.Status != store.AccountActive {
		return nil, apperr.NewConflict("bad_status", "a Web Disk login is made for an active account")
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if !nameRe.MatchString(name) {
		return nil, bad("name", "letters, digits and dashes, up to 31 characters")
	}
	if err := checkPassword(in.Password); err != nil {
		return nil, err
	}
	folder := ""
	if in.Folder != nil {
		if folder, err = s.cleanFolder(ctx, a, *in.Folder); err != nil {
			return nil, err
		}
	}
	u := &store.WebdiskUser{ID: ids.New(), AccountID: a.ID, Name: name, Folder: folder, PasswordHash: pwhash.Hash(in.Password), ReadOnly: in.ReadOnly != nil && *in.ReadOnly, Enabled: true}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		n, err := store.CountWebdiskUsers(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if n >= MaxUsers {
			return apperr.NewConflict("limit_reached", "an account may have 10 Web Disk logins")
		}
		if err := store.InsertWebdiskUser(ctx, tx, u); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apperr.NewConflict("name_taken", "a Web Disk login with this name exists")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "webdisk.create", a.ID, u.ID, map[string]any{"name": name, "folder": folder, "read_only": u.ReadOnly}))
	})
	if err != nil {
		return nil, err
	}
	v := toUser(*u, a.Username)
	return &v, nil
}

// Update changes a login's folder, switches or password.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, accountID, id string, in Input) (*User, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	u, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if in.Password != "" {
		if err := checkPassword(in.Password); err != nil {
			return nil, err
		}
		u.PasswordHash = pwhash.Hash(in.Password)
	}
	if in.Folder != nil {
		if u.Folder, err = s.cleanFolder(ctx, a, *in.Folder); err != nil {
			return nil, err
		}
	}
	if in.ReadOnly != nil {
		u.ReadOnly = *in.ReadOnly
	}
	if in.Enabled != nil {
		u.Enabled = *in.Enabled
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateWebdiskUser(ctx, tx, u); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "webdisk.update", a.ID, u.ID, map[string]any{"name": u.Name, "folder": u.Folder, "read_only": u.ReadOnly, "enabled": u.Enabled, "password_changed": in.Password != ""}))
	})
	if err != nil {
		return nil, err
	}
	v := toUser(*u, a.Username)
	return &v, nil
}

// Delete removes a login.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, accountID, id string) error {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return err
	}
	u, err := s.own(ctx, a, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteWebdiskUser(ctx, tx, u.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "webdisk.delete", a.ID, u.ID, map[string]any{"name": u.Name}))
	})
}
