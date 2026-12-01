package httpapi

import "net/http"

// PostgreSQL on or off (ADM-DB-07, ADR-0058).

func (s *Server) getPostgreSQL(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Databases.PostgreSQL(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putPostgreSQL(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Databases.SetPostgreSQL(r.Context(), client(r), principal(r), in.Enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
