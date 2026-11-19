package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/siyamex/XCP/internal/auth"
)

// rp is the relying party of a passkey ceremony: the host the browser
// used (ADR-0048).
func (s *Server) rp(r *http.Request) (auth.RP, error) {
	return auth.RPFor(r.Host, s.SecureCookies)
}

type passkeyAnswer struct {
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
}

func (s *Server) listPasskeys(w http.ResponseWriter, r *http.Request) error {
	pks, err := s.Auth.Passkeys(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": pks})
	return nil
}

func (s *Server) beginPasskeyRegistration(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	rp, err := s.rp(r)
	if err != nil {
		return err
	}
	o, err := s.Auth.BeginPasskeyRegistration(r.Context(), principal(r), rp, in.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) finishPasskeyRegistration(w http.ResponseWriter, r *http.Request) error {
	var in passkeyAnswer
	if err := decodeJSONLimit(w, r, &in, 64<<10); err != nil {
		return err
	}
	pk, codes, err := s.Auth.FinishPasskeyRegistration(r.Context(), client(r), principal(r), in.Ceremony, in.Credential)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"passkey": pk, "recovery_codes": codes})
	return nil
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.DeletePasskey(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) beginPasskeyLogin(w http.ResponseWriter, r *http.Request) error {
	rp, err := s.rp(r)
	if err != nil {
		return err
	}
	o, err := s.Auth.BeginPasskeyLogin(r.Context(), rp)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) finishPasskeyLogin(w http.ResponseWriter, r *http.Request) error {
	var in passkeyAnswer
	if err := decodeJSONLimit(w, r, &in, 64<<10); err != nil {
		return err
	}
	res, err := s.Auth.FinishPasskeyLogin(r.Context(), client(r), in.Ceremony, in.Credential)
	if err != nil {
		return err
	}
	if old, err := r.Cookie(s.cookieName); err == nil && old.Value != "" {
		_ = s.Auth.Logout(r.Context(), client(r), old.Value)
	}
	s.setSessionCookie(w, res.Token)
	writeJSON(w, http.StatusOK, loginResponse{MFAMethods: []string{}, MustChangePassword: res.MustChangePassword, CSRFToken: auth.CSRFToken(res.Token)})
	return nil
}

func (s *Server) beginPasskeyMFA(w http.ResponseWriter, r *http.Request) error {
	rp, err := s.rp(r)
	if err != nil {
		return err
	}
	o, err := s.Auth.BeginPasskeyMFA(r.Context(), sessionToken(r), rp)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) finishPasskeyMFA(w http.ResponseWriter, r *http.Request) error {
	var in passkeyAnswer
	if err := decodeJSONLimit(w, r, &in, 64<<10); err != nil {
		return err
	}
	if err := s.Auth.FinishPasskeyMFA(r.Context(), client(r), sessionToken(r), in.Ceremony, in.Credential); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
