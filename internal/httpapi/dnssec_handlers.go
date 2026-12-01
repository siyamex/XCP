package httpapi

import "net/http"

// DNSSEC of a zone (ADM-DNS-05, USR-DNS-05).

func (s *Server) getDNSSEC(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Zones.DNSSEC(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putDNSSEC(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Zones.SetDNSSEC(r.Context(), client(r), principal(r), r.PathValue("id"), in.Enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
