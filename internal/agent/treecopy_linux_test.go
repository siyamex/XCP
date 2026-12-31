//go:build linux

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// treeUID is who gets the copies: the user running the test, or an ordinary user when that is root, whom Copy refuses.
func treeUID() int {
	if uid := os.Getuid(); uid != 0 {
		return uid
	}
	return 1000
}

func TestTreeCopyCopiesAFolderBetweenHomes(t *testing.T) {
	root := t.TempDir()
	write := func(p, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	a, b := filepath.Join(root, "alice"), filepath.Join(root, "bob")
	write(filepath.Join(a, "domains/shop.example/index.php"), "<?php echo 1;", 0o644)
	write(filepath.Join(a, "domains/shop.example/app/run.sh"), "#!/bin/sh", 0o750)
	write(filepath.Join(a, "domains/shop.example/.htaccess"), "x", 0o600)
	write(filepath.Join(a, "domains/other.example/secret.txt"), "not this one", 0o644)
	write(filepath.Join(a, ".ssh/authorized_keys"), "key", 0o600)
	if err := os.Symlink("/etc/passwd", filepath.Join(a, "domains/shop.example/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(a, "domains/shop.example/empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(b, "public_html/index.html"), "starter", 0o644)
	write(filepath.Join(b, "public_html/keep.txt"), "kept", 0o644)
	write(filepath.Join(a, "domains/shop.example/index.html"), "from the shop", 0o644)

	c := &TreeCopier{HomesRoot: root}
	res, err := c.Copy(context.Background(), "alice", "bob", treeUID(), "domains/shop.example", "public_html")
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 4 || res.Skipped != 1 || res.Dirs != 3 {
		t.Errorf("result: %+v", res)
	}
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(root, p)); return string(b) }
	if read("bob/public_html/index.php") != "<?php echo 1;" || read("bob/public_html/app/run.sh") != "#!/bin/sh" || read("bob/public_html/.htaccess") != "x" {
		t.Error("files were not copied")
	}
	if read("bob/public_html/index.html") != "from the shop" || read("bob/public_html/keep.txt") != "kept" {
		t.Error("a file of the same name is replaced and the others stay")
	}
	if _, err := os.Lstat(filepath.Join(b, "public_html/link")); err == nil {
		t.Error("a link was copied")
	}
	if _, err := os.Stat(filepath.Join(b, "public_html/empty")); err != nil {
		t.Error("an empty folder was not copied")
	}
	if fi, _ := os.Stat(filepath.Join(b, "public_html/app/run.sh")); fi.Mode().Perm() != 0o750 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	for _, p := range []string{"bob/other.example", "bob/.ssh", "bob/public_html/secret.txt"} {
		if _, err := os.Stat(filepath.Join(root, p)); err == nil {
			t.Errorf("%s came along", p)
		}
	}
	if read("alice/domains/shop.example/index.php") == "" {
		t.Error("the original was touched")
	}
	// Nothing to copy is not an error.
	if res, err := c.Copy(context.Background(), "alice", "bob", treeUID(), "domains/none.example", "public_html/x"); err != nil || res.Files != 0 {
		t.Errorf("a missing folder: %+v %v", res, err)
	}
}

func TestTreeCopyRefusesWhatIsNotAHomeFolder(t *testing.T) {
	root := t.TempDir()
	for _, u := range []string{"alice", "bob"} {
		if err := os.MkdirAll(filepath.Join(root, u, "mail/d.example"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &TreeCopier{HomesRoot: root}
	uid := treeUID()
	for name, args := range map[string][5]string{
		"a root":            {"alice", "bob", "", ".", "public_html"},
		"hidden":            {"alice", "bob", "", ".ssh", "public_html"},
		"up":                {"alice", "bob", "", "../bob", "public_html"},
		"hidden target":     {"alice", "bob", "", "domains/x", ".ssh"},
		"whole mail":        {"alice", "bob", "", "mail", "mail"},
		"mail to a docroot": {"alice", "bob", "", "mail/d.example", "public_html"},
		"a docroot to mail": {"alice", "bob", "", "domains/x", "mail/d.example"},
		"same folder":       {"alice", "alice", "", "domains/x", "domains/x"},
		"into itself":       {"alice", "alice", "", "public_html", "public_html/copy"},
		"around itself":     {"alice", "alice", "", "public_html/blog", "public_html"},
		"own mail":          {"alice", "alice", "", "mail/d.example", "domains/x"},
		"bad name":          {"alice", "../bob", "", "domains/x", "public_html"},
	} {
		if _, err := c.Copy(context.Background(), args[0], args[1], uid, args[3], args[4]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := c.Copy(context.Background(), "alice", "bob", 0, "domains/x", "public_html"); err == nil {
		t.Error("no user id was accepted")
	}
	// One mailbox domain's folder, to the same place.
	if err := os.WriteFile(filepath.Join(root, "alice/mail/d.example/m"), []byte("mail"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := c.Copy(context.Background(), "alice", "bob", uid, "mail/d.example", "mail/d.example"); err != nil || res.Files != 1 {
		t.Errorf("the mail folder: %+v %v", res, err)
	}
	// Within one home (an app's clone): into an empty folder only.
	if err := os.MkdirAll(filepath.Join(root, "alice/public_html/wp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alice/public_html/wp/index.php"), []byte("<?php"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "alice/domains/copy.example"), 0o750); err != nil { // a document root the panel made
		t.Fatal(err)
	}
	if res, err := c.Copy(context.Background(), "alice", "alice", uid, "public_html/wp", "domains/copy.example"); err != nil || res.Files != 1 {
		t.Errorf("a clone: %+v %v", res, err)
	}
	if fi, err := os.Stat(filepath.Join(root, "alice/domains/copy.example")); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("the document root's mode changed: %v %v", fi.Mode(), err)
	}
	if _, err := c.Copy(context.Background(), "alice", "alice", uid, "public_html/wp", "domains/copy.example"); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("a clone into a folder with files: %v", err)
	}
	// Back over the original (ADR-0251): changed files come along, settings and what only the original has stay.
	for f, s := range map[string]string{"domains/copy.example/index.php": "new", "domains/copy.example/wp-config.php": "copy", "public_html/wp/wp-config.php": "live", "public_html/wp/upload.jpg": "live"} {
		if err := os.WriteFile(filepath.Join(root, "alice", f), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := c.Overwrite(context.Background(), "alice", uid, "domains/copy.example", "public_html/wp", []string{"wp-config.php"}); err != nil || res.Files != 1 || res.Skipped != 1 {
		t.Errorf("overwrite: %+v %v", res, err)
	}
	for f, want := range map[string]string{"index.php": "new", "wp-config.php": "live", "upload.jpg": "live"} {
		if b, err := os.ReadFile(filepath.Join(root, "alice/public_html/wp", f)); err != nil || string(b) != want {
			t.Errorf("%s after overwrite: %q %v", f, b, err)
		}
	}
	// A cancelled context stops it.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Copy(ctx, "alice", "bob", uid, "mail/d.example", "mail/d.example"); err == nil || !strings.Contains(err.Error(), "cancel") {
		t.Errorf("a cancelled copy: %v", err)
	}
}

func TestTreeRemoveDeletesOnlyTheFolder(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "alice")
	for _, p := range []string{"domains/a.example/x/y", "domains/b.example", ".ssh"} {
		if err := os.MkdirAll(filepath.Join(home, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "domains/a.example/x/y/f"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "domains/a.example/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "domains/a.example/dirlink")); err != nil {
		t.Fatal(err)
	}
	c := &TreeCopier{HomesRoot: root}
	n, err := c.Remove(context.Background(), "alice", "domains/a.example")
	if err != nil || n < 5 {
		t.Fatalf("removed %d: %v", n, err)
	}
	for p, want := range map[string]bool{"domains/a.example": false, "domains/b.example": true, ".ssh": true} {
		if _, err := os.Lstat(filepath.Join(home, p)); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", p, err == nil, want)
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "keep" {
		t.Error("a link was followed")
	}
	for _, rel := range []string{".", ".ssh", "mail", "../x"} {
		if _, err := c.Remove(context.Background(), "alice", rel); err == nil {
			t.Errorf("removing %q was accepted", rel)
		}
	}
	if n, err := c.Remove(context.Background(), "alice", "domains/gone"); err != nil || n != 0 {
		t.Errorf("a missing folder: %d %v", n, err)
	}
}
