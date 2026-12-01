package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/prefs"
)

// search finds what the login may see by name (USR-DASH-02).
func (s *Server) search(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Search.Find(r.Context(), principal(r), r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// getPrefs returns the login's preferences (USR-DASH-06).
func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Prefs.Get(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": p, "languages": prefs.Languages})
	return nil
}

func (s *Server) putPrefs(w http.ResponseWriter, r *http.Request) error {
	var in prefs.Prefs
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	p, err := s.Prefs.Set(r.Context(), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": p, "languages": prefs.Languages})
	return nil
}
