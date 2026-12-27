package install

import (
	"slices"
	"strings"
	"testing"
)

func TestRHELMissing(t *testing.T) {
	if m := RHELMissing(Options{}); len(m) != 0 {
		t.Errorf("a full install: %v", m)
	}
	if m := RHELMissing(Options{MailingLists: true, DNSDriver: "bind"}); !slices.Equal(m, []string{"--mailing-lists", "--dns-driver bind"}) {
		t.Errorf("what is not there yet: %v", m)
	}
	if m := RHELMissing(Options{DNSDriver: "bind", NoDNS: true}); len(m) != 0 {
		t.Errorf("no DNS at all: %v", m)
	}
}

// RHEL's Dovecot checks passwords through xcp-mailauth; the user database and everything else are the same (ADR-0168).
func TestDovecotConfigOnRHEL(t *testing.T) {
	if dovecotConfig(false, false) != dovecotConf {
		t.Fatal("Debian's configuration changed")
	}
	c := dovecotConfig(true, false)
	if strings.Contains(c, "scheme=ARGON2ID") || strings.Contains(c, "/etc/dovecot/xcp/tokens") || !strings.Contains(c, "driver = checkpassword\n  args = /usr/sbin/xcp-mailauth") ||
		!strings.Contains(c, "userdb {\n  driver = passwd-file") || !strings.Contains(c, "first_valid_uid = 10000") ||
		!strings.Contains(c, "service auth {\n  vsz_limit = 0\n") {
		t.Fatalf("RHEL's Dovecot:\n%s", c)
	}
}

func TestDovecot24Config(t *testing.T) {
	c := dovecotConfig(false, true)
	for _, want := range []string{
		"dovecot_config_version = 2.4.0\n", "passwd_file_path = /etc/dovecot/xcp/passwd", "passwd_file_path = /etc/dovecot/xcp/tokens",
		"special_use = \\Drafts", "/etc/dovecot/xcp/sieve/%{user | domain}/%{user | username}.sieve", "!include /etc/dovecot/xcp/ssl.conf",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("no %q in\n%s", want, c)
		}
	}
	// Settings 2.4 refuses to start with.
	for _, old := range []string{"mail_location", "disable_plaintext_auth", "args =", "plugin {", "%Lu", "$mail_plugins"} {
		if strings.Contains(c, old) {
			t.Errorf("2.3's %q is left", old)
		}
	}
}
