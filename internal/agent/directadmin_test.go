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
	"github.com/klauspost/compress/zstd"
)

func gzipOf(b []byte) []byte {
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return out.Bytes()
}

// daBackup builds a small DirectAdmin backup, compressed with zstd.
func daBackup(t *testing.T, dir string) string {
	t.Helper()
	rest := tarOf(t, []tarFile{
		{".bashrc", "# shell"},
		{"scripts/job.sh", "echo"},
		{"imap/old.example/info/Maildir/cur/x", "ignored: mail comes from backup/"},
		{"domains/old.example/public_html/dup.html", "ignored: domains come from the backup"},
	})
	files := []tarFile{
		{"backup/user.conf", "username=daold\ndomain=old.example\nemail=o@example.com\npackage=gold\n"},
		{"backup/old.example/domain.conf", "domain=old.example\n"},
		{"backup/old.example/subdomain.list", "blog\n"},
		{"backup/old.example/domain.pointers", "alias.example=type=alias\nredir.example=type=pointer\n"},
		{"backup/addon.example/domain.conf", "domain=addon.example\n"},
		{"backup/old.example/email/passwd", "info:$6$saltsalt$abcdefghijklmnopqrstuvwxyz0123456789:589:589::/home/daold/imap/old.example/info:/bin/false\n"},
		{"backup/old.example/email/quota", "info:209715200\n"},
		{"backup/old.example/email/aliases", "sales:info@old.example,boss@gmail.com\npipe:|/home/daold/x.sh\n"},
		{"backup/old.example/email/data/imap/info/Maildir/cur/1.mail", "Subject: hi\n\nhello"},
		{"backup/old.example/email/data/imap/info/Maildir/dovecot.index.log", "x"},
		{"backup/old.example/email/data/imap/info/Maildir/.Sent/cur/2.mail", "sent"},
		{"backup/crontab.conf", "MAILTO=o@example.com\n1=*/5 * * * * /usr/local/bin/php /home/daold/domains/old.example/public_html/cron.php\n"},
		{"backup/daold_shop.conf", "daold_app=accesshosts=0=localhost&alter_priv=Y&create_priv=Y&delete_priv=Y&drop_priv=Y&index_priv=Y&insert_priv=Y&lock_tables_priv=Y&select_priv=Y&update_priv=Y&create_tmp_table_priv=Y&execute_priv=Y&create_view_priv=Y&show_view_priv=Y&create_routine_priv=Y&alter_routine_priv=Y&event_priv=Y&trigger_priv=Y&references_priv=Y&passwd=*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29\ndb_collation=utf8mb4_general_ci\n"},
		{"backup/daold_blog.conf", "daold_app=accesshosts=0=localhost&select_priv=Y&insert_priv=N&passwd=*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29\n"},
		{"backup/daold_shop.sql", "CREATE DATABASE `daold_shop`;\nCREATE TABLE t (id int);\n"},
		{"backup/daold_blog.sql.gz", string(gzipOf([]byte("CREATE TABLE p (id int);\n")))},
		{"backup/home.tar.gz", string(gzipOf(rest))},
		{"domains/old.example/public_html/index.php", "<?php echo 'da';"},
		{"domains/old.example/public_html/blog/index.html", "blog"},
		{"domains/old.example/logs/access.log", "old logs"},
		{"domains/addon.example/public_html/index.html", "addon"},
	}
	var out bytes.Buffer
	zw, _ := zstd.NewWriter(&out)
	_, _ = zw.Write(tarOf(t, files))
	_ = zw.Close()
	name := "user.admin.daold.tar.zst"
	if err := os.WriteFile(filepath.Join(dir, name), out.Bytes(), 0o600); err != nil { //nolint:forbidigo // fixture
		t.Fatal(err)
	}
	return name
}

func TestInspectDirectAdmin(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	name := daBackup(t, dir)
	m, err := a.InspectImport(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if m.Source != SourceDirectAdmin || m.User != "daold" || m.MainDomain != "old.example" || m.MainDocRoot != "domains/old.example/public_html" || m.Plan != "gold" {
		t.Fatalf("account: %+v", m)
	}
	want := []CPDomain{
		{Name: "addon.example", Kind: "addon", DocRoot: "domains/addon.example/public_html"},
		{Name: "blog.old.example", Kind: "sub", Parent: "old.example", DocRoot: "domains/old.example/public_html/blog"},
		{Name: "alias.example", Kind: "alias", Parent: "old.example"},
		{Name: "redir.example", Kind: "alias", Parent: "old.example"},
	}
	if !slices.Equal(m.Domains, want) {
		t.Errorf("domains: %+v", m.Domains)
	}
	if !slices.Equal(m.Databases, []string{"daold_shop", "daold_blog"}) {
		t.Errorf("databases: %v", m.Databases)
	}
	if len(m.DBUsers) != 1 || m.DBUsers[0].Hash != "*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29" || len(m.DBUsers[0].Grants) != 2 {
		t.Fatalf("users: %+v", m.DBUsers)
	}
	g := map[string][]string{}
	for _, x := range m.DBUsers[0].Grants {
		g[x.Database] = x.Privileges
	}
	if !slices.Equal(g["daold_shop"], []string{"ALL"}) || !slices.Equal(g["daold_blog"], []string{"SELECT"}) {
		t.Errorf("grants: %v", g)
	}
	if len(m.Mailboxes) != 1 || m.Mailboxes[0].Local != "info" || m.Mailboxes[0].QuotaMB != 200 || !strings.HasPrefix(m.Mailboxes[0].Hash, "$6$") {
		t.Errorf("mailboxes: %+v", m.Mailboxes)
	}
	if len(m.Forwarders) != 1 || !slices.Equal(m.Forwarders[0].To, []string{"info@old.example", "boss@gmail.com"}) {
		t.Errorf("forwarders: %+v", m.Forwarders)
	}
	if len(m.Cron) != 1 || !strings.HasPrefix(m.Cron[0], "*/5 * * * * ") {
		t.Errorf("cron: %v", m.Cron)
	}
	w := strings.Join(m.Warnings, "\n")
	for _, s := range []string{"redir.example redirected", "pipe@old.example", "MAILTO"} {
		if !strings.Contains(w, s) {
			t.Errorf("no warning about %s:\n%s", s, w)
		}
	}
}

func TestDirectAdminHomeTar(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	tr, done, err := a.openImport(daBackup(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var out bytes.Buffer
	if err := writeDAHomeTar(tr, &out); err != nil {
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
		"domains/old.example/public_html/index.php":      "<?php echo 'da';",
		"domains/addon.example/public_html/index.html":   "addon",
		"mail/old.example/info/Maildir/cur/1.mail":       "Subject: hi\n\nhello",
		"mail/old.example/info/Maildir/.Sent/cur/2.mail": "sent",
		".bashrc":        "# shell",
		"scripts/job.sh": "echo",
	} {
		if got[name] != body {
			t.Errorf("%s: %q", name, got[name])
		}
	}
	for _, bad := range []string{"domains/old.example/logs/access.log", "mail/old.example/info/Maildir/dovecot.index.log", "imap/old.example/info/Maildir/cur/x", "domains/old.example/public_html/dup.html", "backup/user.conf"} {
		if _, ok := got[bad]; ok {
			t.Errorf("%s came over", bad)
		}
	}
}
