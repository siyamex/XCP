package plugins

import (
	"errors"
	"io/fs"
	"regexp"
	"testing"

	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/marketplace"
)

// Every plugin of the catalog installs, is named like its folder, and does nothing its frame would block.
func TestCatalog(t *testing.T) {
	e := newEnv(t)
	items, err := e.svc.Catalog(ctx, e.admin)
	if err != nil || len(items) < 2 {
		t.Fatalf("%d %v", len(items), err)
	}
	if _, err := e.svc.Catalog(ctx, e.res); err == nil {
		t.Error("a reseller sees the catalog")
	}
	for _, it := range items {
		if it.Installed != "" || it.Description == "" || it.Author == "" {
			t.Errorf("%+v", it)
		}
		res, err := e.svc.InstallFromCatalog(ctx, client, e.admin, it.ID) // by its id: fails when the folder has another name
		if err != nil || res.Action != "installed" || res.Plugin.Enabled || res.Plugin.ID != it.ID {
			t.Errorf("%s: %+v %v", it.ID, res, err)
		}
	}
	after, err := e.svc.Catalog(ctx, e.admin)
	if err != nil || after[0].Installed != after[0].Version || after[0].Update {
		t.Errorf("%+v %v", after, err)
	}
	if _, err := e.svc.InstallFromCatalog(ctx, client, e.res, items[0].ID); err == nil {
		t.Error("a reseller installs")
	}
	for _, id := range []string{"nope", "../plugins", ""} {
		if _, err := e.svc.InstallFromCatalog(ctx, client, e.admin, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%q: %v", id, err)
		}
	}
	// The frame's policy blocks inline scripts and other hosts: such a page would look broken.
	blocked := regexp.MustCompile(`(?i)<script(?:\s[^>]*)?>[^<]|<script[^>]+src="?https?:|<link[^>]+href="?https?:|\son(click|load|input|change|submit)=`)
	_ = fs.WalkDir(marketplace.Plugins, "plugins", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(marketplace.Plugins, p)
		if err != nil {
			return err
		}
		if len(p) > 5 && p[len(p)-5:] == ".html" && blocked.Match(b) {
			t.Errorf("%s: scripts must be files of the plugin", p)
		}
		return nil
	})
}
