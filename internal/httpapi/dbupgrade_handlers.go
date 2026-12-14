package httpapi

import "net/http"

// The MariaDB upgrade wizard (ADM-DB-05, ADR-0114). Admin only, under /server.

func (s *Server) getDBUpgrade(w http.ResponseWriter, r *http.Request) error {
	p, err := s.DBUpgrade.Plan(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

func (s *Server) startDBUpgrade(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	id, err := s.DBUpgrade.Start(r.Context(), client(r), principal(r), in.Confirm)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}
