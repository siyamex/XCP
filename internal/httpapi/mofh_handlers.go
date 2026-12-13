package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/mofh"
)

// The MyOwnFreeHost connection and the accounts made through it (ADR-0104).

func (s *Server) getMofh(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Mofh.Get(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (s *Server) putMofh(w http.ResponseWriter, r *http.Request) error {
	var in mofh.ConnectionInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	c, err := s.Mofh.Save(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (s *Server) deleteMofh(w http.ResponseWriter, r *http.Request) error {
	if err := s.Mofh.Delete(r.Context(), client(r), principal(r)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) testMofh(w http.ResponseWriter, r *http.Request) error {
	var in mofh.ConnectionInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Mofh.Test(r.Context(), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) mofhPackages(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Mofh.Packages(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) listMofhAccounts(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Mofh.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) createMofhAccount(w http.ResponseWriter, r *http.Request) error {
	var in mofh.CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Mofh.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, a)
	return nil
}

func (s *Server) suspendMofhAccount(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Mofh.Suspend(r.Context(), client(r), principal(r), r.PathValue("id"), in.Reason)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, a)
	return nil
}

func (s *Server) unsuspendMofhAccount(w http.ResponseWriter, r *http.Request) error {
	a, err := s.Mofh.Unsuspend(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, a)
	return nil
}

func (s *Server) removeMofhAccount(w http.ResponseWriter, r *http.Request) error {
	if err := s.Mofh.Remove(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) mofhAccountPassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Mofh.ChangePassword(r.Context(), client(r), principal(r), r.PathValue("id"), in.Password); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) mofhAccountPlan(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Plan string `json:"plan"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	a, err := s.Mofh.ChangePlan(r.Context(), client(r), principal(r), r.PathValue("id"), in.Plan)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, a)
	return nil
}

func (s *Server) mofhDomainCheck(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Domain string `json:"domain"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ok, raw, err := s.Mofh.DomainCheck(r.Context(), principal(r), in.Domain)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": ok, "answer": raw})
	return nil
}
