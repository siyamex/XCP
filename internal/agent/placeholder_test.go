package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemovePlaceholdersThreeDeep(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "domains", "a.example", "public_html")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	page := "<!doctype html>\n<p><b>a.example</b> is hosted with XCP. Upload your website.</p>\n"
	for _, p := range []string{filepath.Join(dir, "index.html"), filepath.Join(home, "public_html", "index.html")} {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(page), 0o644) //nolint:forbidigo // fixture
	}
	_ = os.WriteFile(filepath.Join(dir, "index.php"), []byte("<?php"), 0o644) //nolint:forbidigo // fixture
	removePlaceholders(home)
	for _, p := range []string{filepath.Join(dir, "index.html"), filepath.Join(home, "public_html", "index.html")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s stays", p)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "index.php")); err != nil {
		t.Error("the site's own file went")
	}
}
