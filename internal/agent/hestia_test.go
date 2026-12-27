package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func zstdOf(b []byte) []byte {
	var out bytes.Buffer
	zw, _ := zstd.NewWriter(&out)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return out.Bytes()
}

// hestiaBackup builds a small HestiaCP backup: a plain tar of ./ with zstd archives inside.
func hestiaBackup(t *testing.T, dir string) string {
	t.Helper()
	site := tarOf(t, []tarFile{
		{"public_html/index.php", "<?php echo 'hestia';"},
		{"public_html/wp-config.php", "define('ABSPATH', '/home/hold/web/old.example/public_html/');"},
		{"logs/old.example.log", "old logs"},
		{"private/notes.txt", "private"},
	})
	mail := tarOf(t, []tarFile{
		{"info/cur/1.mail", "Subject: hi\n\nhello"},
		{"info/.Sent/cur/2.mail", "sent"},
		{"info/dovecot.index.log", "x"},
	})
	userDir := tarOf(t, []tarFile{{"scripts/job.sh", "echo"}})
	files := []tarFile{
		{"./pam/passwd", "hold:x:1001:1001:o@example.com:/home/hold:/bin/bash\n"},
		{"./hestia/user.conf", "NAME='Old Owner' PACKAGE='gold' CONTACT='o@example.com' SHELL='bash'\n"},
		{"./web/old.example/hestia/web.conf", "DOMAIN='old.example' IP='192.0.2.1' ALIAS='www.old.example,alias.example' TPL='default' SSL='no'\n"},
		{"./web/old.example/domain_data.tar.zst", string(zstdOf(site))},
		{"./web/addon.example/hestia/web.conf", "DOMAIN='addon.example' ALIAS='www.addon.example' CUSTOM_DOCROOT='/home/hold/web/addon.example/public_html/app'\n"},
		{"./web/addon.example/domain_data.tar.gz", string(gzipOf(tarOf(t, []tarFile{{"public_html/index.html", "addon"}})))},
		{"./mail/old.example/hestia/mail.conf", "DOMAIN='old.example' ANTIVIRUS='yes' CATCHALL='boss@old.example'\n"},
		{
			"./mail/old.example/hestia/old.example.conf",
			"ACCOUNT='info' ALIAS='sales,office' AUTOREPLY='no' FWD='boss@gmail.com' FWD_ONLY='' MD5='{SHA512-CRYPT}$6$saltsalt$abcdefghijklmnopqrstuvwxyz0123456789' QUOTA='200' U_DISK='0' SUSPENDED='no'\n" +
				"ACCOUNT='nopass' ALIAS='' FWD='' MD5='' QUOTA='unlimited' AUTOREPLY='yes'\n" +
				"ACCOUNT='bob' MD5='{BLF-CRYPT}$2y$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234' QUOTA='unlimited'\n",
		},
		{"./mail/old.example/accounts.tar.zst", string(zstdOf(mail))},
		{"./db/hold_wp/hestia/db.conf", "DB='hold_wp' DBUSER='hold_wpuser' MD5='*94bdcebe19083ce2a1f959fd02f964c7af4cfc29' HOST='localhost' TYPE='mysql' CHARSET='utf8mb4'\n"},
		{"./db/hold_wp/hold_wp.mysql.sql.zst", string(zstdOf([]byte("CREATE TABLE t (id int);\n")))},
		{"./db/hold_pg/hestia/db.conf", "DB='hold_pg' DBUSER='hold_pg' MD5='x' TYPE='pgsql'\n"},
		{"./cron/cron.conf", "JOB='1' MIN='*/5' HOUR='*' DAY='*' MONTH='*' WDAY='*' CMD='php /home/hold/web/old.example/public_html/cron.php %quote%a b%quote% http%dots%//x' SUSPENDED='no'\n" +
			"JOB='2' MIN='0' HOUR='1' DAY='*' MONTH='*' WDAY='*' CMD='echo off' SUSPENDED='yes'\n"},
		{"./dns/old.example/hestia/dns.conf", "RECORD='@' TYPE='A' VALUE='192.0.2.1'\n"},
		{"./user_dir/scripts.tar.zst", string(zstdOf(userDir))},
	}
	name := "hold.2026-12-01_05-10-03.tar"
	if err := os.WriteFile(filepath.Join(dir, name), tarOf(t, append([]tarFile{{"./", ""}}, files...)), 0o600); err != nil { //nolint:forbidigo // fixture
		t.Fatal(err)
	}
	return name
}

func TestHestiaKV(t *testing.T) {
	kv := hestiaKV("A='1' B='two words' EMPTY='' C='x=y'")
	if kv["A"] != "1" || kv["B"] != "two words" || kv["C"] != "x=y" || len(kv) != 4 {
		t.Errorf("%v", kv)
	}
	if len(hestiaKV("not a record")) != 0 {
		t.Error("garbage read as a record")
	}
}

func TestInspectHestia(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	m, err := a.InspectImport(context.Background(), hestiaBackup(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if m.Source != SourceHestia || m.User != "hold" || m.MainDomain != "addon.example" || m.MainDocRoot != "web/addon.example/public_html" || m.Plan != "gold" || m.Email != "o@example.com" {
		t.Fatalf("account: %+v", m)
	}
	want := []CPDomain{
		{Name: "old.example", Kind: "addon", DocRoot: "web/old.example/public_html"},
		{Name: "alias.example", Kind: "alias", Parent: "old.example"},
	}
	if !slices.Equal(m.Domains, want) {
		t.Errorf("domains: %+v", m.Domains)
	}
	if !slices.Equal(m.Databases, []string{"hold_wp"}) {
		t.Errorf("databases: %v", m.Databases)
	}
	if len(m.DBUsers) != 1 || m.DBUsers[0].Name != "hold_wpuser" || m.DBUsers[0].Hash != "*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29" ||
		len(m.DBUsers[0].Grants) != 1 || m.DBUsers[0].Grants[0].Database != "hold_wp" {
		t.Fatalf("users: %+v", m.DBUsers)
	}
	if len(m.Mailboxes) != 3 || m.Mailboxes[0].Local != "bob" || !strings.HasPrefix(m.Mailboxes[0].Hash, "$2y$10$") ||
		m.Mailboxes[1].Local != "info" || m.Mailboxes[1].QuotaMB != 200 || !strings.HasPrefix(m.Mailboxes[1].Hash, "$6$") || m.Mailboxes[2].Hash != "" {
		t.Errorf("mailboxes: %+v", m.Mailboxes)
	}
	fw := map[string][]string{}
	for _, f := range m.Forwarders {
		fw[f.Local] = f.To
	}
	if len(fw) != 3 || !slices.Equal(fw["sales"], []string{"info@old.example"}) || !slices.Equal(fw["info"], []string{"boss@gmail.com"}) {
		t.Errorf("forwarders: %+v", m.Forwarders)
	}
	if !slices.Equal(m.Cron, []string{"*/5 * * * * php /home/hold/web/old.example/public_html/cron.php 'a b' http://x"}) {
		t.Errorf("cron: %q", m.Cron)
	}
	w := strings.Join(m.Warnings, "\n")
	for _, s := range []string{"own document root", "catch-all", "autoresponder of nopass", "pgsql", "suspended", "DNS zones", "nopass@old.example has no usable password"} {
		if !strings.Contains(w, s) {
			t.Errorf("no warning about %s:\n%s", s, w)
		}
	}
}

func TestHestiaHomeTar(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	tr, done, err := a.openImport(hestiaBackup(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var out bytes.Buffer
	if err := writeHestiaHomeTar(tr, &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	r := tar.NewReader(&out)
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		b, _ := io.ReadAll(r)
		got[h.Name] = string(b)
	}
	for name, body := range map[string]string{
		"web/old.example/public_html/index.php":          "<?php echo 'hestia';",
		"web/old.example/private/notes.txt":              "private",
		"web/addon.example/public_html/index.html":       "addon",
		"mail/old.example/info/Maildir/cur/1.mail":       "Subject: hi\n\nhello",
		"mail/old.example/info/Maildir/.Sent/cur/2.mail": "sent",
		"scripts/job.sh": "echo",
	} {
		if got[name] != body {
			t.Errorf("%s: %q", name, got[name])
		}
	}
	for name := range got {
		if strings.Contains(name, "logs/") || strings.Contains(name, "dovecot.index") || strings.HasPrefix(name, "pam/") || strings.HasPrefix(name, "db/") {
			t.Errorf("%s came over", name)
		}
	}
}
