package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/rediscache"
)

// Redis per account (USR-DB-09, ADR-0065).

func (s *Server) getRedis(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Redis.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) setRedis(w http.ResponseWriter, r *http.Request) error {
	var in rediscache.SetInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Redis.Set(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) flushRedis(w http.ResponseWriter, r *http.Request) error {
	if err := s.Redis.Flush(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
