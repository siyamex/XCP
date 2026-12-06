package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseSSHDT(t *testing.T) {
	out := "port 22\npermitrootlogin without-password\npasswordauthentication no\nmaxauthtries 6\n"
	root, pw, ok := ParseSSHDT(out)
	if !ok || root != "prohibit-password" || pw {
		t.Errorf("%q %v %v", root, pw, ok)
	}
	root, pw, ok = ParseSSHDT("permitrootlogin yes\nPasswordAuthentication yes\n")
	if !ok || root != "yes" || !pw {
		t.Errorf("%q %v %v", root, pw, ok)
	}
	if _, _, ok := ParseSSHDT("port 22\npermitrootlogin yes\n"); ok {
		t.Error("an incomplete answer is taken as known")
	}
	if _, _, ok := ParseSSHDT(""); ok {
		t.Error("an empty answer is taken as known")
	}
}

func TestSecurityStateFiles(t *testing.T) {
	dir := t.TempDir()
	open, shut := filepath.Join(dir, "gcc"), filepath.Join(dir, "cc")
	for p, mode := range map[string]os.FileMode{open: 0o755, shut: 0o750} {
		if err := os.WriteFile(p, nil, mode); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	keys := filepath.Join(dir, "authorized_keys")
	h := &HostConfig{SSHRootKeys: keys}
	st, err := h.SecurityState(context.Background(), []string{open, shut, filepath.Join(dir, "missing")})
	if err != nil {
		t.Fatal(err)
	}
	if st.RootHasKeys || st.SSHKnown || st.PostfixKnown {
		t.Errorf("no keys, no run: %+v", st)
	}
	if st.CompilersChecked != 2 {
		t.Errorf("checked %d", st.CompilersChecked)
	}
	// File modes mean nothing on Windows, where a test run is only for development.
	if os.PathSeparator == '/' && !slices.Equal(st.CompilersOpen, []string{open}) {
		t.Errorf("open compilers: %v", st.CompilersOpen)
	}
	if err := os.WriteFile(keys, []byte("ssh-ed25519 AAAA test\n"), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	if st, _ = h.SecurityState(context.Background(), nil); !st.RootHasKeys {
		t.Error("root's key is not seen")
	}
}
