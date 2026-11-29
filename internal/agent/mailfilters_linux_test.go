package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/fsx"
)

func TestWritePersonal(t *testing.T) {
	home := t.TempDir()
	root, err := fsx.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	uid, gid := os.Getuid(), os.Getgid()
	box := "mail/example.com/me"
	script := RenderFilters("me@example.com", MailFilters{Raw: "keep;\n"})
	if err := writePersonal(root, box, script, uid, gid); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(home, box, personalScript)
	b, _ := os.ReadFile(p)
	fi, _ := os.Stat(p)
	if string(b) != script || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%q %v", b, fi.Mode())
	}
	if d, _ := os.Stat(filepath.Join(home, "mail")); d.Mode().Perm() != 0o700 {
		t.Errorf("mail folder %v", d.Mode())
	}
	// No filters: our script goes, a script of the user's own stays.
	if err := writePersonal(root, box, "", uid, gid); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("still there: %v", err)
	}
	if err := os.WriteFile(p, []byte("require \"fileinto\";\n"), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	if err := writePersonal(root, box, "", uid, gid); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !strings.HasPrefix(string(b), "require") {
		t.Error("the user's own script was removed")
	}
	// A link in the way is not followed.
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(home, "mail", "linked.example")); err != nil {
		t.Fatal(err)
	}
	if err := writePersonal(root, "mail/linked.example/me", script, uid, gid); err == nil {
		t.Error("wrote through a link")
	}
	if ents, _ := os.ReadDir(other); len(ents) != 0 {
		t.Errorf("something landed behind the link: %v", ents)
	}
}
