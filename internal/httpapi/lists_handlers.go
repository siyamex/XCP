package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/lists"
)

// Mailing lists of an account (USR-MAIL-14, ADR-0117).

func (s *Server) getLists(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Lists.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) createList(w http.ResponseWriter, r *http.Request) error {
	var in lists.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	l, err := s.Lists.Create(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, l)
	return nil
}

func (s *Server) updateList(w http.ResponseWriter, r *http.Request) error {
	var in lists.Patch
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	l, err := s.Lists.Update(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("list"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) deleteList(w http.ResponseWriter, r *http.Request) error {
	if err := s.Lists.Delete(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("list")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) error {
	m, err := s.Lists.Members(r.Context(), principal(r), r.PathValue("id"), r.PathValue("list"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (s *Server) addListMember(w http.ResponseWriter, r *http.Request) error {
	var in lists.MemberIn
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Lists.AddMember(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("list"), in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) removeListMember(w http.ResponseWriter, r *http.Request) error {
	if err := s.Lists.RemoveMember(r.Context(), client(r), principal(r), r.PathValue("id"), r.PathValue("list"), r.URL.Query().Get("email")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
