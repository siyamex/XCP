// Package announcements shows news on dashboards (ADM-UI-03, ADR-0045):
// the admin writes to customers, resellers or both; a reseller to its own
// customers. Each reader sees what has started and not ended, and can
// dismiss it.
package announcements

import (
	"context"
	"database/sql"
	"slices"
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
	MaxTitle = 200
	MaxBody  = 4000
	// MaxPerOwner bounds an owner's announcements (ended ones count until removed).
	MaxPerOwner = 100
)

// Audiences and levels.
const (
	AudienceCustomers = "customers"
	AudienceResellers = "resellers"
	AudienceAll       = "all"
	LevelInfo         = "info"
	LevelWarning      = "warning"
)

// Service keeps the announcements.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	Now   func() time.Time
}

// NewService returns the announcements service.
func NewService(db *store.DB, rec *audit.Recorder) *Service {
	return &Service{db: db, audit: rec, Now: time.Now}
}

// Announcement is one as its writer manages it.
type Announcement struct {
	ID        string     `json:"id"`
	Audience  string     `json:"audience"`
	Level     string     `json:"level"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	StartsAt  time.Time  `json:"starts_at"`
	EndsAt    *time.Time `json:"ends_at"`
	State     string     `json:"state"` // scheduled, shown or ended
	Dismissed int        `json:"dismissed"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Item is one as a reader sees it.
type Item struct {
	ID       string    `json:"id"`
	Level    string    `json:"level"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	StartsAt time.Time `json:"starts_at"`
	From     string    `json:"from"` // admin or reseller
}

// Input is a new or changed announcement.
type Input struct {
	Audience string     `json:"audience"`
	Level    string     `json:"level"`
	Title    string     `json:"title"`
	Body     string     `json:"body"`
	StartsAt *time.Time `json:"starts_at"` // nil: now
	EndsAt   *time.Time `json:"ends_at"`   // nil: until removed
}

func owner(p *auth.Principal) (string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return "", nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return p.Login.ID, nil
	}
	return "", apperr.ErrForbidden
}

func badField(field, code, msg string) error {
	return &validate.Error{Field: field, Code: code, Message: msg}
}

func event(c auth.Client, p *auth.Principal, action, id string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "announcement", TargetID: id, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func (s *Service) state(a store.Announcement) string {
	now := s.Now()
	switch {
	case a.StartsAt.After(now):
		return "scheduled"
	case a.EndsAt != nil && !a.EndsAt.After(now):
		return "ended"
	}
	return "shown"
}

// List returns the caller's own announcements (admin or reseller).
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Announcement, error) {
	o, err := owner(p)
	if err != nil {
		return nil, err
	}
	as, err := store.OwnerAnnouncements(ctx, s.db.R, o)
	if err != nil {
		return nil, err
	}
	out := make([]Announcement, 0, len(as))
	for _, a := range as {
		n, err := store.CountDismissals(ctx, s.db.R, a.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, Announcement{
			ID: a.ID, Audience: a.Audience, Level: a.Level, Title: a.Title, Body: a.Body,
			StartsAt: a.StartsAt, EndsAt: a.EndsAt, State: s.state(a), Dismissed: n, UpdatedAt: a.UpdatedAt,
		})
	}
	return out, nil
}

func (s *Service) check(p *auth.Principal, in Input) (Input, error) {
	in.Title, in.Body = strings.TrimSpace(in.Title), strings.TrimSpace(strings.ReplaceAll(in.Body, "\r\n", "\n"))
	switch {
	case in.Title == "" || utf8.RuneCountInString(in.Title) > MaxTitle || strings.ContainsAny(in.Title, "\r\n"):
		return in, badField("title", validate.CodeRequired, "a title of at most 200 characters on one line")
	case utf8.RuneCountInString(in.Body) > MaxBody:
		return in, badField("body", validate.CodeTooLong, "at most 4000 characters")
	case !slices.Contains([]string{LevelInfo, LevelWarning}, in.Level):
		return in, badField("level", validate.CodeFormat, "info or warning")
	}
	if p.Login.Role == store.RoleReseller {
		if in.Audience != AudienceCustomers {
			return in, badField("audience", validate.CodeFormat, "a reseller writes to its own customers")
		}
	} else if !slices.Contains([]string{AudienceCustomers, AudienceResellers, AudienceAll}, in.Audience) {
		return in, badField("audience", validate.CodeFormat, "customers, resellers or all")
	}
	if in.StartsAt == nil {
		now := s.Now().UTC().Truncate(time.Second)
		in.StartsAt = &now
	}
	if in.EndsAt != nil && !in.EndsAt.After(*in.StartsAt) {
		return in, badField("ends_at", validate.CodeOutOfRange, "the end must be after the start")
	}
	return in, nil
}

// Save adds an announcement (id "") or changes one of the caller's.
func (s *Service) Save(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Input) (Announcement, error) {
	o, err := owner(p)
	if err != nil {
		return Announcement{}, err
	}
	if in, err = s.check(p, in); err != nil {
		return Announcement{}, err
	}
	now := s.Now().UTC()
	a := store.Announcement{
		ID: id, OwnerID: o, Audience: in.Audience, Level: in.Level, Title: in.Title, Body: in.Body,
		StartsAt: in.StartsAt.UTC(), EndsAt: in.EndsAt, CreatedBy: p.Login.ID, CreatedAt: now, UpdatedAt: now,
	}
	if a.EndsAt != nil {
		t := a.EndsAt.UTC()
		a.EndsAt = &t
	}
	if id != "" {
		old, err := store.AnnouncementByID(ctx, s.db.R, id)
		if err != nil {
			return Announcement{}, err
		}
		if old.OwnerID != o {
			return Announcement{}, store.ErrNotFound
		}
		a.CreatedBy, a.CreatedAt = old.CreatedBy, old.CreatedAt
	} else {
		mine, err := store.OwnerAnnouncements(ctx, s.db.R, o)
		if err != nil {
			return Announcement{}, err
		}
		if len(mine) >= MaxPerOwner {
			return Announcement{}, apperr.NewConflict("too_many", "remove old announcements first")
		}
		a.ID = ids.New()
	}
	action := "announcement.create"
	if id != "" {
		action = "announcement.update"
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutAnnouncement(ctx, tx, &a); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, a.ID, map[string]any{"title": a.Title, "audience": a.Audience, "level": a.Level}))
	})
	if err != nil {
		return Announcement{}, err
	}
	return Announcement{
		ID: a.ID, Audience: a.Audience, Level: a.Level, Title: a.Title, Body: a.Body,
		StartsAt: a.StartsAt, EndsAt: a.EndsAt, State: s.state(a), UpdatedAt: a.UpdatedAt,
	}, nil
}

// Delete removes one of the caller's announcements.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	o, err := owner(p)
	if err != nil {
		return err
	}
	a, err := store.AnnouncementByID(ctx, s.db.R, id)
	if err != nil {
		return err
	}
	if a.OwnerID != o {
		return store.ErrNotFound
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteAnnouncement(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "announcement.delete", id, map[string]any{"title": a.Title}))
	})
}

// whose returns the owners and audiences whose announcements a login sees:
// a customer the admin's for customers and its reseller's; a reseller the
// admin's for resellers. Admins see none (they write them).
func (s *Service) whose(ctx context.Context, p *auth.Principal) (owners, audiences []string, err error) {
	switch p.Login.Role {
	case store.RoleUser:
		owners = []string{""}
		if p.Login.AccountID != "" {
			a, err := s.db.AccountByID(ctx, p.Login.AccountID)
			if err != nil {
				return nil, nil, err
			}
			if a.OwnerID != "" {
				owners = append(owners, a.OwnerID)
			}
		}
		return owners, []string{AudienceCustomers, AudienceAll}, nil
	case store.RoleReseller:
		return []string{""}, []string{AudienceResellers, AudienceAll}, nil
	}
	return nil, nil, nil
}

// Current returns what the caller sees on its dashboard now.
func (s *Service) Current(ctx context.Context, p *auth.Principal) ([]Item, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	owners, audiences, err := s.whose(ctx, p)
	if err != nil {
		return nil, err
	}
	as, err := store.CurrentAnnouncements(ctx, s.db.R, p.Login.ID, s.Now().UTC(), owners, audiences)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(as))
	for _, a := range as {
		from := "admin"
		if a.OwnerID != "" {
			from = "reseller"
		}
		out = append(out, Item{ID: a.ID, Level: a.Level, Title: a.Title, Body: a.Body, StartsAt: a.StartsAt, From: from})
	}
	return out, nil
}

// Dismiss hides an announcement the caller sees from its dashboard.
func (s *Service) Dismiss(ctx context.Context, p *auth.Principal, id string) error {
	items, err := s.Current(ctx, p)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(items, func(i Item) bool { return i.ID == id }) {
		return store.ErrNotFound
	}
	return store.DismissAnnouncement(ctx, s.db.W, id, p.Login.ID, s.Now().UTC())
}
