// Package support gives a helper temporary access to part of the admin's panel
// (ADM-SUP-02, ADR-0101): an admin makes a link, the helper opens it once and has
// a staff login (ADR-0089) with the chosen areas until the link expires or is revoked.
package support

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bounds.
const (
	MaxHours   = 72
	MaxNote    = 200
	MaxActive  = 20
	keepExpiry = 24 * time.Hour // an expired link and its login stay in the list this long
)

// ErrInvalidLink answers a token that is wrong, used, expired or revoked: the same for all,
// so a guess learns nothing.
var ErrInvalidLink = errors.New("this support link is not valid")

// Service makes and redeems support links.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	auth  *auth.Service
	areas []string
	Now   func() time.Time
}

// NewService returns the service; areas are the areas a link may give (the staff areas).
func NewService(db *store.DB, rec *audit.Recorder, au *auth.Service, areas []string) *Service {
	return &Service{db: db, audit: rec, auth: au, areas: areas, Now: time.Now}
}

// Link is a support link as the admin sees it. The token is only in the answer that made it.
type Link struct {
	ID        string     `json:"id"`
	Note      string     `json:"note"`
	Areas     []string   `json:"areas"`
	State     string     `json:"state"` // waiting, in_use, ended, expired or revoked
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at"`
	UsedIP    string     `json:"used_ip"`
	Token     string     `json:"token,omitempty"`
}

// Input is a new link.
type Input struct {
	Note  string   `json:"note"`
	Areas []string `json:"areas"`
	Hours int      `json:"hours"`
}

func fullAdmin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin || p.Login.IsStaff() {
		return apperr.ErrForbidden
	}
	return nil
}

func hashOf(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func (s *Service) event(c auth.Client, p *auth.Principal, action, id string, details map[string]any) audit.Event {
	e := audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "support_link", TargetID: id, Details: details,
	}
	if p != nil {
		e.ActorID, e.ImpersonatorID, e.Role = p.Login.ID, p.Session.ImpersonatorID, p.Login.Role
	}
	return e
}

func (s *Service) view(l store.SupportLink) Link {
	now := s.Now()
	state := "waiting"
	switch {
	case l.RevokedAt != nil:
		state = "revoked"
	case !l.ExpiresAt.After(now) && l.UsedAt != nil:
		state = "ended"
	case !l.ExpiresAt.After(now):
		state = "expired"
	case l.UsedAt != nil:
		state = "in_use"
	}
	return Link{ID: l.ID, Note: l.Note, Areas: append([]string{}, l.Areas...), State: state, CreatedAt: l.CreatedAt, ExpiresAt: l.ExpiresAt, UsedAt: l.UsedAt, UsedIP: l.UsedIP}
}

// purge removes the links that ended a day ago, with their helper logins.
func (s *Service) purge(ctx context.Context) {
	ls, err := store.SupportLinks(ctx, s.db.R)
	if err != nil {
		return
	}
	for _, l := range ls {
		end := l.ExpiresAt
		if l.RevokedAt != nil && l.RevokedAt.Before(end) {
			end = *l.RevokedAt
		}
		if s.Now().Sub(end) > keepExpiry {
			_ = s.db.Tx(ctx, func(tx *sql.Tx) error {
				_ = store.DeleteStaffLogin(ctx, tx, l.LoginID)
				return store.DeleteSupportLink(ctx, tx, l.ID)
			})
		}
	}
}

// List returns the links (full admins).
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Link, error) {
	if err := fullAdmin(p); err != nil {
		return nil, err
	}
	s.purge(ctx)
	ls, err := store.SupportLinks(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	out := make([]Link, 0, len(ls))
	for _, l := range ls {
		out = append(out, s.view(l))
	}
	return out, nil
}

func randomPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// Letters of both cases, digits and a symbol: it satisfies every password rule, and nobody ever sees it.
	return "Aa1-" + base32.StdEncoding.EncodeToString(b), nil
}

// Create makes a link: a helper login with the areas, locked to the link, and the
// token that opens it, returned once.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in Input) (Link, error) {
	if err := fullAdmin(p); err != nil {
		return Link{}, err
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > MaxNote || strings.ContainsAny(note, "\r\n") {
		return Link{}, &validate.Error{Field: "note", Code: validate.CodeTooLong, Message: "at most 200 characters on one line"}
	}
	hours := in.Hours
	if hours == 0 {
		hours = 8
	}
	if hours < 1 || hours > MaxHours {
		return Link{}, &validate.Error{Field: "hours", Code: validate.CodeOutOfRange, Message: "1 to 72 hours"}
	}
	if len(in.Areas) == 0 {
		return Link{}, &validate.Error{Field: "areas", Code: validate.CodeRequired, Message: "choose at least one area"}
	}
	var areas []string
	for _, a := range in.Areas {
		if !contains(s.areas, a) {
			return Link{}, &validate.Error{Field: "areas", Code: validate.CodeFormat, Message: a + " is not an area"}
		}
		if !contains(areas, a) {
			areas = append(areas, a)
		}
	}
	s.purge(ctx)
	all, err := store.SupportLinks(ctx, s.db.R)
	if err != nil {
		return Link{}, err
	}
	active := 0
	for _, l := range all {
		if l.RevokedAt == nil && l.ExpiresAt.After(s.Now()) {
			active++
		}
	}
	if active >= MaxActive {
		return Link{}, apperr.NewConflict("too_many", "at most 20 support links at a time")
	}
	pw, err := randomPassword()
	if err != nil {
		return Link{}, err
	}
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return Link{}, err
	}
	login, err := s.auth.CreateLogin(ctx, c, p, auth.NewLogin{
		Username: "support" + hex.EncodeToString(rnd[:]), Password: pw, Role: store.RoleAdmin, StaffAreas: areas, Temporary: true,
	})
	if err != nil {
		return Link{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Link{}, err
	}
	token := strings.ToLower(strings.TrimRight(base32.StdEncoding.EncodeToString(raw), "="))
	l := &store.SupportLink{
		ID: ids.New(), TokenHash: hashOf(token), LoginID: login.ID, Note: note, Areas: areas,
		CreatedBy: p.Login.ID, ExpiresAt: s.Now().Add(time.Duration(hours) * time.Hour).UTC(),
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertSupportLink(ctx, tx, l); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "support.create", l.ID, map[string]any{"areas": areas, "hours": hours, "note": note}))
	})
	if err != nil {
		_ = s.db.Tx(ctx, func(tx *sql.Tx) error { return store.DeleteStaffLogin(ctx, tx, login.ID) })
		return Link{}, err
	}
	v := s.view(*l)
	v.Token = token
	return v, nil
}

// Revoke ends a link at once: the helper's session stops and the token no longer works.
func (s *Service) Revoke(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := fullAdmin(p); err != nil {
		return err
	}
	l, err := store.SupportLinkByID(ctx, s.db.R, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if l.RevokedAt == nil {
			if err := store.RevokeSupportLink(ctx, tx, l.ID, s.Now().UTC()); err != nil {
				return err
			}
		}
		if err := store.DeleteLoginSessions(ctx, tx, l.LoginID, nil); err != nil {
			return err
		}
		if err := store.SetLoginStatus(ctx, tx, l.LoginID, store.LoginLocked); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "support.revoke", l.ID, map[string]any{"note": l.Note}))
	})
}

// Redeem opens a link: it returns a session token for the helper's login. It works once.
func (s *Service) Redeem(ctx context.Context, c auth.Client, token string) (string, error) {
	token = strings.ToLower(strings.TrimSpace(token))
	if len(token) < 20 || len(token) > 80 {
		return "", ErrInvalidLink
	}
	l, err := store.SupportLinkByHash(ctx, s.db.R, hashOf(token))
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrInvalidLink
	}
	if err != nil {
		return "", err
	}
	login, err := s.db.LoginByID(ctx, l.LoginID)
	if err != nil || login.Status != store.LoginActive {
		return "", ErrInvalidLink
	}
	var sess string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		ok, err := store.UseSupportLink(ctx, tx, l.ID, c.IP, s.Now().UTC())
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidLink
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "support.redeem", Result: audit.ResultOK,
			TargetType: "support_link", TargetID: l.ID, ActorID: login.ID, Role: login.Role, Details: map[string]any{"note": l.Note, "areas": l.Areas},
		})
	})
	if err != nil {
		return "", err
	}
	if sess, err = s.auth.StartSupportSession(ctx, c, login, l.ExpiresAt); err != nil {
		return "", err
	}
	return sess, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
