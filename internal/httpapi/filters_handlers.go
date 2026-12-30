package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/mail"
)

// getFilters returns a mailbox's own filters (USR-MAIL-07).
func (s *Server) getFilters(w http.ResponseWriter, r *http.Request) error {
	f, err := s.Mail.Filters(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, f)
	return nil
}

func (s *Server) putFilters(w http.ResponseWriter, r *http.Request) error {
	var in mail.Filters
	if err := decodeJSONLimit(w, r, &in, 128<<10); err != nil {
		return err
	}
	f, err := s.Mail.SetFilters(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, f)
	return nil
}

func (s *Server) getAccountFilters(w http.ResponseWriter, r *http.Request) error {
	f, err := s.Mail.AccountFilters(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, f)
	return nil
}

func (s *Server) putAccountFilters(w http.ResponseWriter, r *http.Request) error {
	var in mail.Filters
	if err := decodeJSONLimit(w, r, &in, 128<<10); err != nil {
		return err
	}
	f, err := s.Mail.SetAccountFilters(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, f)
	return nil
}
