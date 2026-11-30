package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/serversettings"
)

// getWeb returns the web server settings and pool defaults (ADM-WEB-02, ADM-WEB-06).
func (s *Server) getWeb(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.GetWeb(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putWeb(w http.ResponseWriter, r *http.Request) error {
	var in serversettings.WebGlobal
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetWeb(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
