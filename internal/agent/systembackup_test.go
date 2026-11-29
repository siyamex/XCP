package agent

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestCreateSystem(t *testing.T) {
	root := t.TempDir()
	etc := filepath.Join(root, "etc", "xcp")
	if err := os.MkdirAll(filepath.Join(etc, "ssl"), 0o700); err != nil {
		t.Fatal(err)
	}
	for p, c := range map[string]string{"xcp.toml": "listen = 1", "ssl/panel.key": "KEY"} {
		if err := os.WriteFile(filepath.Join(etc, p), []byte(c), 0o600); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
	}
	_ = os.Symlink("/etc/shadow", filepath.Join(etc, "link")) // kept as a link, never followed
	snap := filepath.Join(root, "snap.db")
	if err := os.WriteFile(snap, []byte("SQLite format 3"), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	b := &Backups{Dir: filepath.Join(root, "backups"), Version: "dev", Now: func() time.Time { return time.Date(2026, 11, 29, 3, 0, 0, 0, time.UTC) }}
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := b.CreateSystem(t.Context(), snap, []string{etc, filepath.Join(root, "missing", "*"), b.Dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.File != "xcp-20261129T030000Z.tar.zst" || res.Files != 3 || res.Size == 0 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(snap); !errors.Is(err, os.ErrNotExist) {
		t.Error("the snapshot was not removed")
	}
	f, err := os.Open(filepath.Join(b.Dir, "xcp", res.File))
	if err != nil {
		t.Fatal(err)
	}
	zr, _ := zstd.NewReader(f)
	tr := tar.NewReader(zr)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if strings.HasSuffix(h.Name, "/link") && (h.Typeflag != tar.TypeSymlink || h.Linkname != "/etc/shadow") {
			t.Errorf("the link: %+v", h)
		}
		if h.Name == "manifest.json" {
			m, _ := io.ReadAll(tr)
			if !strings.Contains(string(m), `"kind": "system"`) || !strings.Contains(string(m), `"panel/xcp.db"`) {
				t.Errorf("manifest:\n%s", m)
			}
		}
	}
	if names[0] != "panel/xcp.db" || !slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "etc/xcp/ssl/panel.key") }) ||
		slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "backups/") }) {
		t.Errorf("entries %v", names)
	}
	zr.Close()
	f.Close()
	// Readable and removable like an account's backups.
	if _, size, err := b.Read(SystemBackupUser, res.File, 0, 10); err != nil || size != res.Size {
		t.Errorf("read: %d %v", size, err)
	}
	if err := CheckBackupFile(SystemBackupUser, res.File); err != nil {
		t.Error(err)
	}
	if ok, err := b.Delete(SystemBackupUser, res.File); !ok || err != nil {
		t.Errorf("delete: %v %v", ok, err)
	}
	if _, err := b.CreateSystem(t.Context(), filepath.Join(root, "no-snapshot.db"), nil); err == nil {
		t.Error("a backup without the database")
	}
}
