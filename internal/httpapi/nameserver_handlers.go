package httpapi

import "net/http"

func (s *Server) getZoneNameservers(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Zones.Nameservers(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putZoneNameservers(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Own bool `json:"own"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Zones.SetOwnNameservers(r.Context(), client(r), principal(r), r.PathValue("id"), in.Own)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) getResellerNameservers(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Zones.ResellerNameservers(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putResellerNameservers(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Nameservers []string `json:"nameservers"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Zones.SetResellerNameservers(r.Context(), client(r), principal(r), in.Nameservers)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
