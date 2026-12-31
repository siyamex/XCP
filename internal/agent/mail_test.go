package agent

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
)

const testArgon = "{ARGON2ID}$argon2id$v=19$m=65536,t=2,p=1$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaA"

func testDKIM(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func testMailAccount(t *testing.T) MailAccount {
	return MailAccount{Username: "alice", UID: 10001, GID: 10001, Domains: []MailDomain{
		{
			Name: "alice.example", Routing: MailLocal, DKIMKey: testDKIM(t),
			Mailboxes: []Mailbox{
				{Local: "info", PasswordHash: testArgon, QuotaMB: 500, Login: true, Receive: true, Send: true},
				{Local: "quiet", PasswordHash: testArgon, Login: false, Receive: false, Send: false},
			},
			Forwarders: []Forwarder{
				{Local: "info", To: []string{"boss@other.example"}},
				{Local: "sales", To: []string{"info@alice.example", "x@other.example"}},
				{Local: "old", Fail: "This address is no longer used"},
			},
			CatchAll: []string{"info@alice.example"},
		},
		{Name: "alias.example", Routing: MailLocal, AliasOf: "alice.example"},
		{Name: "backup.example", Routing: MailBackup},
	}}
}

func TestCheckMailAccount(t *testing.T) {
	if err := CheckMailAccount(testMailAccount(t)); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*MailAccount){
		"bad local":           func(a *MailAccount) { a.Domains[0].Mailboxes[0].Local = "Info" },
		"plain password":      func(a *MailAccount) { a.Domains[0].Mailboxes[0].PasswordHash = "secret" },
		"fail on mailbox":     func(a *MailAccount) { a.Domains[0].Forwarders[2].Local = "info" },
		"newline message":     func(a *MailAccount) { a.Domains[0].Forwarders[2].Fail = "a\nREJECT x" },
		"bad target":          func(a *MailAccount) { a.Domains[0].Forwarders[1].To = []string{"not an address"} },
		"alias with boxes":    func(a *MailAccount) { a.Domains[1].Mailboxes = a.Domains[0].Mailboxes },
		"bad routing":         func(a *MailAccount) { a.Domains[2].Routing = "remote" },
		"forward and default": func(a *MailAccount) { a.Domains[0].ForwardTo = "other.example" },
		"forward to itself": func(a *MailAccount) {
			a.Domains[0].CatchAll, a.Domains[0].ForwardTo = nil, "alice.example"
		},
		"alias that forwards": func(a *MailAccount) { a.Domains[1].ForwardTo = "other.example" },
		"low uid":             func(a *MailAccount) { a.UID = 0 },
		"short DKIM key": func(a *MailAccount) {
			a.Domains[0].DKIMKey = "-----BEGIN PRIVATE KEY-----\nAA==\n-----END PRIVATE KEY-----\n"
		},
	} {
		a := testMailAccount(t)
		mutate(&a)
		if err := CheckMailAccount(a); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: want invalid, got %v", name, err)
		}
	}
}

func TestRenderMail(t *testing.T) {
	f := renderMail([]MailAccount{testMailAccount(t)}, "/home")
	want := map[string][]string{
		"domains":       {"alice.example OK"},
		"alias_domains": {"alias.example OK"},
		"relay_domains": {"backup.example OK"},
		"mailboxes":     {"info@alice.example OK"},
		"aliases": {
			"info@alice.example info@alice.example, boss@other.example", // keeps a copy
			"sales@alice.example info@alice.example, x@other.example",
			"@alice.example info@alice.example",
			"@alias.example @alice.example",
		},
		"recipient_access": {"old@alice.example REJECT This address is no longer used", "quiet@alice.example REJECT This mailbox does not receive mail"},
		"sender_logins":    {"info@alice.example info@alice.example"},
		"sasl_access":      {"quiet@alice.example REJECT"},
	}
	for name, lines := range want {
		for _, l := range lines {
			if !strings.Contains(f.maps[name], l) {
				t.Errorf("%s lacks %q:\n%s", name, l, f.maps[name])
			}
		}
	}
	// A domain forwarder takes the unknown addresses instead of a default address.
	fw := testMailAccount(t)
	fw.Domains[0].CatchAll, fw.Domains[0].ForwardTo = nil, "other.example"
	if err := CheckMailAccount(fw); err != nil {
		t.Fatal(err)
	}
	if al := renderMail([]MailAccount{fw}, "/home").maps["aliases"]; !strings.Contains(al, "@alice.example @other.example\n") ||
		!strings.Contains(al, "info@alice.example info@alice.example, boss@other.example\n") {
		t.Errorf("aliases with a domain forwarder:\n%s", al)
	}
	if strings.Contains(f.maps["mailboxes"], "quiet@") || strings.Contains(f.maps["domains"], "backup.example") {
		t.Error("a mailbox that does not receive, or a backup domain, is local")
	}
	if !strings.Contains(f.passwd, "info@alice.example:"+testArgon+":10001:10001::/home/alice/mail/alice.example/info::userdb_quota_rule=*:storage=500M\n") ||
		!strings.Contains(f.passwd, "quiet@alice.example:"+testArgon+":10001:10001::/home/alice/mail/alice.example/quiet::nologin=y\n") {
		t.Errorf("passwd:\n%s", f.passwd)
	}
	if _, ok := f.dkim["alice.example.xcp.key"]; !ok || !strings.Contains(f.dkimMap, "alice.example xcp") {
		t.Error("DKIM key not written")
	}
}

func TestParseFolderStatus(t *testing.T) {
	out := "mailbox\tmessages\tvsize\nSent\t2\t3000\nINBOX\t5\t12345\nArchive/2025 Q1\t1\t10\nbroken\tx\t1\n"
	got, err := parseFolderStatus([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []MailFolder{{"INBOX", 5, 12345}, {"Archive/2025 Q1", 1, 10}, {"Sent", 2, 3000}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	if _, err := parseFolderStatus([]byte("name\tsize\nINBOX\t1\n")); err == nil {
		t.Error("unexpected columns were taken")
	}
	if got, err := parseFolderStatus(nil); err != nil || len(got) != 0 {
		t.Errorf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"", "*", "INBOX%", "a\x01b", strings.Repeat("a", 201)} {
		if err := CheckFolderName(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	m := &Mail{}
	if _, _, err := m.MailboxCleanup(ctx, "alice", "info@alice.example", "INBOX", 0); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("0 days: %v", err)
	}
}

func TestMailSettings(t *testing.T) {
	s := MailSettings{
		Hostname: "mail.example.com", MaxMessageMB: 50, RBLs: []string{"zen.spamhaus.org"}, HeloChecks: true,
		RelayHost: "smtp.relay.example:2525", RelayUser: "u", RelayPassword: "p@ss",
	}
	if err := CheckMailSettings(s); err != nil {
		t.Fatal(err)
	}
	cf := renderMainCF(s, "/c.crt", "/c.key")
	for _, want := range []string{
		"myhostname = mail.example.com\n", "message_size_limit = 52428800\n", "relayhost = [smtp.relay.example]:2525\n",
		"reject_rbl_client zen.spamhaus.org", "reject_non_fqdn_helo_hostname", "smtpd_tls_cert_file = /c.crt\n",
		"virtual_transport = lmtp:unix:private/dovecot-lmtp\n", "smtp_sasl_auth_enable = yes\n",
	} {
		if !strings.Contains(cf, want) {
			t.Errorf("main.cf lacks %q", want)
		}
	}
	if strings.Contains(cf, "recipient_delimiter") {
		t.Error("plus addressing is on without being asked for")
	}
	s.PlusAddressing = true
	if cf := renderMainCF(s, "/c.crt", "/c.key"); !strings.Contains(cf, "recipient_delimiter = +\n") {
		t.Error("main.cf lacks the recipient delimiter")
	}
	s.PlusAddressing = false
	for _, bad := range []MailSettings{
		{Hostname: "x y", MaxMessageMB: 50},
		{Hostname: "mail.example.com", MaxMessageMB: 0},
		{Hostname: "mail.example.com", MaxMessageMB: 50, RelayHost: "relay;rm", RelayUser: "", RelayPassword: ""},
		{Hostname: "mail.example.com", MaxMessageMB: 50, RelayUser: "u", RelayPassword: "p"}, // no host
		{Hostname: "mail.example.com", MaxMessageMB: 50, RelayHost: "r.example", RelayUser: "u", RelayPassword: "a b"},
	} {
		if err := CheckMailSettings(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%+v: want invalid, got %v", bad, err)
		}
	}
}

func TestAutoresponderAndPipes(t *testing.T) {
	r := Autoresponder{Subject: `Away "now"`, Body: "Back on Monday.\nC:\\path", Start: "2026-11-01", End: "2026-11-08", Days: 3}
	if err := checkReply(r); err != nil {
		t.Fatal(err)
	}
	script := renderSieve("info@alice.example", r)
	for _, want := range []string{
		`require ["vacation", "date", "relational"];`,
		`if allof(currentdate :value "ge" "date" "2026-11-01", currentdate :value "le" "date" "2026-11-08") {`,
		`vacation :days 3 :subject "Away \"now\"" :addresses ["info@alice.example"] "Back on Monday.` + "\n" + `C:\\path";`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	for _, bad := range []Autoresponder{
		{Subject: "", Body: "x", Days: 1},
		{Subject: "a\nb", Body: "x", Days: 1},
		{Subject: "s", Body: "x", Days: 0},
		{Subject: "s", Body: "x", Days: 1, Start: "2026-11-08", End: "2026-11-01"},
		{Subject: "s", Body: "x", Days: 1, Start: "1.11.2026"},
	} {
		if err := checkReply(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%+v: want invalid, got %v", bad, err)
		}
	}

	a := testMailAccount(t)
	a.Domains[0].Mailboxes[0].Reply = &r
	a.Domains[0].Forwarders = append(a.Domains[0].Forwarders, Forwarder{Local: "orders", Pipe: "bin/orders.php"})
	if err := CheckMailAccount(a); err != nil {
		t.Fatal(err)
	}
	f := renderMail([]MailAccount{a}, "/home")
	if !strings.Contains(f.maps["transport"], "orders@alice.example xcppipe-alice-1:\n") || !strings.Contains(f.maps["mailboxes"], "orders@alice.example OK") ||
		!strings.Contains(f.maps["aliases"], "orders@alice.example orders@alice.example\n") {
		t.Errorf("pipe not routed:\n%s\n%s", f.maps["transport"], f.maps["mailboxes"])
	}
	if s, ok := f.sieve["alice.example/info.sieve"]; !ok || s.gid != 10001 {
		t.Errorf("sieve files: %+v", f.sieve)
	}
	master := renderMasterCF(f.pipes)
	if !strings.Contains(master, "xcppipe-alice-1 unix  -       n       n       -       -       pipe\n  flags=Rq user=alice argv=/home/alice/bin/orders.php ${sender} ${recipient}\n") {
		t.Errorf("master.cf:\n%s", master)
	}
	for _, bad := range []string{"../etc/passwd", "/bin/sh", "bin/x y", "bin/$x"} {
		b := testMailAccount(t)
		b.Domains[0].Forwarders = []Forwarder{{Local: "orders", Pipe: bad}}
		if err := CheckMailAccount(b); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("pipe %q: want invalid, got %v", bad, err)
		}
	}
}

// Mail of programs is asked about on both ways in: port 25 and the sendmail command (ADR-0269).
func TestMailOfPrograms(t *testing.T) {
	main := renderMainCFWith(MailSettings{Hostname: "panel.example", MaxMessageMB: 25}, "/c", "/k", false)
	for _, want := range []string{
		"\nsmtpd_end_of_data_restrictions = check_policy_service unix:/run/xcp-mailpolicy/policy.sock\n", "\nsmtpd_policy_service_default_action = DUNNO\n",
		"\nxcpmail_destination_recipient_limit = 1\n", "\nxcpmail_destination_concurrency_failed_cohort_limit = 0\n",
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main.cf lacks %q", want)
		}
	}
	master := renderMasterCF(nil)
	for _, want := range []string{
		" pickup\n  -o content_filter=xcpmail:\n  -o receive_override_options=no_address_mappings,no_milters,no_header_body_checks\n",
		"\nxcpmail   unix  -       n       n       -       10      pipe\n  flags=q user=xcp null_sender= argv=/usr/sbin/xcp-mailpolicy filter ${sender} ${recipient}\n",
	} {
		if !strings.Contains(master, want) {
			t.Errorf("master.cf lacks %q", want)
		}
	}
}
