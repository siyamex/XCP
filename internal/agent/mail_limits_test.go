package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/mailpolicy"
)

func TestMailLimitsFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the agent chowns its files; Windows cannot")
	}
	dir := t.TempDir()
	m := &Mail{LimitsDir: dir}
	a := testMailAccount(t)
	a.MailPerHour, a.MailHeld = 300, true
	if err := m.writeLimits(a); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "alice.json"))
	if err != nil {
		t.Fatal(err)
	}
	var l mailpolicy.Limits
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	// only mailboxes that may sign in, of the account's own domains (not an alias, not a backup MX)
	if l.Account != "alice" || l.PerHour != 300 || !l.Held || !slices.Equal(l.Logins, []string{"info@alice.example"}) {
		t.Fatalf("%+v", l)
	}
	if err := m.removeLimits("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alice.json")); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	if err := m.removeLimits("alice"); err != nil {
		t.Fatalf("a file that is gone: %v", err)
	}
	// a server set up before the folder existed writes nothing and fails nothing
	m.LimitsDir = filepath.Join(dir, "missing")
	if err := m.writeLimits(a); err != nil {
		t.Fatal(err)
	}
}
