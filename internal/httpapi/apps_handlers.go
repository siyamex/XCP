package httpapi

import (
	"net/http"
	"strconv"

	"github.com/siyamex/XCP/internal/webapps"
)

// Node.js and Python apps (USR-APP-03, 04; ADR-0059).

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Apps.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request) error {
	var in webapps.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Apps.Create(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

func (s *Server) updateApp(w http.ResponseWriter, r *http.Request) error {
	var in webapps.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Apps.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, a)
	return nil
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Apps.Delete(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) appRunning(on bool) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		jobID, err := s.Apps.SetRunning(r.Context(), client(r), principal(r), r.PathValue("id"), on)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
		return nil
	}
}

func (s *Server) restartApp(w http.ResponseWriter, r *http.Request) error {
	if err := s.Apps.Restart(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) installApp(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Apps.Install(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) appLogs(w http.ResponseWriter, r *http.Request) error {
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if lines == 0 {
		lines = 200
	}
	text, err := s.Apps.Logs(r.Context(), principal(r), r.PathValue("id"), lines)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
	return nil
}
