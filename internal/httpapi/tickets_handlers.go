package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/tickets"
)

// Tickets between customers, resellers and the admin (ADR-0106).

func (s *Server) listTickets(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Tickets.List(r.Context(), principal(r), r.URL.Query().Get("status"), r.URL.Query().Get("scope") == "all")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) createTicket(w http.ResponseWriter, r *http.Request) error {
	var in tickets.CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, t)
	return nil
}

func (s *Server) getTicket(w http.ResponseWriter, r *http.Request) error {
	t, err := s.Tickets.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) replyTicket(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Body string `json:"body"`
		Note bool   `json:"note"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Reply(r.Context(), client(r), principal(r), r.PathValue("id"), in.Body, in.Note)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, t)
	return nil
}

func (s *Server) closeTicket(w http.ResponseWriter, r *http.Request) error {
	t, err := s.Tickets.Close(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) escalateTicket(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Why string `json:"why"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	t, err := s.Tickets.Escalate(r.Context(), client(r), principal(r), r.PathValue("id"), in.Why)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}
