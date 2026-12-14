package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/webdisk"
)

// Web Disk logins of an account (USR-FILE-07, ADR-0110). The WebDAV service itself is mounted at /dav/.

func (s *Server) listWebdisk(w http.ResponseWriter, r *http.Request) error {
	o, err := s.WebDisk.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) createWebdisk(w http.ResponseWriter, r *http.Request) error {
	var in webdisk.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	u, err := s.WebDisk.Create(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, u)
	return nil
}

func (s *Server) updateWebdisk(w http.ResponseWriter, r *http.Request) error {
	var in webdisk.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	u, err := s.WebDisk.Update(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("uid"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, u)
	return nil
}

func (s *Server) deleteWebdisk(w http.ResponseWriter, r *http.Request) error {
	if err := s.WebDisk.Delete(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("uid")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
