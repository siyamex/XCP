package httpapi

import "net/http"

// getResolvers returns the server's own DNS resolvers (ADM-SRV-03).
func (s *Server) getResolvers(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.Resolvers(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putResolvers(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Servers []string `json:"servers"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetResolvers(r.Context(), client(r), principal(r), in.Servers)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// getTimeSync returns the clock's network time (ADM-SRV-04).
func (s *Server) getTimeSync(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.TimeSync(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putTimeSync(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool     `json:"enabled"`
		Servers []string `json:"servers"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetTimeSync(r.Context(), client(r), principal(r), in.Enabled, in.Servers)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
