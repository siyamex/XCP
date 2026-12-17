package install

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
)

const fakeMailmanCfg = `[mailman]
# the site owner
site_owner: changeme@example.com
layout: debian

[webservice]
hostname: localhost
port: 8001
admin_user: restadmin
admin_pass: oldpassword

[mta]
incoming: mailman.mta.postfix.LMTP
`

func (e *env) runMailman(t *testing.T, on bool) {
	t.Helper()
	e.sys.calls = nil
	if _, err := Run(context.Background(), Options{
		Root: e.root, BinDir: e.bin, Hostname: "Panel.Example.com", IPs: []string{"203.0.113.5"},
		AdminUser: "admin", MailingLists: on, Out: io.Discard, Sys: e.sys,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSetINI(t *testing.T) {
	in := "# c\n[a]\nx: 1\n\n[b]\n# note\nk: old\nz: 3\n\n[c]\nk: other\n"
	got := setINI(in, "b", "k", "new")
	if want := "# c\n[a]\nx: 1\n\n[b]\n# note\nk: new\nz: 3\n\n[c]\nk: other\n"; got != want {
		t.Errorf("replace:\n%s", got)
	}
	got = setINI(in, "b", "n", "v")
	if !strings.Contains(got, "z: 3\nn: v\n\n[c]") || !strings.Contains(got, "k: other") {
		t.Errorf("add:\n%s", got)
	}
	if got := setINI(in, "d", "k", "v"); !strings.HasSuffix(got, "[d]\nk: v\n") {
		t.Errorf("new section:\n%s", got)
	}
}

func TestMailmanIsOptInAndKept(t *testing.T) {
	e := newEnv(t)
	e.runMailman(t, false)
	if slices.Contains(e.sys.calls, "mailman install") {
		t.Fatal("Mailman installed without being asked")
	}
	if strings.Contains(string(e.read(t, "/etc/postfix/main.cf")), "mailman3") {
		t.Error("main.cf lists Mailman's map")
	}
	e.runMailman(t, true)
	if !slices.Contains(e.sys.calls, "mailman install") || !slices.Contains(e.sys.calls, "systemctl enable --now mailman3.service") || !slices.Contains(e.sys.calls, "systemctl restart mailman3.service") {
		t.Errorf("calls: %q", e.sys.calls)
	}
	sec := strings.TrimSpace(string(e.read(t, MailmanSecret)))
	user, pw, _ := strings.Cut(sec, ":")
	cfg := string(e.read(t, MailmanConf))
	for _, want := range []string{"admin_user: restadmin", "admin_pass: " + pw, "site_owner: postmaster@panel.example.com", "incoming: mailman.mta.postfix.LMTP", "[archiver.prototype]" + string(rune(10)) + "enable: yes"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("mailman.cfg lacks %q:\n%s", want, cfg)
		}
	}
	if user != "restadmin" || !strings.HasPrefix(pw, "xcp_") || len(pw) < 32 || strings.Contains(cfg, "oldpassword") {
		t.Errorf("secret %q, old password kept: %v", sec, strings.Contains(cfg, "oldpassword"))
	}
	main := string(e.read(t, "/etc/postfix/main.cf"))
	for _, want := range []string{"transport_maps = texthash:/etc/postfix/xcp/transport, texthash:/var/lib/mailman3/data/postfix_lmtp", "virtual_mailbox_maps = texthash:/etc/postfix/xcp/mailboxes, texthash:/var/lib/mailman3/data/postfix_lmtp"} {
		if !strings.Contains(main, want) {
			t.Errorf("main.cf lacks %q", want)
		}
	}
	// A run without the flag keeps it and changes nothing; the password stays.
	e.runMailman(t, false)
	if slices.Contains(e.sys.calls, "systemctl restart mailman3.service") || slices.Contains(e.sys.calls, "systemctl restart postfix.service") {
		t.Errorf("nothing changed but %q", e.sys.calls)
	}
	if got := strings.TrimSpace(string(e.read(t, MailmanSecret))); got != sec {
		t.Error("the REST password changed")
	}
	if !strings.Contains(string(e.read(t, "/etc/postfix/main.cf")), "postfix_lmtp") {
		t.Error("a run without the flag took Mailman out of main.cf")
	}
}
