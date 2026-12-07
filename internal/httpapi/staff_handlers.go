package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/staff"
)

// Staff logins (ADM-RSL-07, ADR-0089). Only a full admin reaches these: they
// are in no staff area.

func (s *Server) listStaff(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Staff.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) addStaff(w http.ResponseWriter, r *http.Request) error {
	var in staff.New
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Staff.Add(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, m)
	return nil
}

func (s *Server) updateStaff(w http.ResponseWriter, r *http.Request) error {
	var in staff.Change
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Staff.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (s *Server) deleteStaff(w http.ResponseWriter, r *http.Request) error {
	if err := s.Staff.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
