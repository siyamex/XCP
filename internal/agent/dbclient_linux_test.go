//go:build linux

package agent

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/execx"
)

// TestHostileDump runs dumps that try to leave the database with the real
// MariaDB client (ADR-0244). Set XCP_TEST_ACCOUNT to an account of a test
// server and run it as root; it makes and drops the database <account>_hostile.
func TestHostileDump(t *testing.T) {
	username := os.Getenv("XCP_TEST_ACCOUNT")
	if username == "" || os.Geteuid() != 0 {
		t.Skip("needs root on a test server and XCP_TEST_ACCOUNT")
	}
	ctx := context.Background()
	m := &MySQL{Server: "/usr/sbin/mariadbd", Socket: "/run/mysqld/mysqld.sock"}
	db := username + "_hostile"
	sql := func(q string, into ...any) error { // one connection in the pool: give it back before a dump needs it
		c, err := m.conn(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		if len(into) > 0 {
			return c.QueryRowContext(ctx, q).Scan(into...)
		}
		_, err = c.ExecContext(ctx, q)
		return err
	}
	if err := sql("CREATE DATABASE `" + db + "`"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sql("DROP DATABASE `" + db + "`") }()
	run, err := execx.NewRunner(SystemdRunPath)
	if err != nil {
		t.Fatal(err)
	}
	load := func(dump string) error {
		return m.runDump(ctx, run, username, db, strings.NewReader(dump), true)
	}

	// An honest dump, with what mariadb-dump writes: the sandbox line, DELIMITER, a trigger.
	if err := load("/*M!999999\\- enable the sandbox mode */ \nCREATE TABLE a (i INT, t TEXT);\nDELIMITER ;;\n" +
		"CREATE TRIGGER tr BEFORE INSERT ON a FOR EACH ROW BEGIN SET NEW.i = NEW.i + 1; END ;;\nDELIMITER ;\nINSERT INTO a VALUES (1, 'x\\\\! y');\n"); err != nil {
		t.Fatalf("an honest dump: %v", err)
	}
	var n int
	if err := sql("SELECT i FROM `"+db+"`.a", &n); err != nil || n != 2 {
		t.Fatalf("the honest dump loaded %d: %v", n, err)
	}

	const mark = "/tmp/xcp-hostile-dump"
	_ = os.Remove(mark)
	defer os.Remove(mark)
	for name, dump := range map[string]string{
		"shell":           "\\! touch " + mark + "\n",
		"system":          "system touch " + mark + "\n",
		"shell in a line": "SELECT 1; \\! touch " + mark + "\nSELECT 2;\n",
		"source":          "\\. /etc/shadow\n",
		"tee":             "tee " + mark + "\nSELECT 1;\n",
		"editor":          "SELECT 1;\nedit\n",
		"local file":      "LOAD DATA LOCAL INFILE '/etc/hostname' INTO TABLE a (t);\n",
	} {
		if err := load(dump); err == nil && name != "editor" { // its editor is /bin/false, and the client goes on
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Lstat(mark); err == nil {
			t.Errorf("%s: ran on the server", name)
			_ = os.Remove(mark)
		}
	}

	// And without the flags, what a dump runs is the account and not root.
	flags := mariadbDumpFlags
	mariadbDumpFlags = nil
	defer func() { mariadbDumpFlags = flags }()
	_ = load("\\! touch " + mark + "; id -G > " + mark + "\n")
	fi, err := os.Lstat(mark)
	if err != nil {
		t.Fatalf("this client does not run commands at all: %v", err)
	}
	uid, _, _ := accountIDs(username)
	groups, _ := os.ReadFile(mark)
	if owner, _ := fileUID(fi); owner != uid || strings.Contains(" "+strings.TrimSpace(string(groups))+" ", " 0 ") {
		t.Errorf("ran as uid %d with groups %s", owner, groups)
	}
}
