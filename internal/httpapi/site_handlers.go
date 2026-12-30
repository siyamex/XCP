package httpapi

import (
	"net/http"
	"strings"

	"github.com/siyamex/XCP/internal/site"
)

// The provider's home page (ADR-0247): what the editor works with, and the public pages on the panel's own address.

// showSite answers a visitor with the home page when there is one: at / only without a session, since that is the dashboard of who is signed in.
func (s *Server) showSite(w http.ResponseWriter, r *http.Request) bool {
	if s.Site == nil {
		return false
	}
	switch p := r.URL.Path; {
	case p == "/":
		if c, err := r.Cookie(s.cookieName); err == nil && c.Value != "" {
			return false
		}
		w.Header().Add("Vary", "Cookie")
	case p != "/home" && p != "/status" && p != "/robots.txt" && p != "/sitemap.xml" && !strings.HasPrefix(p, "/p/") && !strings.HasPrefix(p, "/site-assets/"):
		return false
	}
	return s.Site.Serve(w, r)
}

func (s *Server) getSite(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.Get(r.Context(), principal(r))
	return reply(w, v, err)
}

func reply(w http.ResponseWriter, v any, err error) error {
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putSite(w http.ResponseWriter, r *http.Request) error {
	var in site.Content
	if err := decodeJSONLimit(w, r, &in, 3<<20); err != nil {
		return err
	}
	v, err := s.Site.Save(r.Context(), principal(r), in)
	return reply(w, v, err)
}

func (s *Server) publishSite(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.Publish(r.Context(), client(r), principal(r))
	return reply(w, v, err)
}

func (s *Server) revertSite(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.Revert(r.Context(), principal(r))
	return reply(w, v, err)
}

func (s *Server) putSiteOptions(w http.ResponseWriter, r *http.Request) error {
	var in site.Options
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Site.SetOptions(r.Context(), client(r), principal(r), in)
	return reply(w, v, err)
}

func (s *Server) previewSite(w http.ResponseWriter, r *http.Request) error {
	return s.Site.Preview(w, r, principal(r))
}

func (s *Server) listSiteThemes(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.Themes(r.Context(), principal(r))
	return reply(w, map[string]any{"items": v, "words": site.Words, "icons": site.IconNames()}, err)
}

func (s *Server) uploadSiteTheme(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.AddTheme(r.Context(), client(r), principal(r), http.MaxBytesReader(w, r.Body, site.MaxTheme+1))
	return reply(w, v, err)
}

func (s *Server) deleteSiteTheme(w http.ResponseWriter, r *http.Request) error {
	if err := s.Site.DeleteTheme(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) downloadSiteTheme(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	b, err := s.Site.ThemeZip(r.Context(), principal(r), id)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="theme-`+id+`.zip"`) // the id exists, so it is letters, digits and hyphens
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b) //nolint:gosec // G705: a zip we made, sent as a download
	return nil
}

func (s *Server) uploadSiteImage(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.AddImage(r.Context(), principal(r), r.URL.Query().Get("name"), http.MaxBytesReader(w, r.Body, site.MaxImage+1))
	return reply(w, v, err)
}

func (s *Server) deleteSiteImage(w http.ResponseWriter, r *http.Request) error {
	if err := s.Site.DeleteImage(r.Context(), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Site.Incidents(r.Context(), principal(r))
	return reply(w, map[string]any{"items": v}, err)
}

func (s *Server) saveIncident(w http.ResponseWriter, r *http.Request) error {
	var in site.IncidentInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Site.SaveIncident(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	return reply(w, map[string]any{"items": v}, err)
}

func (s *Server) deleteIncident(w http.ResponseWriter, r *http.Request) error {
	if err := s.Site.DeleteIncident(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
