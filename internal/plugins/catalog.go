package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io/fs"
	"path"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/marketplace"
)

// CatalogItem is a plugin that comes with the panel, and what of it is installed.
type CatalogItem struct {
	Manifest
	Installed string `json:"installed"` // the installed version, or empty
	Enabled   bool   `json:"enabled"`
	Update    bool   `json:"update"` // the catalog has a newer version
}

// Catalog lists the plugins that come with the panel (ADR-0246). They are part of the release, so nothing is fetched.
func (s *Service) Catalog(ctx context.Context, p *auth.Principal) ([]CatalogItem, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	have, err := s.db.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	dirs, err := fs.ReadDir(marketplace.Plugins, "plugins")
	if err != nil {
		return nil, err
	}
	out := []CatalogItem{}
	for _, d := range dirs {
		raw, err := fs.ReadFile(marketplace.Plugins, path.Join("plugins", d.Name(), ManifestName))
		if err != nil {
			return nil, err
		}
		var it CatalogItem
		if err := json.Unmarshal(raw, &it.Manifest); err != nil {
			return nil, err
		}
		for _, x := range have {
			if x.ID == it.ID {
				it.Installed, it.Enabled, it.Update = x.Version, x.Enabled, CompareVersions(it.Version, x.Version) > 0
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// InstallFromCatalog installs or updates a plugin that comes with the panel, through the same checks as an uploaded bundle.
func (s *Service) InstallFromCatalog(ctx context.Context, c auth.Client, p *auth.Principal, id string) (*InstallResult, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if !idRe.MatchString(id) {
		return nil, store.ErrNotFound
	}
	sub, err := fs.Sub(marketplace.Plugins, path.Join("plugins", id))
	if err != nil {
		return nil, err
	}
	if _, err := fs.Stat(sub, ManifestName); err != nil {
		return nil, store.ErrNotFound
	}
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	if err := tw.AddFS(sub); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return s.Install(ctx, c, p, &b)
}
