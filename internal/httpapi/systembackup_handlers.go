package httpapi

import (
	"net/http"
	"strconv"
	"time"
)

// systemDownloadReauth: a system backup holds the panel's secrets, so its
// download needs the admin's password confirmed recently.
const systemDownloadReauth = 5 * time.Minute

func (s *Server) listSystemBackups(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Backups.SystemBackups(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) createSystemBackup(w http.ResponseWriter, r *http.Request) error {
	b, err := s.Backups.CreateSystem(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, b)
	return nil
}

func (s *Server) deleteSystemBackup(w http.ResponseWriter, r *http.Request) error {
	if err := s.Backups.DeleteSystem(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) downloadSystemBackup(w http.ResponseWriter, r *http.Request) error {
	if err := s.Auth.RequireReauth(principal(r), systemDownloadReauth); err != nil {
		return err
	}
	start := func(name string, size int64) {
		w.Header().Set("Content-Type", "application/zstd")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Cache-Control", "no-store")
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.WriteHeader(http.StatusOK)
	}
	return s.Backups.DownloadSystem(r.Context(), client(r), principal(r), r.PathValue("id"), start, w)
}

func (s *Server) backupReport(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.Backups.Report(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}
