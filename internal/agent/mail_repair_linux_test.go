//go:build linux

package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRepairMailPermissions(t *testing.T) {
	home := t.TempDir()
	mailDir := filepath.Join(home, "alice", "mail", "alice.example", "info")
	for _, d := range []string{"cur", "new", "tmp", ".Sent/cur"} {
		if err := os.MkdirAll(filepath.Join(mailDir, d), 0o755); err != nil { //nolint:gosec // a wrong mode on purpose
			t.Fatal(err)
		}
	}
	files := []string{"cur/1:2,S", "new/2", ".Sent/cur/3:2,S", "dovecot-uidlist"}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(mailDir, f), []byte("x"), 0o666); err != nil { //nolint:gosec // a wrong mode on purpose
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(mailDir, "cur/1:2,S"), 0o644); err != nil { //nolint:gosec // a wrong mode on purpose
		t.Fatal(err)
	}
	// A link to a file outside the mail folder must not be followed or changed.
	outside := filepath.Join(home, "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o640); err != nil { //nolint:gosec // the mode is checked below
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(mailDir, "cur", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(mailDir, "homelink")); err != nil {
		t.Fatal(err)
	}
	m := &Mail{HomesRoot: home, Postfix: os.Args[0]}
	uid := os.Getuid()
	if uid == 0 {
		uid = 12345 // as root it would really chown
	}
	res, err := m.RepairPermissions(context.Background(), "alice", uid)
	if uid != os.Getuid() {
		t.Skip("running as root: owners are not checked here")
	}
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 2 {
		t.Errorf("links skipped: %+v", res)
	}
	// 1 mail folder + domain + mailbox + 4 maildir folders (cur, new, tmp, .Sent, .Sent/cur)... counted by what exists:
	wantDirs, wantFiles := 0, len(files)
	_ = filepath.WalkDir(filepath.Join(home, "alice", "mail"), func(_ string, d os.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			wantDirs++
		}
		return nil
	})
	if res.Checked != int64(wantDirs+wantFiles) || res.Fixed == 0 {
		t.Errorf("checked %d fixed %d, want checked %d", res.Checked, res.Fixed, wantDirs+wantFiles)
	}
	check := func(p string, want os.FileMode) {
		t.Helper()
		st, err := os.Lstat(p)
		if err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, st.Mode().Perm(), err, want)
		}
	}
	for _, d := range []string{"", "cur", ".Sent", ".Sent/cur"} {
		check(filepath.Join(mailDir, d), 0o700)
	}
	for _, f := range files {
		check(filepath.Join(mailDir, f), 0o600)
	}
	check(outside, 0o640) // what the link pointed to is untouched
	// A second run has nothing to change.
	again, err := m.RepairPermissions(context.Background(), "alice", uid)
	if err != nil || again.Fixed != 0 || again.Checked != res.Checked {
		t.Errorf("second run: %+v %v", again, err)
	}
	// An account with no mail yet, and bad input.
	if r, err := m.RepairPermissions(context.Background(), "bob", uid); err != nil || r.Checked != 0 {
		t.Errorf("no mail: %+v %v", r, err)
	}
	for _, name := range []string{"", "../alice", "A b"} {
		if _, err := m.RepairPermissions(context.Background(), name, uid); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if _, err := m.RepairPermissions(context.Background(), "alice", 0); err == nil {
		t.Error("accepted uid 0")
	}
}
