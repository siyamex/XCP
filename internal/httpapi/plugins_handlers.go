package httpapi

import (
	"io"
	"net/http"

	"github.com/siyamex/XCP/internal/plugins"
)

// Plugins (ADM-DEV-03, ADR-0115). The admin manages them under /server; everyone's menu and the address of a page are under /me.

func (s *Server) listPlugins(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Plugins.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) installPlugin(w http.ResponseWriter, r *http.Request) error {
	body := http.MaxBytesReader(w, r.Body, plugins.MaxArchive+1)
	res, err := s.Plugins.Install(r.Context(), client(r), principal(r), io.Reader(body))
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if res.Action == "updated" {
		status = http.StatusOK
	}
	writeJSON(w, status, res)
	return nil
}

func (s *Server) setPluginEnabled(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	p, err := s.Plugins.SetEnabled(r.Context(), client(r), principal(r), r.PathValue("id"), in.Enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

func (s *Server) uninstallPlugin(w http.ResponseWriter, r *http.Request) error {
	if err := s.Plugins.Uninstall(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) myPlugins(w http.ResponseWriter, r *http.Request) error {
	m, err := s.Plugins.Menu(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": m})
	return nil
}

func (s *Server) openPlugin(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Index int `json:"index"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	u, err := s.Plugins.Open(r.Context(), principal(r), r.PathValue("id"), in.Index)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
	return nil
}
