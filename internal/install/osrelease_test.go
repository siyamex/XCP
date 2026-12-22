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
	if dovecotConfig(false) != dovecotConf {
		t.Fatal("Debian's configuration changed")
	}
	c := dovecotConfig(true)
	if strings.Contains(c, "scheme=ARGON2ID") || strings.Contains(c, "/etc/dovecot/xcp/tokens") || !strings.Contains(c, "driver = checkpassword\n  args = /usr/sbin/xcp-mailauth") ||
		!strings.Contains(c, "userdb {\n  driver = passwd-file") || !strings.Contains(c, "first_valid_uid = 10000") {
		t.Fatalf("RHEL's Dovecot:\n%s", c)
	}
}
