package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/announcements"
)

func (s *Server) listAnnouncements(w http.ResponseWriter, r *http.Request) error {
	as, err := s.Announcements.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": as})
	return nil
}

func (s *Server) saveAnnouncement(w http.ResponseWriter, r *http.Request) error {
	var in announcements.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	id := r.PathValue("id")
	a, err := s.Announcements.Save(r.Context(), client(r), principal(r), id, in)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, a)
	return nil
}

func (s *Server) deleteAnnouncement(w http.ResponseWriter, r *http.Request) error {
	if err := s.Announcements.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) myAnnouncements(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Announcements.Current(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) dismissAnnouncement(w http.ResponseWriter, r *http.Request) error {
	if err := s.Announcements.Dismiss(r.Context(), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
