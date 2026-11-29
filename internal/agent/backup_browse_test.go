package agent

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// writeArchive writes a backup file of alice with these entries.
func writeArchive(t *testing.T, dir string, hdrs []*tar.Header) (*Backups, string) {
	t.Helper()
	var buf bytes.Buffer
	zw, _ := zstd.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, h := range hdrs {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
		}
	}
	tw.Close()
	zw.Close()
	b := &Backups{Dir: dir}
	if err := os.MkdirAll(filepath.Join(dir, "alice"), 0o700); err != nil {
		t.Fatal(err)
	}
	name := "alice-20261102T101500Z.tar.zst"
	if err := os.WriteFile(filepath.Join(dir, "alice", name), buf.Bytes(), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	return b, name
}

var browseTree = []*tar.Header{
	{Name: "account.json", Typeflag: tar.TypeReg, Size: 2},
	{Name: "homedir/", Typeflag: tar.TypeDir},
	{Name: "homedir/public_html", Typeflag: tar.TypeDir},
	{Name: "homedir/public_html/index.php", Typeflag: tar.TypeReg, Size: 5},
	{Name: "homedir/public_html/img/logo.png", Typeflag: tar.TypeReg, Size: 7}, // its folder has no entry of its own
	{Name: "homedir/.bashrc", Typeflag: tar.TypeReg, Size: 3},
	{Name: "homedir/link", Typeflag: tar.TypeSymlink, Linkname: "public_html"},
	{Name: "homedir/hard", Typeflag: tar.TypeLink, Linkname: "homedir/public_html/index.php"},
	{Name: "homedir/../escape", Typeflag: tar.TypeReg, Size: 1},
	{Name: "mysql/alice_shop.sql", Typeflag: tar.TypeReg, Size: 4},
	{Name: "manifest.json", Typeflag: tar.TypeReg, Size: 0},
}

func TestBackupList(t *testing.T) {
	b, name := writeArchive(t, t.TempDir(), browseTree)
	l, err := b.List("alice", name, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range l.Entries {
		s := e.Name
		if e.Dir {
			s += "/"
		}
		got = append(got, s)
	}
	if strings.Join(got, " ") != "public_html/ .bashrc hard link" || strings.Join(l.Databases, ",") != "alice_shop" {
		t.Fatalf("home: %v %v", got, l.Databases)
	}
	l, _ = b.List("alice", name, "/public_html/")
	if len(l.Entries) != 2 || l.Entries[0].Name != "img" || !l.Entries[0].Dir || l.Entries[1].Size != 5 {
		t.Errorf("public_html: %+v", l.Entries)
	}
	for _, bad := range []string{"../", "a/../../b", "/etc/.."} {
		if _, err := b.List("alice", name, bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := b.List("bob", name, ""); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("bob lists alice's backup: %v", err)
	}
}

func TestHomeEntriesChosen(t *testing.T) {
	b, name := writeArchive(t, t.TempDir(), browseTree)
	tr, closeArchive, err := b.archive("alice", name)
	if err != nil {
		t.Fatal(err)
	}
	defer closeArchive()
	paths, err := CleanRestorePaths([]string{"/public_html/img/"})
	if err != nil {
		t.Fatal(err)
	}
	keep := func(rel string) bool {
		for _, p := range paths {
			if rel == p || strings.HasPrefix(rel, p+"/") || strings.HasPrefix(p, rel+"/") {
				return true
			}
		}
		return false
	}
	var out bytes.Buffer
	if _, err := homeEntries(tr, &out, keep); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&out)
	var names []string
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	// The folder on the way and the chosen file; not index.php, nor the hard link to it.
	if strings.Join(names, " ") != "public_html/ public_html/img/logo.png" {
		t.Errorf("entries %v", names)
	}
	for _, bad := range [][]string{{}, {"../x"}, {"a/../../b"}, {"x\x00"}} {
		if _, err := CleanRestorePaths(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
