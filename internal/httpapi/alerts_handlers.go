package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/alerts"
)

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Alerts.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) checkAlerts(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Alerts.CheckNow(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}

func (s *Server) getAlertSettings(w http.ResponseWriter, r *http.Request) error {
	set, err := s.Alerts.GetSettings(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, set)
	return nil
}

func (s *Server) putAlertSettings(w http.ResponseWriter, r *http.Request) error {
	var in alerts.Settings
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	set, err := s.Alerts.SaveSettings(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, set)
	return nil
}

func (s *Server) listAlertContacts(w http.ResponseWriter, r *http.Request) error {
	cs, err := s.Alerts.Contacts(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": cs})
	return nil
}

func (s *Server) saveAlertContact(w http.ResponseWriter, r *http.Request) error {
	var in alerts.ContactInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	id := r.PathValue("id")
	c, err := s.Alerts.SaveContact(r.Context(), client(r), principal(r), id, in)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, c)
	return nil
}

func (s *Server) deleteAlertContact(w http.ResponseWriter, r *http.Request) error {
	if err := s.Alerts.DeleteContact(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) testAlertContact(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Alerts.TestContact(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}
