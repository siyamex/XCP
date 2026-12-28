package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ---- invoices in bulk, and checking the payments against the gateway (ADR-0218) ----

// BulkInput is one action on several invoices.
type BulkInput struct {
	IDs    []string `json:"ids"`
	Action string   `json:"action"` // cancel, remind, mark_paid
	Method string   `json:"method"` // for mark_paid: as MarkPaidInput
}

// BulkResult is how the action went on one invoice.
type BulkResult struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Bulk runs an action on up to 100 invoices, one after the other; one that fails does not stop the others.
func (s *Service) Bulk(ctx context.Context, c auth.Client, p *auth.Principal, in BulkInput) ([]BulkResult, error) {
	if _, err := scope(ctx, p); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 100 {
		return nil, bad("ids", "1 to 100 invoices")
	}
	var do func(id string) error
	switch in.Action {
	case "cancel":
		do = func(id string) error { return s.CancelInvoice(ctx, c, p, id) }
	case "remind":
		do = func(id string) error { return s.RemindNow(ctx, p, id) }
	case "mark_paid":
		do = func(id string) error { return s.MarkPaid(ctx, c, p, id, MarkPaidInput{Method: in.Method}) }
	default:
		return nil, bad("action", "cancel, remind or mark_paid")
	}
	out := make([]BulkResult, 0, len(in.IDs))
	seen := map[string]bool{}
	for _, id := range in.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		r := BulkResult{ID: id, OK: true}
		if err := do(id); err != nil {
			r.OK, r.Error = false, errText(err)
		}
		out = append(out, r)
	}
	return out, nil
}

func errText(err error) string {
	var conflict *apperr.Conflict
	switch {
	case errors.As(err, &conflict):
		return conflict.Message
	case errors.Is(err, store.ErrNotFound):
		return "not found"
	}
	return err.Error()
}

// RemindNow emails the customer about one unpaid invoice now, whatever the reminder stage.
func (s *Service) RemindNow(ctx context.Context, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	var email, cur, st string
	var due int64
	var dueAt *string
	if err := s.db.R.QueryRowContext(ctx, `SELECT email, currency, status, amount_minor - credit_minor - part_minor, due_at FROM orders WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)).
		Scan(&email, &cur, &st, &due, &dueAt); err != nil {
		return store.ErrNotFound
	}
	if st != AwaitingPayment {
		return apperr.NewConflict("not_awaiting_payment", "this invoice is not waiting for payment")
	}
	if email == "" {
		return apperr.NewConflict("no_email", "this invoice has no email address")
	}
	when := ""
	if dueAt != nil {
		if t, err := store.ParseTime(*dueAt); err == nil {
			when = t.Format("2 January 2006")
		}
	}
	body := "A reminder: your invoice of " + money(due, cur) + " is not paid yet."
	if when != "" {
		body = fmt.Sprintf("A reminder: your invoice of %s, due on %s, is not paid yet.", money(due, cur), when)
	}
	s.notify(ctx, email, "invoice_reminder", kv("invoice_id", id, "amount", money(due, cur), "due", when, "pay_url", s.payURL(ctx, id), "stage", "manual"), "Invoice reminder", body+"\n\nPay it at "+s.payURL(ctx, id)+"\n")
	return nil
}

// ---- reconciliation ----

// Mismatch is a payment the gateway and the panel do not agree on.
type Mismatch struct {
	OrderID     string `json:"order_id"`
	Reference   string `json:"reference"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Detail      string `json:"detail"`
}

// Reconciliation compares a period's payments: Stripe's paid checkouts with the invoices, and each paid invoice with its payments.
type Reconciliation struct {
	From       time.Time  `json:"from"`
	To         time.Time  `json:"to"`
	Stripe     bool       `json:"stripe"`              // Stripe was asked
	Checked    int        `json:"checked"`             // Stripe checkouts looked at
	Issues     []Mismatch `json:"issues"`              // what does not agree
	Unrecorded int        `json:"unrecorded"`          // paid invoices without payment records (paid before ADR-0203): not checked
	Error      string     `json:"error,omitempty"`     // Stripe could not be asked; the panel's own check still ran
	Truncated  bool       `json:"truncated,omitempty"` // more checkouts than were read
}

// maxStripePages bounds a reconciliation at 2000 checkouts.
// shortcut: 20 pages of 100; for a busier store, reconcile a shorter period.
const maxStripePages = 20

// Reconcile checks the payments of a period, for the store's staff.
func (s *Service) Reconcile(ctx context.Context, p *auth.Principal, from, to time.Time) (Reconciliation, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return Reconciliation{}, err
	}
	if !to.After(from) || to.Sub(from) > 366*24*time.Hour {
		return Reconciliation{}, bad("to", "a period of up to a year, after from")
	}
	out := Reconciliation{From: from, To: to, Issues: []Mismatch{}}
	if err := s.ledgerCheck(ctx, from, to, &out); err != nil {
		return out, err
	}
	key, _, _, err := s.secrets(ctx)
	if err != nil {
		return out, err
	}
	if key == "" {
		return out, nil
	}
	out.Stripe = true
	if err := s.stripeCheck(ctx, key, from, to, &out); err != nil {
		out.Error = err.Error()
	}
	return out, nil
}

// ledgerCheck finds paid invoices whose recorded payments from outside do not add up to what was charged less credit.
func (s *Service) ledgerCheck(ctx context.Context, from, to time.Time, out *Reconciliation) error {
	rows, err := s.db.R.QueryContext(ctx, `SELECT o.id, o.amount_minor - o.credit_minor, o.currency,
			COALESCE(SUM(CASE WHEN p.kind = 'payment' AND p.method <> 'credit' THEN p.amount_minor END), 0), COUNT(p.id)
		FROM orders o LEFT JOIN payments p ON p.order_id = o.id
		WHERE o.invoice_no IS NOT NULL AND o.paid_at >= ? AND o.paid_at < ? AND o.seller_id = ?
		GROUP BY o.id`, store.FormatTime(from), store.FormatTime(to), sellerOf(ctx))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, cur string
		var want, got int64
		var n int
		if err := rows.Scan(&id, &want, &cur, &got, &n); err != nil {
			return err
		}
		switch {
		case n == 0 && want == 0: // paid from credit, or free: nothing came from outside
		case n == 0:
			out.Unrecorded++
		case got != want:
			out.Issues = append(out.Issues, Mismatch{OrderID: id, AmountMinor: got, Currency: cur, Detail: fmt.Sprintf("payments recorded %s; the invoice asked %s", money(got, cur), money(want, cur))})
		}
	}
	return rows.Err()
}

type stripeSession struct {
	ID                string            `json:"id"`
	ClientReferenceID string            `json:"client_reference_id"`
	PaymentStatus     string            `json:"payment_status"`
	AmountTotal       int64             `json:"amount_total"`
	Currency          string            `json:"currency"`
	Metadata          map[string]string `json:"metadata"`
}

// stripeCheck lists the period's paid checkouts at Stripe and compares each with its invoice.
func (s *Service) stripeCheck(ctx context.Context, key string, from, to time.Time, out *Reconciliation) error {
	after := ""
	for page := 0; ; page++ {
		if page == maxStripePages {
			out.Truncated = true
			return nil
		}
		q := url.Values{"limit": {"100"}, "created[gte]": {strconv.FormatInt(from.Unix(), 10)}, "created[lt]": {strconv.FormatInt(to.Unix(), 10)}}
		if after != "" {
			q.Set("starting_after", after)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.api, "/")+"/v1/checkout/sessions?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		req.SetBasicAuth(key, "")
		res, err := s.hc.Do(req)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		var list struct {
			Data    []stripeSession `json:"data"`
			HasMore bool            `json:"has_more"`
			Error   struct{ Message string }
		}
		if err := json.Unmarshal(body, &list); err != nil || res.StatusCode != http.StatusOK {
			return fmt.Errorf("stripe: %d %s", res.StatusCode, firstNonEmpty(list.Error.Message, "the checkouts could not be listed"))
		}
		for _, cs := range list.Data {
			if cs.PaymentStatus != "paid" {
				continue
			}
			out.Checked++
			if m, bad := s.compare(ctx, cs); bad {
				out.Issues = append(out.Issues, m)
			}
		}
		if !list.HasMore || len(list.Data) == 0 {
			return nil
		}
		after = list.Data[len(list.Data)-1].ID
	}
}

// compare is one paid Stripe checkout against the invoice it was for.
func (s *Service) compare(ctx context.Context, cs stripeSession) (Mismatch, bool) {
	orderID := firstNonEmpty(cs.Metadata["order_id"], cs.ClientReferenceID)
	m := Mismatch{OrderID: orderID, Reference: cs.ID, AmountMinor: cs.AmountTotal, Currency: cs.Currency}
	var st, session, cur string
	var numbered bool
	err := s.db.R.QueryRowContext(ctx, `SELECT status, stripe_session, currency, invoice_no IS NOT NULL FROM orders WHERE id = ? AND seller_id = ?`, orderID, sellerOf(ctx)).
		Scan(&st, &session, &cur, &numbered)
	switch {
	case err != nil:
		m.Detail = "paid at Stripe, but no such invoice here"
	case st == AwaitingPayment && session == cs.ID:
		m.Detail = "paid at Stripe, still open here: the webhook did not arrive (mark it paid)"
	case st == Cancelled && !numbered:
		m.Detail = "paid at Stripe, cancelled here: refund it at Stripe or raise it again"
	case !numbered:
		m.Detail = "paid at Stripe, not paid here (" + st + ")"
	case session != cs.ID:
		m.Detail = "a second Stripe payment of an invoice paid another way: refund one"
	case !strings.EqualFold(cur, cs.Currency):
		m.Detail = "paid in " + strings.ToUpper(cs.Currency) + ", invoiced in " + strings.ToUpper(cur)
	default:
		return m, false
	}
	return m, true
}
