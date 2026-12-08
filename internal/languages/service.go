// Package languages is the language manager (ADM-UI-02, ADR-0091): the admin
// adds translations of the panel's pages, switches them on, edits the strings
// and exports and imports them as JSON. English is built into the web app.
package languages

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bounds.
const (
	MaxLanguages = 40
	MaxKeys      = 20000
	MaxKeyLen    = 200
	MaxTextLen   = 4000
	MaxTotal     = 2 << 20
	MaxNameLen   = 60
)

var (
	codeRE = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`)
	keyRE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]*$`)
)

// Service manages languages.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	Now   func() time.Time
}

// NewService returns a Service.
func NewService(db *store.DB, rec *audit.Recorder) *Service {
	return &Service{db: db, audit: rec, Now: time.Now}
}

// Item is a language as the admin sees it in the list.
type Item struct {
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	Keys      int       `json:"keys"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Language is one with its strings, also the export and import format.
type Language struct {
	Code    string            `json:"code"`
	Name    string            `json:"name"`
	Enabled bool              `json:"enabled"`
	Strings map[string]string `json:"strings"`
}

// Public is a switched-on language, for the language picker.
type Public struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func bad(field, format string, a ...any) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: fmt.Sprintf(format, a...)}
}

func event(c auth.Client, p *auth.Principal, action, code string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "language", TargetID: code, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// CheckCode validates a language code such as "de" or "pt-BR". "en" is
// built in and cannot be replaced.
func CheckCode(code string) error {
	if !codeRE.MatchString(code) {
		return bad("code", "a language code is two or three letters, with an optional region, like de or pt-BR")
	}
	if strings.EqualFold(code, "en") {
		return bad("code", "English is built in")
	}
	return nil
}

// CheckStrings validates the strings: bounded, keys of letters, digits, dots,
// dashes and underscores, text without control characters other than line breaks.
func CheckStrings(m map[string]string) error {
	if len(m) > MaxKeys {
		return bad("strings", "at most %d strings", MaxKeys)
	}
	total := 0
	for k, v := range m {
		if len(k) > MaxKeyLen || !keyRE.MatchString(k) {
			return bad("strings", "%q is not a valid key", trunc(k))
		}
		if len(v) > MaxTextLen || !utf8.ValidString(v) {
			return bad("strings", "the text of %q is not valid text or is longer than %d bytes", k, MaxTextLen)
		}
		for _, r := range v {
			if r < 0x20 && r != '\n' && r != '\t' {
				return bad("strings", "the text of %q has a control character", k)
			}
		}
		total += len(k) + len(v)
	}
	if total > MaxTotal {
		return bad("strings", "the strings are larger than %d bytes", MaxTotal)
	}
	return nil
}

func trunc(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

// Enabled lists the switched-on languages (public: sign-in page).
func (s *Service) Enabled(ctx context.Context) ([]Public, error) {
	ls, err := store.Languages(ctx, s.db.R, false)
	if err != nil {
		return nil, err
	}
	out := []Public{}
	for _, l := range ls {
		if l.Enabled {
			out = append(out, Public{Code: l.Code, Name: l.Name})
		}
	}
	return out, nil
}

// Strings returns a switched-on language's strings (public); ErrNotFound if
// it is unknown or switched off.
func (s *Service) Strings(ctx context.Context, code string) (map[string]string, error) {
	l, err := store.LanguageByCode(ctx, s.db.R, code)
	if err != nil {
		return nil, err
	}
	if !l.Enabled {
		return nil, store.ErrNotFound
	}
	return decode(l.Strings)
}

func decode(raw string) (map[string]string, error) {
	m := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// List returns every language (admins).
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Item, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ls, err := store.Languages(ctx, s.db.R, true)
	if err != nil {
		return nil, err
	}
	out := []Item{}
	for _, l := range ls {
		m, err := decode(l.Strings)
		if err != nil {
			return nil, err
		}
		out = append(out, Item{Code: l.Code, Name: l.Name, Enabled: l.Enabled, Keys: len(m), UpdatedAt: l.UpdatedAt})
	}
	return out, nil
}

// Get returns one with its strings (admins), for the editor and for export.
func (s *Service) Get(ctx context.Context, p *auth.Principal, code string) (Language, error) {
	if err := admin(p); err != nil {
		return Language{}, err
	}
	l, err := store.LanguageByCode(ctx, s.db.R, code)
	if err != nil {
		return Language{}, err
	}
	m, err := decode(l.Strings)
	if err != nil {
		return Language{}, err
	}
	return Language{Code: l.Code, Name: l.Name, Enabled: l.Enabled, Strings: m}, nil
}

// Put creates or replaces a language (admins); import is the same call with
// an exported file.
func (s *Service) Put(ctx context.Context, c auth.Client, p *auth.Principal, in Language) (Language, error) {
	if err := admin(p); err != nil {
		return Language{}, err
	}
	if err := CheckCode(in.Code); err != nil {
		return Language{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > MaxNameLen || strings.ContainsAny(in.Name, "\r\n\t") {
		return Language{}, bad("name", "a name of 1 to %d characters on one line is required", MaxNameLen)
	}
	if in.Strings == nil {
		in.Strings = map[string]string{}
	}
	if err := CheckStrings(in.Strings); err != nil {
		return Language{}, err
	}
	raw, err := json.Marshal(in.Strings)
	if err != nil {
		return Language{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		ls, err := store.Languages(ctx, tx, false)
		if err != nil {
			return err
		}
		found := false
		for _, l := range ls {
			found = found || l.Code == in.Code
		}
		if !found && len(ls) >= MaxLanguages {
			return apperr.NewConflict("limit", fmt.Sprintf("at most %d languages", MaxLanguages))
		}
		if err := store.PutLanguage(ctx, tx, &store.Language{Code: in.Code, Name: in.Name, Enabled: in.Enabled, Strings: string(raw), UpdatedAt: s.Now().UTC()}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "language.put", in.Code, map[string]any{"name": in.Name, "enabled": in.Enabled, "keys": len(in.Strings)}))
	})
	if err != nil {
		return Language{}, err
	}
	return in, nil
}

// Delete removes a language (admins).
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, code string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteLanguage(ctx, tx, code); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "language.delete", code, nil))
	})
}
