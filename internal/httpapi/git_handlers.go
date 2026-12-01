package httpapi

import (
	"errors"
	"io"
	"net/http"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/gitdeploy"
)

// Git deployment (USR-APP-06).

func (s *Server) listGitRepos(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Git.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) createGitRepo(w http.ResponseWriter, r *http.Request) error {
	var in gitdeploy.CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Git.Create(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) updateGitRepo(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Branch string `json:"branch"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Git.SetBranch(r.Context(), client(r), principal(r), r.PathValue("id"), in.Branch)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteGitRepo(w http.ResponseWriter, r *http.Request) error {
	if err := s.Git.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) deployGitRepo(w http.ResponseWriter, r *http.Request) error {
	id, err := s.Git.Deploy(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": id})
	return nil
}

func (s *Server) newGitSecret(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Git.NewSecret(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// gitWebhook is the push webhook of GitHub and GitLab: no session, the
// signature or token is the authentication.
func (s *Server) gitWebhook(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, gitdeploy.MaxHookBody+1))
	if err != nil {
		return err
	}
	if len(body) > gitdeploy.MaxHookBody {
		return apperr.NewConflict("too_large", "the payload is too large")
	}
	out, err := s.Git.Webhook(r.Context(), client(r), r.PathValue("id"), r.Header.Get, body)
	if errors.Is(err, apperr.ErrForbidden) {
		return apperr.ErrForbidden
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"result": out})
	return nil
}
