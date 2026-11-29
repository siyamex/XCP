package httpapi

import (
	"net/http"
	"time"
)

// rootReauth is how recent the admin's password confirmation must be to
// change root's access (ADM-SRV-07). API tokens never pass it.
const rootReauth = 5 * time.Minute

func (s *Server) listRootKeys(w http.ResponseWriter, r *http.Request) error {
	ks, err := s.Settings.RootKeys(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ks})
	return nil
}

func (s *Server) addRootKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Auth.RequireReauth(principal(r), rootReauth); err != nil {
		return err
	}
	ks, err := s.Settings.AddRootKey(r.Context(), client(r), principal(r), in.Key)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ks})
	return nil
}

func (s *Server) removeRootKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Auth.RequireReauth(principal(r), rootReauth); err != nil {
		return err
	}
	ks, err := s.Settings.RemoveRootKey(r.Context(), client(r), principal(r), in.Fingerprint)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": ks})
	return nil
}

func (s *Server) setRootPassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Auth.RequireReauth(principal(r), rootReauth); err != nil {
		return err
	}
	if err := s.Settings.SetRootPassword(r.Context(), client(r), principal(r), in.Password); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
