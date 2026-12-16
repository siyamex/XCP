//go:build linux

package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/execx"
)

// A hostile archive must not write outside the folder, whatever it names: the flags the agent gives tar are the whole defence besides running as the
// account, so they are tested here with the real tar.
func TestHostileArchiveStaysInTheFolder(t *testing.T) {
	if _, err := os.Stat(TarPath); err != nil {
		t.Skip("no tar")
	}
	root := t.TempDir()
	dest, outside := filepath.Join(root, "site"), filepath.Join(root, "outside")
	for _, d := range []string{dest, outside} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(h tar.Header, body string) {
		h.Size = int64(len(body))
		if h.Mode == 0 {
			h.Mode = 0o4777 // a setuid file must not keep its bit
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	add(tar.Header{Name: "app/ok.txt", Typeflag: tar.TypeReg}, "fine")
	add(tar.Header{Name: "app/../../outside/dotdot.txt", Typeflag: tar.TypeReg}, "bad")
	add(tar.Header{Name: outside + "/absolute.txt", Typeflag: tar.TypeReg}, "bad")
	add(tar.Header{Name: "app/link", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777}, "")
	add(tar.Header{Name: "app/link/through.txt", Typeflag: tar.TypeReg}, "bad")
	add(tar.Header{Name: "app/hard", Typeflag: tar.TypeLink, Linkname: "/etc/passwd", Mode: 0o644}, "")
	if err := tw.Close(); err != nil || gz.Close() != nil {
		t.Fatal("building the archive")
	}
	run, err := execx.NewRunner(TarPath)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := run.Run(context.Background(), execx.Cmd{Path: TarPath, Args: []string{"--extract", "--gzip", "--file=-", "--no-same-owner", "--no-same-permissions", "--strip-components=1"}, Dir: dest, Stdin: &buf}) // tar exits non-zero for the refused members; what matters is what exists
	t.Logf("tar: %s", strings.TrimSpace(string(res.Stderr)))
	if b, err := os.ReadFile(filepath.Join(dest, "ok.txt")); err != nil || string(b) != "fine" {
		t.Fatalf("the good file: %v", err)
	}
	entries, _ := os.ReadDir(outside)
	for _, e := range entries {
		t.Errorf("a member escaped into the folder next to the site: %s", e.Name())
	}
	if _, err := os.Lstat(filepath.Join(root, "dotdot.txt")); err == nil {
		t.Error("a .. member was written")
	}
	if fi, err := os.Stat(filepath.Join(dest, "ok.txt")); err == nil && fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		t.Error("a setuid bit was kept")
	}
	if b, err := os.ReadFile(filepath.Join(dest, "hard")); err == nil && strings.Contains(string(b), "root:") {
		t.Error("a hard link to /etc/passwd was made")
	}
}
