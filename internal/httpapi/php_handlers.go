package httpapi

import (
	"context"
	"net/http"

	"github.com/siyamex/XCP/internal/auth"
)

// Installing and removing PHP versions (ADR-0248). Admin only, under /server.

func (s *Server) getPHP(w http.ResponseWriter, r *http.Request) error {
	o, err := s.PHP.Overview(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) installPHP(w http.ResponseWriter, r *http.Request) error {
	return s.phpJob(w, r, s.PHP.Install)
}

func (s *Server) removePHP(w http.ResponseWriter, r *http.Request) error {
	return s.phpJob(w, r, s.PHP.Remove)
}

func (s *Server) phpJob(w http.ResponseWriter, r *http.Request, do func(context.Context, auth.Client, *auth.Principal, string) (string, error)) error {
	id, err := do(r.Context(), client(r), principal(r), r.PathValue("version"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}
