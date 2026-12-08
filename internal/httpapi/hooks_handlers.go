package httpapi

import "net/http"

// The admin's hook programs (ADR-0094).

func (s *Server) listHooks(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Hooks.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}
