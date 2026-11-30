package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/apptools"
)

// toolActions lists the Composer and WP-CLI actions (USR-APP-07).
func (s *Server) toolActions(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, http.StatusOK, apptools.Actions())
	return nil
}

func (s *Server) runTool(w http.ResponseWriter, r *http.Request) error {
	var in apptools.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	id, err := s.Tools.Run(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}
