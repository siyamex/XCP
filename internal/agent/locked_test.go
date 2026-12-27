package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocked(t *testing.T) {
	f := filepath.Join(t.TempDir(), "shadow")
	if err := os.WriteFile(f, []byte("root:$6$x:1::::::\nfresh:!:20000:0:99999:7:::\nrhel:!!:20000::::::\nhashed:!$6$abc:1::::::\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]bool{"fresh": false, "rhel": false, "hashed": true, "root": false, "missing": true} {
		if got := locked(f, user); got != want {
			t.Errorf("%s: %v", user, got)
		}
	}
}
