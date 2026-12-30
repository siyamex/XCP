package httpapi

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/siyamex/XCP/internal/sso"
)

// Single sign-on of admins through OpenID Connect (ADM-SEC-13, ADR-0109).

const ssoCookie = "xcp_sso"

func (s *Server) ssoPublic(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, s.SSO.Public(r.Context(), r.Host))
	return nil
}

// ssoFail sends the browser back to the sign-in page with a word saying why.
func (s *Server) ssoFail(w http.ResponseWriter, r *http.Request, err error) {
	code := "failed"
	var f *sso.Failure
	if errors.As(err, &f) {
		code = f.Code
	} else {
		s.Log.Warn("single sign-on", "err", err)
	}
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Value: "", Path: "/api/v1/auth/oidc", MaxAge: -1, HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode}) //nolint:gosec // G124: Secure depends on dev mode
	http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(code), http.StatusFound)
}

func (s *Server) ssoStart(w http.ResponseWriter, r *http.Request) error {
	to, cookie, err := s.SSO.Start(r.Context())
	if err != nil {
		s.ssoFail(w, r, err)
		return nil
	}
	// Lax, so it comes back with the provider's redirect to the callback; gone after ten minutes.
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Value: cookie, Path: "/api/v1/auth/oidc", MaxAge: 600, HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode}) //nolint:gosec // G124: Secure depends on dev mode
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

func (s *Server) ssoCallback(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var cookie string
	if c, err := r.Cookie(ssoCookie); err == nil {
		cookie = c.Value
	}
	token, err := s.SSO.Callback(r.Context(), client(r), sso.CallbackInput{Code: q.Get("code"), State: q.Get("state"), ProviderError: q.Get("error"), Cookie: cookie})
	if err != nil {
		s.ssoFail(w, r, err)
		return nil
	}
	if old, err := r.Cookie(s.cookieName); err == nil && old.Value != "" {
		_ = s.Auth.Logout(r.Context(), client(r), old.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Value: "", Path: "/api/v1/auth/oidc", MaxAge: -1, HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode}) //nolint:gosec // G124: Secure depends on dev mode
	s.setSessionCookie(w, token)
	http.Redirect(w, r, "/", http.StatusFound)
	return nil
}

func (s *Server) getSSO(w http.ResponseWriter, r *http.Request) error {
	v, err := s.SSO.Get(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putSSO(w http.ResponseWriter, r *http.Request) error {
	var in sso.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.SSO.Save(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) testSSO(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Issuer string `json:"issuer"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.SSO.Test(r.Context(), principal(r), in.Issuer)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
