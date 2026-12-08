package httpapi

import "net/http"

// The system file editor for allow-listed configuration overrides (ADM-SRV-11, ADR-0090).

func (s *Server) listOverrides(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Settings.Overrides(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) getOverride(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Settings.Override(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) putOverride(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Content string `json:"content"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	o, err := s.Settings.SetOverride(r.Context(), client(r), principal(r), r.PathValue("id"), in.Content)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}
