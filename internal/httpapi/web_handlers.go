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

// getWebStatus is the web server status page (ADM-WEB-07).
func (s *Server) getWebStatus(w http.ResponseWriter, r *http.Request) error {
	v, err := s.ServerInfo.WebStatus(r.Context(), principal(r), intQuery(r, "days", 1))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// getLogRotation returns the log rotation settings (ADM-WEB-08).
func (s *Server) getLogRotation(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.GetLogRotation(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putLogRotation(w http.ResponseWriter, r *http.Request) error {
	var in serversettings.LogRotation
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetLogRotation(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
