package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/wpmanager"
)

// WordPress manager (USR-APP-02, ADR-0061).

func (s *Server) listWordPress(w http.ResponseWriter, r *http.Request) error {
	items, err := s.WordPress.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) wordPressDetails(w http.ResponseWriter, r *http.Request) error {
	d, err := s.WordPress.Details(r.Context(), principal(r), r.PathValue("id"), r.URL.Query().Get("folder"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

func (s *Server) wordPressAction(w http.ResponseWriter, r *http.Request) error {
	var in wpmanager.ActionInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.WordPress.Action(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}
