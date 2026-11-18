package agent

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func authorized(t *testing.T, k any, comment string) string {
	t.Helper()
	pub, err := ssh.NewPublicKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " " + comment
}

func TestCleanSSHKey(t *testing.T) {
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	big, _ := rsa.GenerateKey(rand.Reader, 2048)
	ed := authorized(t, edPub, `me@laptop "x"`)
	got, fp, err := CleanSSHKey("  " + ed + "  ")
	if err != nil || !strings.HasPrefix(got, "ssh-ed25519 AAAA") || !strings.HasSuffix(got, " me@laptop x") || !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("%q %q %v", got, fp, err)
	}
	for _, ok := range []string{authorized(t, &ec.PublicKey, "e"), authorized(t, &big.PublicKey, "r")} {
		if _, _, err := CleanSSHKey(ok); err != nil {
			t.Errorf("%.30s: %v", ok, err)
		}
	}
	for name, bad := range map[string]string{
		"empty":         "",
		"not a key":     "hello world",
		"options":       `command="/bin/sh" ` + ed,
		"from option":   `from="10.0.0.1" ` + ed,
		"two keys":      ed + "\n" + ed,
		"small RSA":     authorized(t, &small.PublicKey, "old"),
		"a private key": "-----BEGIN OPENSSH PRIVATE KEY-----",
	} {
		if _, _, err := CleanSSHKey(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	a := &Accounts{}
	if _, err := a.ApplySSHKeys(ctx, "Bad Name", nil); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a bad user: %v", err)
	}
	if _, err := a.ApplySSHKeys(ctx, "alice", []string{"nope"}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a bad key: %v", err)
	}
}
