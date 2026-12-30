package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/appinstall"
)

// The app installer (USR-APP-01, ADR-0060).

func (s *Server) appCatalog(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.Installer.Catalog()})
	return nil
}

func (s *Server) listAppInstalls(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Installer.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) listAllAppInstalls(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Installer.All(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) installFromRecipe(w http.ResponseWriter, r *http.Request) error {
	var in appinstall.InstallInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Installer.Install(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) updateAppInstall(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Backup bool `json:"backup"`
	}
	if r.ContentLength != 0 { // the body is optional: none updates without a backup first
		if err := decodeJSON(w, r, &in); err != nil {
			return err
		}
	}
	jobID, err := s.Installer.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in.Backup)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) cloneAppInstall(w http.ResponseWriter, r *http.Request) error {
	var in appinstall.CloneInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Installer.Clone(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) pushAppInstall(w http.ResponseWriter, r *http.Request) error {
	var in appinstall.PushInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.Installer.Push(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) removeAppInstall(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Installer.Remove(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}
