// Package prefs keeps each login's preferences (USR-DASH-06): the panel's
// language, how dates are shown and the theme.
package prefs

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Languages the panel is translated into.
var Languages = []string{"en"}

// Prefs are a login's preferences.
type Prefs struct {
	Language   string `json:"language"`    // one of Languages
	DateFormat string `json:"date_format"` // auto, iso, eu or us
	Theme      string `json:"theme"`       // system, light or dark
}

// Defaults are a new login's.
var Defaults = Prefs{Language: "en", DateFormat: "auto", Theme: "system"}

// Service keeps the preferences.
type Service struct{ db *store.DB }

// NewService returns the service.
func NewService(db *store.DB) *Service { return &Service{db: db} }

// Get returns the login's preferences.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (Prefs, error) {
	if p == nil {
		return Prefs{}, apperr.ErrForbidden
	}
	raw, err := s.db.LoginPrefs(ctx, p.Login.ID)
	if err != nil {
		return Prefs{}, err
	}
	out := Defaults
	_ = json.Unmarshal([]byte(raw), &out)
	if !out.valid() {
		return Defaults, nil // stored preferences no longer valid (a language removed): the defaults
	}
	return out, nil
}

// Check validates preferences.
func (in Prefs) Check() error {
	switch {
	case !slices.Contains(Languages, in.Language):
		return &validate.Error{Field: "language", Code: validate.CodeFormat, Message: "not a language of the panel"}
	case !slices.Contains([]string{"auto", "iso", "eu", "us"}, in.DateFormat):
		return &validate.Error{Field: "date_format", Code: validate.CodeFormat, Message: "auto, iso, eu or us"}
	case !slices.Contains([]string{"system", "light", "dark"}, in.Theme):
		return &validate.Error{Field: "theme", Code: validate.CodeFormat, Message: "system, light or dark"}
	}
	return nil
}

// Set stores the login's preferences.
func (s *Service) Set(ctx context.Context, p *auth.Principal, in Prefs) (Prefs, error) {
	if p == nil {
		return Prefs{}, apperr.ErrForbidden
	}
	if err := in.Check(); err != nil {
		return Prefs{}, err
	}
	b, err := json.Marshal(in)
	if err != nil {
		return Prefs{}, err
	}
	return in, s.db.SetLoginPrefs(ctx, p.Login.ID, string(b))
}

func (in Prefs) valid() bool { return in.Check() == nil }
