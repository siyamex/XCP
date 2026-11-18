package httpapi

import "net/http"

func (s *Server) sshOverview(w http.ResponseWriter, r *http.Request) error {
	o, err := s.SSH.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) addSSHKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	k, err := s.SSH.Add(r.Context(), client(r), principal(r), r.PathValue("id"), in.Name, in.PublicKey)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, k)
	return nil
}

func (s *Server) generateSSHKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name       string `json:"name"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	g, err := s.SSH.Generate(r.Context(), client(r), principal(r), r.PathValue("id"), in.Name, in.Passphrase)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusAccepted, g)
	return nil
}

func (s *Server) deleteSSHKey(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.SSH.Delete(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}
