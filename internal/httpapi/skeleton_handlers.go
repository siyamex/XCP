package httpapi

import (
	"net/http"
)

// getSkeleton shows what the caller's new accounts start with (ADM-ACC-15).
func (s *Server) getSkeleton(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Skeletons.Get(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// putSkeleton replaces it with an archive (base64, like branding images).
func (s *Server) putSkeleton(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Data []byte `json:"data"`
	}
	if err := decodeJSONLimit(w, r, &in, 5<<20); err != nil {
		return err
	}
	v, err := s.Skeletons.Put(r.Context(), client(r), principal(r), in.Data)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteSkeleton(w http.ResponseWriter, r *http.Request) error {
	if err := s.Skeletons.Delete(r.Context(), client(r), principal(r)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
