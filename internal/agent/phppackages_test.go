package agent

import (
	"crypto/sha1" //nolint:gosec // G505: OpenPGP v4 fingerprints
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// keyPacket builds a public key packet with an old-format, two-byte length, and its fingerprint.
func keyPacket(seed byte) ([]byte, string) {
	body := append([]byte{4, 1, 2, 3, 4, 1}, slices.Repeat([]byte{seed}, 300)...)
	h := sha1.Sum(append([]byte{0x99, byte(len(body) >> 8), byte(len(body))}, body...)) //nolint:gosec // G401: see above
	return append([]byte{0x99, byte(len(body) >> 8), byte(len(body))}, body...), hex.EncodeToString(h[:])
}

func TestCheckKeyring(t *testing.T) {
	key, fp := keyPacket(7)
	other, _ := keyPacket(8)
	uid := []byte{0xb4, 3, 'a', 'b', 'c'} // old format, one-byte length
	sigNew := append([]byte{0xc2, 192, 8}, make([]byte, 200)...)
	secret := []byte{0x94, 1, 4}
	if err := checkKeyring(slices.Concat(key, uid, sigNew), fp); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"empty": nil, "no key": uid, "another key": other, "a second key": slices.Concat(key, uid, other), "a secret key": slices.Concat(key, secret),
		"cut off": key[:100], "text": []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----"), "indeterminate length": {0x9b, 4}, "one byte": {0x99},
	} {
		if checkKeyring(b, fp) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestParseMadison(t *testing.T) {
	names := []string{"php8.4-fpm", "php8.4-cli", "php8.4-gd", "php8.4-imap"}
	out := " php8.4-fpm | 8.4.1-1 | https://packages.sury.org/php noble/main amd64 Packages\n php8.4-cli | 8.4.1-1 | x\n php8.4-cli | 8.4.0-1 | x\n php8.4-gd | 8.4.1-1 | x\n"
	if got := parseMadison(out, names); !slices.Equal(got, names[:3]) {
		t.Fatal(got)
	}
	if got := parseMadison(" php8.4-gd | 8.4.1-1 | x\n", names); got != nil {
		t.Fatal("without fpm:", got)
	}
}

func TestRemovedOthers(t *testing.T) {
	sim := "NOTE: This is only a simulation!\nRemv php8.3-mysql [8.3.6]\nRemv php-mysql [2:8.3]\nRemv composer [2.7]\nRemv php8.31-x [1]\nInst php8.4-cli\n"
	if got := removedOthers(sim, "8.3"); !slices.Equal(got, []string{"composer", "php8.31-x"}) {
		t.Fatal(got)
	}
}

func TestPHPVersionsRefused(t *testing.T) {
	ctx := t.Context()
	w := &Web{PHPDir: t.TempDir(), Codename: func() (string, error) { return "noble", nil }, versions: func() []string { return []string{"8.3", "8.4"} }}
	pools := filepath.Join(w.PHPDir, "8.4", "fpm", "pool.d")
	if err := os.MkdirAll(pools, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"www.conf", DefaultPool, "xcp-alice.conf"} {
		if err := os.WriteFile(filepath.Join(pools, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.InstallPHP(ctx, "8.3; reboot"); err == nil {
		t.Error("an unknown version was taken")
	}
	if _, err := w.RemovePHP(ctx, "8.4"); err == nil || !slices.Equal(w.phpPools("8.4"), []string{"xcp-alice"}) {
		t.Error("a version with a site was removed", err)
	}
	if _, err := w.RemovePHP(ctx, "8.2"); err == nil {
		t.Error("a version that is not there was removed")
	}
	w.versions = func() []string { return []string{"8.3"} }
	if _, err := w.RemovePHP(ctx, "8.3"); err == nil {
		t.Error("the only version was removed")
	}
}

func TestCloseDefaultPools(t *testing.T) {
	w, m := webOnDisk(t)
	w.versions = func() []string { return []string{"8.2", "8.3"} }
	for _, want := range []int{2, 2} { // the second time nothing changes
		if err := w.closeDefaultPools(t.Context()); err != nil || len(m.calls) != want {
			t.Fatal(err, m.calls)
		}
	}
	for _, v := range w.versions() {
		if b, err := os.ReadFile(filepath.Join(w.poolDir(v), DefaultPool)); err != nil || !slices.Equal(b, DefaultPoolConf(v)) {
			t.Fatal(v, err)
		}
	}
}
