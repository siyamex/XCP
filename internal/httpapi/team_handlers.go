package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/team"
)

// Sub-users of an account (USR-DASH-07, ADR-0069).

func (s *Server) listTeam(w http.ResponseWriter, r *http.Request) error {
	t, err := s.Team.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, t)
	return nil
}

func (s *Server) addTeamMember(w http.ResponseWriter, r *http.Request) error {
	var in team.NewMember
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Team.Add(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, m)
	return nil
}

func (s *Server) updateTeamMember(w http.ResponseWriter, r *http.Request) error {
	var in team.Change
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Team.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (s *Server) removeTeamMember(w http.ResponseWriter, r *http.Request) error {
	if err := s.Team.Remove(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
