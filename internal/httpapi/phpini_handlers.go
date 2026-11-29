package httpapi

import "net/http"

// getPHPIni returns a PHP version's server-wide settings (ADM-WEB-05).
func (s *Server) getPHPIni(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.PHPIni(r.Context(), principal(r), r.PathValue("version"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putPHPIni(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Values map[string]string `json:"values"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetPHPIni(r.Context(), client(r), principal(r), r.PathValue("version"), in.Values)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
