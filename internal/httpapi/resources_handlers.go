package httpapi

import (
	"net/http"
	"strconv"
)

// Resource use per account (ADM-SVC-06, USR-DASH-09, ADR-0073).

func (s *Server) getAccountResources(w http.ResponseWriter, r *http.Request) error {
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "day"
	}
	sr, err := s.Resources.Account(r.Context(), principal(r), r.PathValue("id"), rng)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, sr)
	return nil
}

func (s *Server) getServerResources(w http.ResponseWriter, r *http.Request) error {
	minutes := 60
	if v := r.URL.Query().Get("minutes"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			n = -1
		}
		minutes = n
	}
	ov, err := s.Resources.Server(r.Context(), principal(r), minutes)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ov)
	return nil
}

func (s *Server) sampleServerResources(w http.ResponseWriter, r *http.Request) error {
	n, err := s.Resources.SampleNow(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": n})
	return nil
}

func (s *Server) getUsageHistory(w http.ResponseWriter, r *http.Request) error {
	days := 0
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			n = -1
		}
		days = n
	}
	h, err := s.Resources.History(r.Context(), principal(r), r.PathValue("id"), days)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, h)
	return nil
}
