package httpapi

import (
	"net/http"
	"strconv"

	"github.com/siyamex/XCP/internal/uptime"
)

// Uptime checks of an account (USR-STAT-06, ADR-0103).

func (s *Server) listUptime(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Uptime.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "max": uptime.MaxChecks})
	return nil
}

func (s *Server) createUptime(w http.ResponseWriter, r *http.Request) error {
	var in uptime.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	c, err := s.Uptime.Create(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, c)
	return nil
}

func (s *Server) updateUptime(w http.ResponseWriter, r *http.Request) error {
	var in uptime.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	c, err := s.Uptime.Update(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("check"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (s *Server) deleteUptime(w http.ResponseWriter, r *http.Request) error {
	if err := s.Uptime.Delete(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("check")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) uptimeSamples(w http.ResponseWriter, r *http.Request) error {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	items, err := s.Uptime.Samples(r.Context(), principal(r), r.PathValue("id"), r.PathValue("check"), hours)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) uptimeNow(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Uptime.CheckNow(r.Context(), principal(r), r.PathValue("id"), r.PathValue("check"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}
