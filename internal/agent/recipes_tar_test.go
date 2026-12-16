//go:build linux

package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io"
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

// extract runs the agent's tar over a plain tar stream (the form zip and bzip2 archives are handed to it in) and returns what it said.
func extract(t *testing.T, dest string, in io.Reader) string {
	t.Helper()
	run, err := execx.NewRunner(TarPath)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := run.Run(context.Background(), execx.Cmd{Path: TarPath, Args: []string{"--extract", "--file=-", "--no-same-owner", "--no-same-permissions", "--strip-components=1"}, Dir: dest, Stdin: in})
	return string(res.Stderr)
}

func writeZip(t *testing.T, build func(w *zip.Writer)) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	build(zw)
	if err := zw.Close(); err != nil || f.Close() != nil {
		t.Fatal("writing the zip")
	}
	return p
}

func TestZipIsUnpackedByTheSameTar(t *testing.T) {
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
	file := func(w *zip.Writer, name, body string, mode os.FileMode) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		fw, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write([]byte(body))
	}
	p := writeZip(t, func(w *zip.Writer) {
		_, _ = w.Create("app/")
		_, _ = w.Create("app/sub/")
		file(w, "app/index.php", "<?php echo 1;", 0o666|os.ModeSetuid) // world-writable and setuid in the zip: neither may survive
		file(w, "app/sub/run.sh", "#!/bin/sh", 0o755)
		file(w, "app/../../outside/dotdot.txt", "bad", 0o644)
		file(w, "/abs-"+outside+"/x.txt", "bad", 0o644)
	})
	f, gunzip, err := plainTar(p, kindZip)
	if err != nil || gunzip {
		t.Fatal(err)
	}
	defer f.Close()
	msg := extract(t, dest, f)
	t.Logf("tar: %s", strings.TrimSpace(msg))
	fi, err := os.Stat(filepath.Join(dest, "index.php"))
	if err != nil || fi.Mode()&0o022 != 0 || fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		t.Fatalf("index.php: %v %v", fi, err)
	}
	if fi, err := os.Stat(filepath.Join(dest, "sub", "run.sh")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("run.sh: %v %v", fi, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("a member escaped: %v", entries)
	}
	if _, err := os.Lstat(filepath.Join(root, "dotdot.txt")); err == nil {
		t.Error("a .. member was written")
	}
}

func TestZipRefusesLinksAndBombs(t *testing.T) {
	link := writeZip(t, func(w *zip.Writer) {
		h := &zip.FileHeader{Name: "app/link"}
		h.SetMode(os.ModeSymlink | 0o777)
		fw, _ := w.CreateHeader(h)
		_, _ = fw.Write([]byte("/etc"))
	})
	if rc, _, err := plainTar(link, kindZip); err != nil {
		t.Fatal(err)
	} else if _, err := io.Copy(io.Discard, rc); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a symlink in a zip: %v", err)
	}
	bomb := writeZip(t, func(w *zip.Writer) {
		h := &zip.FileHeader{Name: "app/big", Method: zip.Deflate}
		fw, _ := w.CreateHeader(h)
		zeros := make([]byte, 1<<20)
		for range 2100 { // 2.05 GiB of zeros, a few MB of zip
			_, _ = fw.Write(zeros)
		}
	})
	if rc, _, err := plainTar(bomb, kindZip); err != nil {
		t.Fatal(err)
	} else if _, err := io.Copy(io.Discard, rc); err == nil || !strings.Contains(err.Error(), "unpacks to") {
		t.Fatalf("a zip bomb: %v", err)
	}
	if _, _, err := plainTar(filepath.Join(t.TempDir(), "missing.zip"), kindZip); err == nil {
		t.Fatal("a missing file")
	}
}

func TestBzip2IsUnpacked(t *testing.T) {
	if _, err := os.Stat(TarPath); err != nil {
		t.Skip("no tar")
	}
	f, gunzip, err := plainTar(filepath.Join("testdata", "app.tar.bz2"), kindTarBz2) // made with: tar -cjf app.tar.bz2 app (app/a.txt holds "hi")
	if err != nil || gunzip {
		t.Fatal(err)
	}
	defer f.Close()
	dest := t.TempDir()
	extract(t, dest, f)
	if b, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(b) != "hi" {
		t.Fatalf("%q %v", b, err)
	}
}
