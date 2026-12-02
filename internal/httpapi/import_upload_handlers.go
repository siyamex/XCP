package httpapi

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/importer"
)

// Getting backups into the import folder (ADM-MIG-06).

func (s *Server) startImportUpload(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Importer.StartUpload(principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "chunk_max": importer.ChunkMax})
	return nil
}

func (s *Server) writeImportUpload(w http.ResponseWriter, r *http.Request) error {
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		return apperr.NewConflict("bad_offset", "give the offset of the chunk")
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, importer.ChunkMax))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return apperr.NewConflict("chunk_too_big", "a chunk is at most 8 MB")
	}
	if err != nil {
		return err
	}
	size, err := s.Importer.WriteUpload(r.Context(), principal(r), r.PathValue("id"), offset, data)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int64{"size": size})
	return nil
}

func (s *Server) finishImportUpload(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	size, err := s.Importer.FinishUpload(r.Context(), client(r), principal(r), r.PathValue("id"), in.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": in.Name, "size": size})
	return nil
}

func (s *Server) abortImportUpload(w http.ResponseWriter, r *http.Request) error {
	if err := s.Importer.AbortUpload(r.Context(), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) fetchImport(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Importer.Fetch(r.Context(), client(r), principal(r), in.URL, in.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) deleteImportFile(w http.ResponseWriter, r *http.Request) error {
	if err := s.Importer.DeleteFile(r.Context(), client(r), principal(r), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
