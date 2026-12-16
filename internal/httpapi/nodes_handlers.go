package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/nodes"
)

// Nodes (multi-node, stage 1, ADR-0119). Admin only, under /server.

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Nodes.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) createNode(w http.ResponseWriter, r *http.Request) error {
	var in nodes.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	n, b, err := s.Nodes.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"node": n, "bundle": b})
	return nil
}

func (s *Server) updateNode(w http.ResponseWriter, r *http.Request) error {
	var in nodes.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	n, err := s.Nodes.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, n)
	return nil
}

func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) error {
	if err := s.Nodes.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) reissueNode(w http.ResponseWriter, r *http.Request) error {
	b, err := s.Nodes.Reissue(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, b)
	return nil
}

func (s *Server) checkNode(w http.ResponseWriter, r *http.Request) error {
	n, err := s.Nodes.CheckOne(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, n)
	return nil
}

func (s *Server) syncNodeConfig(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Settings.SyncNodes(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": res})
	return nil
}
