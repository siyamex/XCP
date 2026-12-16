package httpapi

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/siyamex/XCP/internal/samlsso"
	"github.com/siyamex/XCP/internal/store"
)

// Single sign-on of admins through SAML 2.0 (ADM-SEC-13, ADR-0150).

const samlCookie = "xcp_saml"

func (s *Server) samlPublic(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, s.SAML.Public(r.Context()))
	return nil
}

func (s *Server) samlFail(w http.ResponseWriter, r *http.Request, err error) {
	code := "failed"
	var f *samlsso.Failure
	if errors.As(err, &f) {
		code = f.Code
	} else {
		s.Log.Warn("saml sign-in", "err", err)
	}
	http.SetCookie(w, &http.Cookie{Name: samlCookie, Value: "", Path: "/api/v1/auth/saml", MaxAge: -1, HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteNoneMode}) //nolint:gosec // G124: Secure depends on dev mode
	http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(code), http.StatusFound)
}

func (s *Server) samlStart(w http.ResponseWriter, r *http.Request) error {
	to, cookie, err := s.SAML.Start(r.Context())
	if err != nil {
		s.samlFail(w, r, err)
		return nil
	}
	// The provider's page posts the answer back from another site: a cookie must travel with that POST, so it is SameSite=None (and Secure); it holds only
	// the sealed id of the request, for ten minutes.
	sameSite := http.SameSiteNoneMode
	if !s.SecureCookies {
		sameSite = http.SameSiteLaxMode // local development over http: None needs Secure
	}
	http.SetCookie(w, &http.Cookie{Name: samlCookie, Value: cookie, Path: "/api/v1/auth/saml", MaxAge: 600, HttpOnly: true, Secure: s.SecureCookies, SameSite: sameSite}) //nolint:gosec // G124: Secure depends on dev mode
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

func (s *Server) samlACS(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var cookie string
	if c, err := r.Cookie(samlCookie); err == nil {
		cookie = c.Value
	}
	token, err := s.SAML.Callback(r.Context(), client(r), r, cookie)
	if err != nil {
		s.samlFail(w, r, err)
		return nil
	}
	if old, err := r.Cookie(s.cookieName); err == nil && old.Value != "" {
		_ = s.Auth.Logout(r.Context(), client(r), old.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: samlCookie, Value: "", Path: "/api/v1/auth/saml", MaxAge: -1, HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteNoneMode}) //nolint:gosec // G124: Secure depends on dev mode
	s.setSessionCookie(w, token)                                                                                                                                                  // Lax: the redirect below is a normal navigation, which sends it
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}

func (s *Server) samlMetadata(w http.ResponseWriter, r *http.Request) error {
	b, err := s.SAML.SPMetadata(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = w.Write(b)
	return nil
}

func (s *Server) getSAML(w http.ResponseWriter, r *http.Request) error {
	v, err := s.SAML.Get(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putSAML(w http.ResponseWriter, r *http.Request) error {
	var in samlsso.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.SAML.Save(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) testSAML(w http.ResponseWriter, r *http.Request) error {
	var in samlsso.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.SAML.Test(r.Context(), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
