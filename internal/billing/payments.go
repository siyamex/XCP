package billing

import (
	"context"
	"database/sql"

	"github.com/siyamex/XCP/internal/ids"
)

// Payment is money that came in for an invoice, or went back (ADR-0203).
type Payment struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`   // payment, refund
	Method      string `json:"method"` // stripe, paypal, bank, cash, cheque, card, other, credit
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Reference   string `json:"reference"`
	Note        string `json:"note"`
	CreatedAt   string `json:"created_at"`
	CreditNo    int64  `json:"credit_no,omitempty"` // a refund's credit note (ADR-0249)
}

// ManualMethods are the ways an admin may say an invoice was paid.
var ManualMethods = []string{"bank", "cash", "cheque", "card", "stripe", "paypal", "other"}

const (
	payIn  = "payment"
	payOut = "refund"
)

// recordPayment writes a payment or a refund of an invoice.
func recordPayment(ctx context.Context, tx *sql.Tx, orderID, seller, kind, method string, amount int64, cur, ref, note, by string, at string) error {
	if amount <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO payments (id, order_id, seller_id, kind, method, amount_minor, currency, reference, note, created_by, created_at, credit_no)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, CASE WHEN ?4 = 'refund' THEN (SELECT COALESCE(MAX(credit_no), 0) + 1 FROM payments WHERE seller_id = ?3) END)`, ids.New(), orderID, seller, kind, method, amount, cur, ref, note, by, at)
	return err
}

// paymentsOf is an invoice's payments and refunds, the oldest first.
func paymentsOf(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, orderID string,
) ([]Payment, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, kind, method, amount_minor, currency, reference, note, created_at, COALESCE(credit_no, 0) FROM payments WHERE order_id = ? ORDER BY created_at, rowid`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Payment{}
	for rows.Next() {
		var p Payment
		if err := rows.Scan(&p.ID, &p.Kind, &p.Method, &p.AmountMinor, &p.Currency, &p.Reference, &p.Note, &p.CreatedAt, &p.CreditNo); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// refundedOut is what went back of an invoice to the card or PayPal so far, as against back to credit.
func refundedOut(ctx context.Context, tx *sql.Tx, orderID string) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_minor), 0) FROM payments WHERE order_id = ? AND kind = 'refund' AND method <> 'credit'`, orderID).Scan(&n)
	return n, err
}
