package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func newKey(t *testing.T, comment string) (line, fp string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + comment, ssh.FingerprintSHA256(sp)
}

func TestRootKeys(t *testing.T) {
	dir := t.TempDir()
	keys := filepath.Join(dir, "root", ".ssh", "authorized_keys")
	h := &HostConfig{SSHRootKeys: keys, SSHDConfDir: filepath.Join(dir, "sshd")}
	if ks, err := h.RootKeys(); err != nil || len(ks) != 0 {
		t.Fatalf("none yet: %v %v", ks, err)
	}
	cloud, cloudFP := newKey(t, "cloud-init")
	// A key with options and a comment line, as cloud images write them.
	if err := os.MkdirAll(filepath.Dir(keys), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keys, []byte("# from the image\nno-port-forwarding "+cloud+"\n"), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	mine, mineFP := newKey(t, "admin@laptop")
	fp, changed, err := h.AddRootKey(mine)
	if err != nil || !changed || fp != mineFP {
		t.Fatalf("add: %s %v %v", fp, changed, err)
	}
	if _, changed, _ := h.AddRootKey(mine); changed {
		t.Error("the same key twice")
	}
	if _, _, err := h.AddRootKey(`command="/bin/sh" ` + mine); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a key with options: %v", err)
	}
	ks, _ := h.RootKeys()
	if len(ks) != 2 || !ks[0].Options || ks[0].Fingerprint != cloudFP || ks[1].Comment != "admin@laptop" {
		t.Fatalf("keys: %+v", ks)
	}
	if err := h.RemoveRootKey(cloudFP); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(keys)
	if !strings.HasPrefix(string(b), "# from the image\n") || strings.Contains(string(b), "cloud-init") {
		t.Errorf("after removing:\n%s", b)
	}
	if err := h.RemoveRootKey(cloudFP); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("removed twice: %v", err)
	}
	// With SSH passwords off, the last key stays.
	if err := os.MkdirAll(h.SSHDConfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.SSHDConfDir, sshdConfName), []byte("PasswordAuthentication no\nPermitRootLogin prohibit-password\n"), 0o644); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	if err := h.RemoveRootKey(mineFP); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("the last key with passwords off: %v", err)
	}
	if err := os.Remove(filepath.Join(h.SSHDConfDir, sshdConfName)); err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveRootKey(mineFP); err != nil {
		t.Errorf("the last key with passwords on: %v", err)
	}
}

func TestCheckRootPassword(t *testing.T) {
	for _, bad := range []string{"short", strings.Repeat("x", 129), "a long password:with colon", "a long password\nroot:x"} {
		if err := CheckRootPassword(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := CheckRootPassword("a long enough root password"); err != nil {
		t.Error(err)
	}
}
