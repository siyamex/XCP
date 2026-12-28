package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// B1: the rebuild keeps every ticket and message, and a removed account leaves its tickets behind.
func TestTicketsOutliveAccounts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "xcp.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ms, _ := loadMigrations()
	if err := runMigrations(ctx, w, path, ms[:115]); err != nil { // up to 0115, before the rebuild
		t.Fatal(err)
	}
	seedAccount(t, w, "A1", "alice", "alice.example")
	for _, q := range []string{
		`INSERT INTO tickets (id, subject, opener_id, opener_role, opener_name, account_id, created_at, updated_at) VALUES ('T1', 'Mail', 'L1', 'user', 'alice', 'A1', 'x', 'x')`,
		`INSERT INTO ticket_messages (id, ticket_id, author_id, author_role, author_name, body, created_at) VALUES ('M1', 'T1', 'L1', 'user', 'alice', 'hello', 'x'), ('M2', 'T1', 'R', 'reseller', 'rs', 'hi', 'y')`,
	} {
		if _, err := w.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// Left behind by deletes made with foreign keys off, as on the test VM: they must not stop the upgrade.
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO tickets (id, subject, opener_id, opener_role, opener_name, account_id, created_at, updated_at) VALUES ('T2', 'Gone', 'L2', 'user', 'bob', 'NOACC', 'x', 'x')`,
		`INSERT INTO ticket_messages (id, ticket_id, author_id, author_role, author_name, body, created_at) VALUES ('M3', 'NOTICKET', 'L2', 'user', 'bob', 'orphan', 'x')`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := w.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := runMigrations(ctx, w, path, ms); err != nil {
		t.Fatal(err)
	}
	count := func(q string) (n int) {
		if err := w.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM ticket_messages WHERE ticket_id = 'T1'`); n != 2 {
		t.Fatalf("messages after the rebuild: %d", n)
	}
	if _, err := w.ExecContext(ctx, `DELETE FROM accounts WHERE id = 'A1'`); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM tickets WHERE id = 'T1' AND account_id IS NULL AND opener_name = 'alice'`); n != 1 {
		t.Fatal("the ticket went with its account")
	}
	if n := count(`SELECT COUNT(*) FROM ticket_messages`); n != 2 {
		t.Fatalf("messages after the account went: %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM tickets WHERE id = 'T2' AND account_id IS NULL`); n != 1 {
		t.Fatal("the ticket of a gone account was not kept")
	}
	if _, err := w.ExecContext(ctx, `DELETE FROM tickets WHERE id = 'T1'`); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM ticket_messages`); n != 0 {
		t.Fatal("deleting a ticket still removes its messages")
	}
}
