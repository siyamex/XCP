package httpapi

import (
	"net/http"
	"strconv"
)

// MariaDB's process list and slow query log (ADM-DB-03, ADR-0077).

func (s *Server) listMySQLProcesses(w http.ResponseWriter, r *http.Request) error {
	ps, err := s.Databases.Processes(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ps})
	return nil
}

func (s *Server) killMySQLProcess(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		QueryOnly bool `json:"query_only"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		id = 0
	}
	if err := s.Databases.Kill(r.Context(), client(r), principal(r), id, in.QueryOnly); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getMySQLSlowLog(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Databases.SlowLog(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}
