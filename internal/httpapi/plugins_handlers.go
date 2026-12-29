package httpapi

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"net/http"

	"github.com/siyamex/XCP/integrations"
	"github.com/siyamex/XCP/internal/plugins"
	"github.com/siyamex/XCP/internal/store"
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
	return writeInstalled(w, res, err)
}

func (s *Server) pluginCatalog(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Plugins.Catalog(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) installCatalogPlugin(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Plugins.InstallFromCatalog(r.Context(), client(r), principal(r), r.PathValue("id"))
	return writeInstalled(w, res, err)
}

func writeInstalled(w http.ResponseWriter, res *plugins.InstallResult, err error) error {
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

// downloadIntegration sends the module for a billing system as a zip, laid out as it is copied there (ADR-0246).
func (s *Server) downloadIntegration(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if id != "whmcs" && id != "fossbilling" {
		return store.ErrNotFound
	}
	sub, err := fs.Sub(integrations.FS, id)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	if err := zw.AddFS(sub); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="xcp-`+id+`.zip"`)
	_, _ = w.Write(b.Bytes())
	return nil
}
