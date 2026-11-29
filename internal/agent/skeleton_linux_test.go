package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/skel"
)

func TestUnpackSkeleton(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name, body string
		mode       int64
	}{{"public_html/index.html", "<h1>welcome</h1>", 0o600}, {"bin/hello", "#!/bin/sh\necho hi\n", 0o700}, {"public_html/css/site.css", "body{}", 0o644}} {
		_ = tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(f.body))
	}
	tw.Close()
	gz.Close()
	packed, _, err := skel.Normalize(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "public_html"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "public_html", "index.html"), []byte("placeholder"), 0o644); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	// A symlink where the skeleton wants a folder is not followed.
	if err := os.Symlink("/etc", filepath.Join(home, "bin")); err != nil {
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := unpackSkeleton(root, packed, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("unpacked through a symlink")
	}
	if err := os.Remove(filepath.Join(home, "bin")); err != nil {
		t.Fatal(err)
	}
	if err := unpackSkeleton(root, packed, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "public_html", "index.html")); string(b) != "<h1>welcome</h1>" {
		t.Errorf("index.html: %q", b)
	}
	for p, want := range map[string]os.FileMode{"public_html": 0o750, "public_html/index.html": 0o644, "public_html/css": 0o755, "bin/hello": 0o755} {
		fi, err := os.Lstat(filepath.Join(home, p))
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, fi.Mode(), err, want)
		}
	}
	if err := unpackSkeleton(root, []byte("not a skeleton"), os.Getuid(), os.Getgid()); err == nil {
		t.Error("a bad skeleton was unpacked")
	}
}
