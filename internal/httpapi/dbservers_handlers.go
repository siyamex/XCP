package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/dbservers"
)

// External MariaDB servers (ADM-DB-06, ADR-0118). Admin only, under /server.

func (s *Server) listDBServers(w http.ResponseWriter, r *http.Request) error {
	l, err := s.DBServers.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) createDBServer(w http.ResponseWriter, r *http.Request) error {
	var in dbservers.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.DBServers.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) testDBServer(w http.ResponseWriter, r *http.Request) error {
	var in dbservers.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.DBServers.Test(r.Context(), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) updateDBServer(w http.ResponseWriter, r *http.Request) error {
	var in dbservers.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.DBServers.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteDBServer(w http.ResponseWriter, r *http.Request) error {
	if err := s.DBServers.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) setDBServerDefault(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.DBServers.SetDefault(r.Context(), client(r), principal(r), in.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
