package agent

import (
	"strings"
	"testing"
)

const slowSample = `/usr/sbin/mariadbd, Version: 10.11.8-MariaDB (Ubuntu). started with:
Tcp port: 0  Unix socket: /run/mysqld/mysqld.sock
Time                 Id Command    Argument
tion of an earlier entry;
# Time: 231207 12:00:00
# User@Host: alice_wp[alice_wp] @ localhost []
# Thread_id: 12  Schema: alice_blog  QC_hit: No
# Query_time: 2.500000  Lock_time: 0.000100  Rows_sent: 10  Rows_examined: 150000
# Rows_affected: 0  Bytes_sent: 1200
SET timestamp=1701950400;
select * from wp_posts
  where post_content like '%x%';
# User@Host: bob_shop[bob_shop] @  [192.0.2.7]
# Thread_id: 13  Schema: bob_shop  QC_hit: No
# Query_time: 11.000000  Lock_time: 0.000000  Rows_sent: 0  Rows_examined: 9
use bob_shop;
SET timestamp=1701950500;
update orders set x=1;
`

func TestParseSlowLog(t *testing.T) {
	got := ParseSlowLog(strings.NewReader(slowSample), true, 100)
	if len(got) != 2 {
		t.Fatalf("%d entries: %+v", len(got), got)
	}
	// The newest first.
	b, a := got[0], got[1]
	if b.User != "bob_shop" || b.Host != "192.0.2.7" || b.DB != "bob_shop" || b.QueryTime != 11 || b.RowsExamined != 9 || b.At != 1701950500 || b.SQL != "update orders set x=1;" {
		t.Errorf("bob: %+v", b)
	}
	if a.User != "alice_wp" || a.Host != "localhost" || a.DB != "alice_blog" || a.QueryTime != 2.5 || a.LockTime != 0.0001 || a.RowsSent != 10 || a.RowsExamined != 150000 || a.At != 1701950400 {
		t.Errorf("alice: %+v", a)
	}
	if !strings.Contains(a.SQL, "select * from wp_posts") || !strings.Contains(a.SQL, "like '%x%';") || strings.Contains(a.SQL, "SET timestamp") {
		t.Errorf("alice's SQL: %q", a.SQL)
	}
	if got := ParseSlowLog(strings.NewReader(slowSample), false, 1); len(got) != 1 || got[0].User != "bob_shop" {
		t.Errorf("limit: %+v", got)
	}
	if got := ParseSlowLog(strings.NewReader(""), false, 10); len(got) != 0 {
		t.Errorf("empty: %+v", got)
	}
	if got := ParseSlowLog(strings.NewReader("garbage\nmore garbage\n"), false, 10); len(got) != 0 {
		t.Errorf("garbage: %+v", got)
	}
	long := "# User@Host: a[a] @ localhost []\n# Query_time: 1.0  Lock_time: 0  Rows_sent: 0  Rows_examined: 0\nselect '" + strings.Repeat("é", 5000) + "';\n"
	if got := ParseSlowLog(strings.NewReader(long), false, 10); len(got) != 1 || len([]rune(got[0].SQL)) != MaxProcessInfo+1 {
		t.Errorf("a long statement is cut: %d", len([]rune(got[0].SQL)))
	}
}

func TestCheckKillable(t *testing.T) {
	for _, u := range []string{"root", "ROOT", "system user", "event_scheduler", "mariadb.sys", "mysql", "unauthenticated user", "replication"} {
		if CheckKillable(u) == nil {
			t.Errorf("%s may be killed", u)
		}
	}
	for _, u := range []string{"alice_wp", "bob", "phpmyadmin"} {
		if err := CheckKillable(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
}
