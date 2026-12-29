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

// getGlobalInclude returns the custom directives of every website (ADM-WEB-03).
func (s *Server) getGlobalInclude(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.GetWebInclude(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putGlobalInclude(w http.ResponseWriter, r *http.Request) error {
	var in serversettings.WebInclude
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetWebInclude(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// getInclude returns the custom directives of an account or a domain.
func (s *Server) getInclude(scope string) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		v, err := s.Domains.GetWebInclude(r.Context(), principal(r), scope, r.PathValue("id"))
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, v)
		return nil
	}
}

func (s *Server) putInclude(scope string) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Content string `json:"content"`
		}
		if err := decodeJSON(w, r, &in); err != nil {
			return err
		}
		v, err := s.Domains.SetWebInclude(r.Context(), client(r), principal(r), scope, r.PathValue("id"), in.Content)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, v)
		return nil
	}
}

// getWebFront returns the web front (ADM-WEB-01).
func (s *Server) getWebFront(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.GetFront(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putWebFront(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetFront(r.Context(), client(r), principal(r), in.Mode)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// getSchedules lists the scheduled jobs and when they run (ADR-0232).
func (s *Server) getSchedules(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.Schedules(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}

func (s *Server) putSchedule(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Spec string `json:"spec"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetSchedule(r.Context(), client(r), principal(r), r.PathValue("kind"), in.Spec)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}
