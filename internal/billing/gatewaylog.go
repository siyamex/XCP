package billing

import (
	"context"
	"strings"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// The gateway log (ADR-0214): every request the store makes to a gateway or bridge, and every callback and webhook it takes, with
// what came of it, for the admin to see why a payment did or did not arrive.

// gwLog records one exchange. A non-empty eventID is kept once: logEvent reports false when it was seen before.
func (s *Service) gwLog(ctx context.Context, gateway, direction, action, orderID string, ok bool, detail, eventID string) bool {
	var ev any
	if eventID != "" {
		ev = eventID
	}
	res, err := s.db.W.ExecContext(ctx, `INSERT INTO gateway_log (id, seller_id, gateway, direction, action, order_id, ok, detail, event_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		ids.New(), sellerOf(ctx), gateway, direction, action, orderID, ok, truncate(strings.TrimSpace(detail), 1000), ev, store.FormatTime(s.now()))
	if err != nil {
		s.log.Warn("gateway log", "error", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// GatewayLogEntry is one line of the gateway log.
type GatewayLogEntry struct {
	ID        string `json:"id"`
	Gateway   string `json:"gateway"`
	Direction string `json:"direction"`
	Action    string `json:"action"`
	OrderID   string `json:"order_id"`
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	CreatedAt string `json:"created_at"`
}

// GatewayLog lists the store's newest exchanges with its gateways, of one gateway or invoice when given.
func (s *Service) GatewayLog(ctx context.Context, p *auth.Principal, gateway, orderID string) ([]GatewayLogEntry, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, gateway, direction, action, order_id, ok, detail, created_at FROM gateway_log
		WHERE seller_id = ? AND (? = '' OR gateway = ?) AND (? = '' OR order_id = ?) ORDER BY created_at DESC, rowid DESC LIMIT 300`,
		sellerOf(ctx), gateway, gateway, orderID, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GatewayLogEntry{}
	for rows.Next() {
		var e GatewayLogEntry
		if err := rows.Scan(&e.ID, &e.Gateway, &e.Direction, &e.Action, &e.OrderID, &e.OK, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// paymentFailed tells the buyer a payment of an unpaid invoice did not go through, once per event.
func (s *Service) paymentFailed(ctx context.Context, gateway, orderID, eventID, reason string) {
	if !s.gwLog(ctx, gateway, "in", "failed", orderID, false, reason, eventID) {
		return
	}
	var email, cur, status string
	var amount int64
	if err := s.db.R.QueryRowContext(ctx, `SELECT email, amount_minor, currency, status FROM orders WHERE id = ?`, orderID).Scan(&email, &amount, &cur, &status); err != nil || status != AwaitingPayment {
		return
	}
	why := ""
	if reason != "" {
		why = "\n\nThe reason given: " + reason
	}
	s.notify(ctx, email, "payment_failed", kv("invoice_id", orderID, "amount", money(amount, cur), "pay_url", s.payURL(ctx, orderID), "reason", reason),
		"Your payment did not go through", "Your payment of "+money(amount, cur)+" did not go through, and the invoice is still open."+why+"\n\nTry again, or pay another way, at "+s.payURL(ctx, orderID)+"\n")
}
