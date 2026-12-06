package httpapi

import "net/http"

// Security advisor (ADM-SEC-06, ADR-0068).

func (s *Server) getAdvisor(w http.ResponseWriter, r *http.Request) error {
	rs, err := s.Advisor.Check(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rs})
	return nil
}

func (s *Server) fixAdvisor(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Advisor.Fix(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
