package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const cyberMetaXML = `<?xml version="1.0" ?>
<metaFile>
  <VERSION>2.4</VERSION>
  <masterDomain>cyber.example</masterDomain>
  <phpSelection>PHP 8.2</phpSelection>
  <externalApp>cybe1234</externalApp>
  <userName>admin</userName>
  <email>o@example.com</email>
  <ChildDomains>
    <domain><domain>blog.cyber.example</domain><phpSelection>PHP 8.2</phpSelection><path>/home/cyber.example/public_html/blog</path><state>1</state></domain>
    <domain><domain>other.example</domain><phpSelection>PHP 8.2</phpSelection><path>/home/cyber.example/other.example</path><state>1</state></domain>
    <domain><domain>far.example</domain><path>/srv/far</path></domain>
  </ChildDomains>
  <Databases>
    <database><dbName>cybe_wp</dbName>
      <databaseUsers><dbUser>cybe_wpuser</dbUser><dbHost>localhost</dbHost><password>*94bdcebe19083ce2a1f959fd02f964c7af4cfc29</password></databaseUsers>
      <databaseUsers><dbUser>cybe_remote</dbUser><dbHost>%</dbHost><password>*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29</password></databaseUsers>
    </database>
    <database><dbName>cybe_old</dbName><dbUser>cybe_olduser</dbUser><password>*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29</password></database>
    <database><dbName>cybe_lost</dbName></database>
  </Databases>
  <Aliases><alias>www.cyber.example</alias><alias>cyber-alias.example</alias></Aliases>
  <dnsrecords><dnsrecord><type>A</type><name>cyber.example</name><content>192.0.2.1</content><priority>0</priority></dnsrecord></dnsrecords>
  <emails>
    <emailAccount><email>info@cyber.example</email><password>{CRYPT}$2y$12$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234</password></emailAccount>
    <emailAccount><email>x@other.example</email><password>{CRYPT}$6$saltsalt$abcdefghijklmnopqrstuvwxyz0123456789</password></emailAccount>
  </emails>
</metaFile>
`

// cyberBackup builds a small CyberPanel backup: a gzip tar of ./.
func cyberBackup(t *testing.T, dir string) string {
	t.Helper()
	files := []tarFile{
		{"./meta.xml", cyberMetaXML},
		{"./public_html/public_html/index.php", "<?php echo 'cyber';"},
		{"./public_html/public_html/blog/index.html", "blog"},
		{"./public_html/other.example/index.html", "other"},
		{"./public_html/logs/access.log", "old logs"},
		{"./public_html/.bashrc", "# shell"},
		{"./vmail/info/Maildir/cur/1:2,S", "Subject: hi\n\nhello"},
		{"./vmail/info/Maildir/dovecot.index.cache", "x"},
		{"./vmail/info/sieve/x.sieve", "keep;"},
		{"./cybe_wp.sql", "CREATE TABLE t (id int);\n"},
		{"./cybe_old.sql.gz", string(gzipOf([]byte("CREATE TABLE o (id int);\n")))},
		{"./cyber.example.apache.conf", "<VirtualHost>"},
	}
	name := "backup-cyber.example-12.27.2026_10-24-52.tar.gz"
	if err := os.WriteFile(filepath.Join(dir, name), gzipOf(tarOf(t, files)), 0o600); err != nil { //nolint:forbidigo // fixture
		t.Fatal(err)
	}
	return name
}

func TestInspectCyberPanel(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	m, err := a.InspectImport(context.Background(), cyberBackup(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if m.Source != SourceCyberPanel || m.User != "cybe1234" || m.MainDomain != "cyber.example" || m.MainDocRoot != "" || m.Email != "o@example.com" {
		t.Fatalf("account: %+v", m)
	}
	want := []CPDomain{
		{Name: "blog.cyber.example", Kind: "sub", Parent: "cyber.example", DocRoot: "public_html/blog"},
		{Name: "other.example", Kind: "addon", DocRoot: "other.example"},
		{Name: "far.example", Kind: "addon", DocRoot: "public_html/far.example"},
		{Name: "cyber-alias.example", Kind: "alias", Parent: "cyber.example"},
	}
	if !slices.Equal(m.Domains, want) {
		t.Errorf("domains: %+v", m.Domains)
	}
	if !slices.Equal(m.Databases, []string{"cybe_wp", "cybe_old"}) {
		t.Errorf("databases: %v", m.Databases)
	}
	if len(m.DBUsers) != 2 || m.DBUsers[0].Name != "cybe_olduser" || m.DBUsers[1].Name != "cybe_wpuser" ||
		m.DBUsers[1].Hash != "*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29" || m.DBUsers[1].Grants[0].Database != "cybe_wp" {
		t.Fatalf("users: %+v", m.DBUsers)
	}
	if len(m.Mailboxes) != 2 || m.Mailboxes[0].Local != "info" || !strings.HasPrefix(m.Mailboxes[0].Hash, "$2y$12$") || !strings.HasPrefix(m.Mailboxes[1].Hash, "$6$") {
		t.Errorf("mailboxes: %+v", m.Mailboxes)
	}
	w := strings.Join(m.Warnings, "\n")
	for _, s := range []string{"far.example was served from /srv/far", "cybe_lost has no dump", "x@other.example is not in the backup", "the 1 records", "start with cybe1234_"} {
		if !strings.Contains(w, s) {
			t.Errorf("no warning about %s:\n%s", s, w)
		}
	}
}

func TestCyberHomeTar(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	tr, done, err := a.openImport(cyberBackup(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var out bytes.Buffer
	if err := writeCyberHomeTar(tr, "cyber.example", &out); err != nil {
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
		"public_html/index.php":                     "<?php echo 'cyber';",
		"public_html/blog/index.html":               "blog",
		"other.example/index.html":                  "other",
		".bashrc":                                   "# shell",
		"mail/cyber.example/info/Maildir/cur/1:2,S": "Subject: hi\n\nhello",
	} {
		if got[name] != body {
			t.Errorf("%s: %q", name, got[name])
		}
	}
	if len(got) != 5 {
		t.Errorf("more came over than the home and the mail: %v", slices.Sorted(maps.Keys(got)))
	}
}
