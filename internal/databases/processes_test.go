package databases_test

import (
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/validate"
)

func TestProcessListAndKill(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice")
	e.fake.SetMySQLProcesses(
		&agentv1.MySQLProcess{Id: 7, User: "alice_wp", Host: "localhost", Db: "alice_blog", Command: "Query", Info: "select sleep(100)", TimeSec: 90},
		&agentv1.MySQLProcess{Id: 8, User: "stranger_x", Host: "localhost", Command: "Sleep", TimeSec: 3},
		&agentv1.MySQLProcess{Id: 1, User: "system user", Command: "Daemon", TimeSec: 99999},
		&agentv1.MySQLProcess{Id: 2, User: "root", Host: "localhost", Command: "Query", Info: "show processlist"},
	)
	ps, err := e.svc.Processes(ctx, e.admin)
	if err != nil || len(ps) != 4 {
		t.Fatalf("%+v %v", ps, err)
	}
	if ps[0].AccountID != a.ID || ps[0].Account != "alice" || ps[0].Protected {
		t.Errorf("alice's: %+v", ps[0])
	}
	if ps[1].AccountID != "" || ps[1].Protected {
		t.Errorf("a user of no account: %+v", ps[1])
	}
	if !ps[2].Protected || !ps[3].Protected {
		t.Errorf("the server's own are not marked: %+v %+v", ps[2], ps[3])
	}

	// A statement is ended and the connection stays; the other is ended whole.
	if err := e.svc.Kill(ctx, client, e.admin, 7, true); err != nil {
		t.Fatal(err)
	}
	ps, _ = e.svc.Processes(ctx, e.admin)
	if len(ps) != 4 || ps[0].Command != "Sleep" || ps[0].Info != "" {
		t.Errorf("after KILL QUERY: %+v", ps[0])
	}
	if err := e.svc.Kill(ctx, client, e.admin, 7, false); err != nil {
		t.Fatal(err)
	}
	if ps, _ = e.svc.Processes(ctx, e.admin); len(ps) != 3 {
		t.Errorf("after KILL: %d", len(ps))
	}

	// Refused: the server's own, one that is gone, a bad number.
	var ve *validate.Error
	for _, id := range []int64{1, 2, 99, 0, -4} {
		if err := e.svc.Kill(ctx, client, e.admin, id, false); !errors.As(err, &ve) {
			t.Errorf("kill %d: %v", id, err)
		}
	}
	// Only admins, the list and the kill alike.
	if _, err := e.svc.Processes(ctx, alice); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer's list: %v", err)
	}
	if err := e.svc.Kill(ctx, client, alice, 8, false); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer's kill: %v", err)
	}
	if _, err := e.svc.SlowLog(ctx, alice); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer's slow log: %v", err)
	}
	// The kill is in the audit log with the account, and the next call after it is not recorded.
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'database.kill' AND account_id = ?`, a.ID).Scan(&n); err != nil || n != 2 {
		t.Errorf("audited kills: %d %v", n, err)
	}
}

func TestSlowLogWithAccounts(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "alice")
	l, err := e.svc.SlowLog(ctx, e.admin)
	if err != nil || l.Enabled || len(l.Entries) != 0 || l.Entries == nil {
		t.Fatalf("off: %+v %v", l, err)
	}
	e.fake.SetMySQLSlowLog(&agentv1.MySQLSlowLogResponse{Enabled: true, File: "/var/lib/mysql/slow.log", LongQueryTime: 2, Entries: []*agentv1.MySQLSlowQuery{
		{At: 1701950500, User: "alice_wp", Db: "alice_blog", QueryTime: 3.5, RowsExamined: 1000, Sql: "select 1"},
		{At: 1701950400, User: "other", QueryTime: 9, Sql: "select 2"},
	}})
	l, err = e.svc.SlowLog(ctx, e.admin)
	if err != nil || !l.Enabled || len(l.Entries) != 2 || l.Entries[0].AccountID != a.ID || l.Entries[0].Account != "alice" || l.Entries[1].AccountID != "" || l.LongQueryTime != 2 {
		t.Fatalf("%+v %v", l, err)
	}
}
