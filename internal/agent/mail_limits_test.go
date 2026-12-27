package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/mailpolicy"
)

func TestMailLimitsFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() != 0 {
		t.Skip("the agent chowns its files to root's group; only root can")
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

// RHEL 9's Postfix 3.5 gets settings it knows (ADR-0168); Debian and Ubuntu keep 3.6's.
func TestMainCFForOldPostfix(t *testing.T) {
	old := legacyPostfix
	t.Cleanup(func() { legacyPostfix = old })
	legacyPostfix = func() bool { return false }
	modern := renderMainCFWith(MailSettings{Hostname: "mx.example.com", MaxMessageMB: 10}, "c", "k", false)
	legacyPostfix = func() bool { return true }
	legacy := renderMainCFWith(MailSettings{Hostname: "mx.example.com", MaxMessageMB: 10}, "c", "k", false)
	for _, c := range []struct {
		cf   string
		want []string
	}{
		{modern, []string{"compatibility_level = 3.6\n", "smtpd_tls_protocols = >=TLSv1.2\n"}},
		{legacy, []string{"compatibility_level = 2\n", "smtpd_tls_protocols = !SSLv2, !SSLv3, !TLSv1, !TLSv1.1\n", "smtpd_tls_mandatory_protocols = !SSLv2, !SSLv3, !TLSv1, !TLSv1.1\n"}},
	} {
		for _, w := range c.want {
			if !strings.Contains(c.cf, w) {
				t.Errorf("missing %q in:\n%s", w, c.cf)
			}
		}
	}
	if strings.Contains(legacy, ">=TLSv1.2") || strings.Contains(legacy, "3.6") {
		t.Error("Postfix 3.5 gets 3.6's settings")
	}
}

// Dovecot 2.4 (Debian 13, ADR-0169) names the TLS files and a mailbox's limit otherwise.
func TestDovecot24Names(t *testing.T) {
	old := newDovecot
	t.Cleanup(func() { newDovecot = old })
	newDovecot = func() bool { return true }
	if got := renderDovecotSSL("/c.pem", "/k.pem"); !strings.Contains(got, "ssl_server_cert_file = /c.pem\nssl_server_key_file = /k.pem\n") || strings.Contains(got, "<") {
		t.Errorf("ssl.conf:\n%s", got)
	}
	if p := renderMail([]MailAccount{testMailAccount(t)}, "/home").passwd; !strings.Contains(p, "::userdb_quota_storage_size=500M\n") || strings.Contains(p, "quota_rule") {
		t.Errorf("passwd:\n%s", p)
	}
}
