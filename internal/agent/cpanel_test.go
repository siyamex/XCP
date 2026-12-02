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

	"github.com/klauspost/compress/gzip"
)

type tarFile struct{ name, body string }

func tarOf(t *testing.T, files []tarFile) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(f.name, "/") {
			h = &tar.Header{Name: f.name, Mode: 0o755, Typeflag: tar.TypeDir}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(f.body))
	}
	_ = tw.Close()
	return b.Bytes()
}

// cpmove builds a small cPanel backup; nested puts the home in homedir.tar.
func cpmove(t *testing.T, dir string, nested bool) string {
	t.Helper()
	home := []tarFile{
		{"public_html/", ""},
		{"public_html/index.php", "<?php echo 'old site';"},
		{"addon/index.html", "addon"},
		{"etc/old.example/shadow", "info:$6$saltsalt$abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ./abcdefghijklmnopqrstuv:19000::::::\nbad:!!:1::::::\n"},
		{"etc/old.example/quota", "info:524288000\n"},
		{"etc/old.example/passwd", "info:x:1:1::/home/olduser/mail/old.example/info:/home/olduser\n"},
		{"mail/old.example/info/cur/1.mail", "Subject: hi\n\nhello"},
		{"mail/old.example/info/dovecot.index.cache", "x"},
		{"mail/old.example/info/.Sent/cur/2.mail", "sent"},
		{"mail/cur/3.mail", "default account mail"},
		{".cpanel/datastore", "x"},
		{"tmp/x", "x"},
	}
	files := []tarFile{
		{"cpmove-olduser/cp/olduser", "DNS=old.example\nPLAN=gold\nCONTACTEMAIL=o@example.com\n"},
		{"cpmove-olduser/userdata/main", "---\nmain_domain: old.example\naddon_domains:\n  addon.example: addon.old.example\nparked_domains:\n  - parked.example\nsub_domains:\n  - addon.old.example\n  - blog.old.example\n"},
		{"cpmove-olduser/userdata/addon.old.example", "documentroot: /home/olduser/addon\n"},
		{"cpmove-olduser/userdata/blog.old.example", "documentroot: /home/olduser/public_html/blog\n"},
		{"cpmove-olduser/mysql.sql", "GRANT USAGE ON *.* TO 'olduser'@'localhost' IDENTIFIED BY PASSWORD '*AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA';\n" +
			"GRANT USAGE ON *.* TO 'olduser_app'@'localhost' IDENTIFIED BY PASSWORD '*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29';\n" +
			"GRANT ALL PRIVILEGES ON `olduser\\_shop`.* TO 'olduser_app'@'localhost';\n" +
			"GRANT SELECT, INSERT ON `olduser\\_blog`.* TO 'olduser_app'@'localhost';\n" +
			"GRANT ALL PRIVILEGES ON `olduser\\_%`.* TO 'olduser_app'@'localhost';\n"},
		{"cpmove-olduser/mysql/olduser_shop.sql", "CREATE DATABASE `olduser_shop`;\nUSE `olduser_shop`;\nCREATE TABLE t (id int);\n"},
		{"cpmove-olduser/mysql/olduser_blog.sql", "CREATE TABLE p (id int);\n"},
		{"cpmove-olduser/va/old.example", "sales@old.example: info@old.example, boss@gmail.com\n*: :fail: No such person\npipe@old.example: |/home/olduser/x.sh\n"},
		{"cpmove-olduser/cron/olduser", "MAILTO=o@example.com\n# comment\n*/5 * * * * php /home/olduser/public_html/cron.php\n@daily /bin/true\n"},
		{"cpmove-olduser/dnszones/old.example.db", "zone"},
		{"cpmove-olduser/sslcerts/old.example.crt", "cert"},
	}
	if nested {
		files = append(files, tarFile{"cpmove-olduser/homedir.tar", string(tarOf(t, home))})
	} else {
		for _, h := range home {
			files = append(files, tarFile{"cpmove-olduser/homedir/" + h.name, h.body})
		}
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(tarOf(t, files))
	_ = zw.Close()
	name := "cpmove-olduser.tar.gz"
	if !nested {
		name = "cpmove-flat.tar.gz"
	}
	if err := os.WriteFile(filepath.Join(dir, name), gz.Bytes(), 0o600); err != nil { //nolint:forbidigo // fixture
		t.Fatal(err)
	}
	return name
}

func TestInspectCPanel(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	for _, nested := range []bool{true, false} {
		name := cpmove(t, dir, nested)
		m, err := a.InspectCPanel(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		if m.User != "olduser" || m.MainDomain != "old.example" || m.Plan != "gold" || m.Email != "o@example.com" {
			t.Fatalf("account: %+v", m)
		}
		want := []CPDomain{
			{Name: "addon.example", Kind: "addon", DocRoot: "addon"},
			{Name: "blog.old.example", Kind: "sub", DocRoot: "public_html/blog", Parent: "old.example"},
			{Name: "parked.example", Kind: "alias", Parent: "old.example"},
		}
		if !slices.Equal(m.Domains, want) {
			t.Errorf("domains: %+v", m.Domains)
		}
		if !slices.Equal(m.Databases, []string{"olduser_shop", "olduser_blog"}) {
			t.Errorf("databases: %v", m.Databases)
		}
		if len(m.DBUsers) != 1 || m.DBUsers[0].Name != "olduser_app" || m.DBUsers[0].Hash != "*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29" || len(m.DBUsers[0].Grants) != 2 ||
			m.DBUsers[0].Grants[0].Privileges[0] != "ALL" || !slices.Equal(m.DBUsers[0].Grants[1].Privileges, []string{"SELECT", "INSERT"}) {
			t.Errorf("users: %+v", m.DBUsers)
		}
		if len(m.Mailboxes) != 2 || m.Mailboxes[1].Local != "info" || !strings.HasPrefix(m.Mailboxes[1].Hash, "$6$") || m.Mailboxes[1].QuotaMB != 500 || m.Mailboxes[0].Hash != "" {
			t.Errorf("mailboxes: %+v", m.Mailboxes)
		}
		if len(m.Forwarders) != 1 || !slices.Equal(m.Forwarders[0].To, []string{"info@old.example", "boss@gmail.com"}) {
			t.Errorf("forwarders: %+v", m.Forwarders)
		}
		if !slices.Equal(m.Cron, []string{"*/5 * * * * php /home/olduser/public_html/cron.php", "@daily /bin/true"}) {
			t.Errorf("cron: %v", m.Cron)
		}
		w := strings.Join(m.Warnings, "\n")
		for _, s := range []string{"catch-all", "pipe@old.example", "MAILTO", "DNS zone old.example", "SSL certificate", "pattern", "bad@old.example"} {
			if !strings.Contains(w, s) {
				t.Errorf("no warning about %s:\n%s", s, w)
			}
		}
	}
	if _, err := a.InspectCPanel(context.Background(), "../x.tar.gz"); err == nil {
		t.Error("a path outside the import folder")
	}
}

func TestCPanelHomeTar(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	name := cpmove(t, dir, true)
	tr, done, err := a.openImport(name)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var out bytes.Buffer
	for {
		hdr, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(hdr.Name, "homedir.tar") {
			if err := writeHomeTar(tar.NewReader(tr), "", &out); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	got := map[string]bool{}
	r := tar.NewReader(&out)
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		got[h.Name] = true
	}
	for _, want := range []string{"public_html/index.php", "addon/index.html", "mail/old.example/info/Maildir/cur/1.mail", "mail/old.example/info/Maildir/.Sent/cur/2.mail"} {
		if !got[want] {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	for _, bad := range []string{"etc/old.example/shadow", ".cpanel/datastore", "tmp/x", "mail/cur/3.mail", "mail/old.example/info/Maildir/dovecot.index.cache"} {
		if got[bad] {
			t.Errorf("%s came over", bad)
		}
	}
}

func TestDumpFilter(t *testing.T) {
	var out bytes.Buffer
	in := "-- dump\nCREATE DATABASE `old`;\nUSE `old`;\nCREATE TABLE t (x text);\nINSERT INTO t VALUES ('USE `x`');\n"
	if err := dumpFilter(&out, strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	if out.String() != "-- dump\nCREATE TABLE t (x text);\nINSERT INTO t VALUES ('USE `x`');\n" {
		t.Fatalf("%q", out.String())
	}
}

func TestCryptMailHash(t *testing.T) {
	if !cryptMailHashRe.MatchString("{SHA512-CRYPT}$6$saltsalt$abcdefghijklmnop") || cryptMailHashRe.MatchString("{SHA512-CRYPT}$6$a:b") || cryptMailHashRe.MatchString("{PLAIN}secret") {
		t.Fatal("crypt hash check")
	}
}
