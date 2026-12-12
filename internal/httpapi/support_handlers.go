package httpapi

import (
	"errors"
	"net/http"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/support"
)

// Temporary support access (ADM-SUP-02, ADR-0101).

func (s *Server) listSupportLinks(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Support.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "areas": StaffAreaList, "max_hours": support.MaxHours})
	return nil
}

func (s *Server) createSupportLink(w http.ResponseWriter, r *http.Request) error {
	var in support.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	l, err := s.Support.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, l)
	return nil
}

func (s *Server) revokeSupportLink(w http.ResponseWriter, r *http.Request) error {
	if err := s.Support.Revoke(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// redeemSupportLink opens a link: a session for its helper, set as the cookie like a sign-in.
func (s *Server) redeemSupportLink(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	token, err := s.Support.Redeem(r.Context(), client(r), in.Token)
	if err != nil {
		if errors.Is(err, support.ErrInvalidLink) {
			return newAPIError(http.StatusUnauthorized, "invalid_link", err.Error())
		}
		return err
	}
	if old, err := r.Cookie(s.cookieName); err == nil && old.Value != "" {
		_ = s.Auth.Logout(r.Context(), client(r), old.Value)
	}
	s.setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, loginResponse{CSRFToken: auth.CSRFToken(token)})
	return nil
}
