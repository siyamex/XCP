//go:build linux

package install

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A root shell with umask 077 must not make the installed web files private.
func TestNewLinuxSystemUmask(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o077))
	if _, err := NewLinuxSystem(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "web")
	if err := os.Mkdir(p, 0o755); err != nil { //nolint:gosec // G301: the mode under test
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("mode %o, want 755", fi.Mode().Perm())
	}
}
