package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0117 writes the payments so far from the invoices: the part not paid from credit, and each refund split the way it was made.
func TestPaymentsBackfill(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "xcp.db")
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ms, _ := loadMigrations()
	if err := runMigrations(ctx, w, path, ms[:116]); err != nil { // up to 0116, before payments
		t.Fatal(err)
	}
	const cols = `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, invoice_no, paid_at, credit_minor, method, payment_intent, refunded_at) VALUES `
	for _, q := range []string{
		cols + `('O1', 'P', 'Big', 'a@x', 'a', 'a.x', 1000, 'usd', 'active', 'x', 1, '2026-01-01', 300, 'stripe', 'pi_1', '2026-02-01')`, // card + credit, refunded
		cols + `('O2', 'P', 'Big', 'b@x', 'b', 'b.x', 500, 'usd', 'active', 'x', 2, '2026-01-02', 0, '', '', NULL)`,                      // bank, before methods were kept
		cols + `('O3', 'P', 'Big', 'c@x', 'c', 'c.x', 500, 'usd', 'awaiting_payment', 'x', NULL, NULL, 0, '', '', NULL)`,                 // not paid
		cols + `('O4', 'P', 'Big', 'd@x', 'd', 'd.x', 400, 'usd', 'active', 'x', 3, '2026-01-03', 0, 'bank', '', '2026-02-02')`,          // refunded to credit
	} {
		if _, err := w.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := runMigrations(ctx, w, path, ms); err != nil {
		t.Fatal(err)
	}
	rows, err := w.QueryContext(ctx, `SELECT order_id || ':' || kind || ':' || method || ':' || amount_minor FROM payments ORDER BY order_id, kind, method`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		got = append(got, s)
	}
	want := []string{"O1:payment:stripe:700", "O1:refund:credit:300", "O1:refund:stripe:700", "O2:payment:other:500", "O4:payment:bank:400", "O4:refund:credit:400"}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%q", got)
		}
	}
	var notes string // 0147: each refund has a credit note number, the oldest first; payments have none
	if err := w.QueryRowContext(ctx, `SELECT group_concat(order_id || method || credit_no, ' ') FROM (SELECT * FROM payments WHERE credit_no IS NOT NULL ORDER BY credit_no)`).Scan(&notes); err != nil || notes != "O1stripe1 O1credit2 O4credit3" {
		t.Fatal(notes, err)
	}
	var refunded int64
	if err := w.QueryRowContext(ctx, `SELECT refunded_minor FROM orders WHERE id = 'O1'`).Scan(&refunded); err != nil || refunded != 1000 {
		t.Fatal(refunded, err)
	}

	// 0124: a numbered invoice and the payments record cannot be rewritten; what is written beside them still can be.
	for _, q := range []string{
		`UPDATE orders SET amount_minor = 1 WHERE id = 'O2'`,
		`UPDATE orders SET paid_at = '2026-03-01' WHERE id = 'O2'`,
		`UPDATE orders SET invoice_no = NULL WHERE id = 'O2'`,
		`DELETE FROM orders WHERE id = 'O2'`,
		`UPDATE payments SET amount_minor = 1`,
		`DELETE FROM payments`,
	} {
		if _, err := w.ExecContext(ctx, q); err == nil {
			t.Fatalf("allowed: %s", q)
		}
	}
	for _, q := range []string{
		`UPDATE orders SET status = 'suspended', detail = 'x', disputed_at = '2026-03-01', seller = '{"name":"X"}' WHERE id = 'O2'`, // seller from '' once
		`UPDATE orders SET amount_minor = 1 WHERE id = 'O3'`,
		`DELETE FROM orders WHERE id = 'O3'`,
	} {
		if _, err := w.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := w.ExecContext(ctx, `UPDATE orders SET seller = '{}' WHERE id = 'O2'`); err == nil {
		t.Fatal("seller rewritten")
	}
}
