package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/importer"
)

// Importing cPanel backups (ADM-MIG-01, 05; ADR-0062).

func (s *Server) importFiles(w http.ResponseWriter, r *http.Request) error {
	files, err := s.Importer.Files(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": files})
	return nil
}

func (s *Server) importInspect(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		File string `json:"file"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Importer.Inspect(r.Context(), principal(r), in.File)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) listImports(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Importer.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) startImport(w http.ResponseWriter, r *http.Request) error {
	var in importer.StartInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Importer.Start(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) getImport(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Importer.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
