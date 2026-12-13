package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/webhooks"
)

// Webhooks of a reseller's or the admin's accounts (RSL-DEV-02, ADR-0105).

func (s *Server) listWebhooks(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Webhooks.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "events": webhooks.Events, "max": webhooks.MaxHooks})
	return nil
}

func (s *Server) createWebhook(w http.ResponseWriter, r *http.Request) error {
	var in webhooks.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	h, err := s.Webhooks.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, h)
	return nil
}

func (s *Server) updateWebhook(w http.ResponseWriter, r *http.Request) error {
	var in webhooks.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	h, err := s.Webhooks.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, h)
	return nil
}

func (s *Server) deleteWebhook(w http.ResponseWriter, r *http.Request) error {
	if err := s.Webhooks.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) testWebhook(w http.ResponseWriter, r *http.Request) error {
	d, err := s.Webhooks.Test(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

func (s *Server) webhookDeliveries(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Webhooks.Deliveries(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
