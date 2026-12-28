package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// ---- customers: contacts, their data, their history, and forgetting them (ADR-0217) ----

// MaxCC is how many more addresses may get a copy of the billing emails.
const MaxCC = 5

func cleanCC(raw string) (string, error) {
	var out []string
	for _, a := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		e, err := validate.Email(a)
		if err != nil {
			return "", bad("invoice_cc", "each copy goes to an email address: "+a)
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	if len(out) > MaxCC {
		return "", bad("invoice_cc", "at most 5 addresses")
	}
	return strings.Join(out, ", "), nil
}

// onInvoice is the profile as an invoice keeps it: who the buyer is, without whom the emails are copied to.
func (p Profile) onInvoice() Profile {
	p.InvoiceCC = ""
	return p
}

// copiesFor are the billing contacts of the customer an email goes to: every account billed at that address.
func (s *Service) copiesFor(ctx context.Context, to string) []string {
	rows, err := s.db.R.QueryContext(ctx, `SELECT bp.details FROM billing_profiles bp JOIN subscriptions su ON su.account_id = bp.account_id
		WHERE lower(su.email) = lower(?) AND su.seller_id = ?`, to, sellerOf(ctx))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		var p Profile
		if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		for _, a := range strings.Split(p.InvoiceCC, ", ") {
			if a != "" && !strings.EqualFold(a, to) && !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// ---- the customer's data ----

// CustomerData is all the store holds about one account's customer, for them to take away.
type CustomerData struct {
	ExportedAt   time.Time        `json:"exported_at"`
	AccountID    string           `json:"account_id"`
	Profile      Profile          `json:"profile"`
	Subscription map[string]any   `json:"subscription,omitempty"`
	Invoices     []Invoice        `json:"invoices"`
	Credit       Credit           `json:"credit"`
	Emails       []map[string]any `json:"emails"`
	Tickets      []map[string]any `json:"tickets"`
	MailPrefs    []string         `json:"emails_switched_off"`
}

// ExportCustomer gathers an account's customer data: for the admin, or for the customer themself.
func (s *Service) ExportCustomer(ctx context.Context, p *auth.Principal, accountID string) (CustomerData, error) {
	self := p != nil && p.Login.Role == store.RoleUser && accountID != "" && p.Login.AccountID == accountID
	if p == nil || (p.Login.Role != store.RoleAdmin && !self) {
		return CustomerData{}, apperr.ErrForbidden
	}
	ctx = s.byAccount(ctx, accountID)
	out := CustomerData{ExportedAt: s.now().UTC(), AccountID: accountID, Invoices: []Invoice{}, Emails: []map[string]any{}, Tickets: []map[string]any{}, MailPrefs: []string{}}
	var err error
	if out.Profile, err = profileOf(ctx, s.db.R, accountID); err != nil {
		return out, err
	}
	var email string
	var user, pkg, until, state, cycle, cur string
	var amount int64
	switch err := s.db.R.QueryRowContext(ctx, `SELECT email, username, package_name, paid_until, state, cycle, amount_minor, currency FROM subscriptions WHERE account_id = ?`, accountID).
		Scan(&email, &user, &pkg, &until, &state, &cycle, &amount, &cur); {
	case err == nil:
		out.Subscription = map[string]any{"email": email, "username": user, "package": pkg, "paid_until": until, "state": state, "cycle": cycle, "amount_minor": amount, "currency": cur}
	case err != sql.ErrNoRows:
		return out, err
	}
	orderIDs, err := s.strings(ctx, `SELECT id FROM orders WHERE account_id = ? ORDER BY created_at`, accountID)
	if err != nil {
		return out, err
	}
	for _, id := range orderIDs {
		inv, err := s.Invoice(ctx, id)
		if err != nil {
			return out, err
		}
		inv.Methods, inv.Gateways, inv.BankInstructions = nil, nil, ""
		out.Invoices = append(out.Invoices, inv)
	}
	if out.Credit, err = s.credit(ctx, accountID); err != nil {
		return out, err
	}
	if email != "" {
		rows, err := s.db.R.QueryContext(ctx, `SELECT created_at, kind, subject, body, status FROM billing_emails WHERE lower(to_addr) = lower(?) AND seller_id = ? ORDER BY created_at`, email, sellerOf(ctx))
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var at, kind, subject, body, st string
			if err := rows.Scan(&at, &kind, &subject, &body, &st); err != nil {
				rows.Close()
				return out, err
			}
			out.Emails = append(out.Emails, map[string]any{"at": at, "kind": kind, "subject": subject, "body": body, "status": st})
		}
		rows.Close()
		var off string
		if err := s.db.R.QueryRowContext(ctx, `SELECT off FROM billing_mail_prefs WHERE email = ?`, strings.ToLower(email)).Scan(&off); err == nil {
			_ = json.Unmarshal([]byte(off), &out.MailPrefs)
		}
	}
	tickets, err := s.db.ListTickets(ctx, store.TicketFilter{HandlerID: "*", AccountID: accountID, Limit: 1000})
	if err != nil {
		return out, err
	}
	for _, t := range tickets {
		msgs, err := s.db.TicketMessages(ctx, t.ID)
		if err != nil {
			return out, err
		}
		var said []map[string]any
		for _, m := range msgs {
			if m.Note { // staff notes are the store's, not the customer's
				continue
			}
			said = append(said, map[string]any{"at": m.CreatedAt, "from": m.AuthorName, "body": m.Body})
		}
		out.Tickets = append(out.Tickets, map[string]any{"id": t.ID, "subject": t.Subject, "status": t.Status, "created_at": t.CreatedAt, "messages": said})
	}
	return out, nil
}

func (s *Service) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.db.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---- the customer's history ----

// Happening is one thing in a customer's history.
type Happening struct {
	At   string `json:"at"`
	Kind string `json:"kind"` // invoice, payment, refund, credit, email, ticket, event
	Text string `json:"text"`
	Ref  string `json:"ref,omitempty"` // the invoice or ticket it is about
}

// Timeline is an account's billing, mail, tickets and audit events, the newest first (at most 300).
func (s *Service) Timeline(ctx context.Context, p *auth.Principal, accountID string) ([]Happening, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	var out []Happening
	add := func(q string, kind func(string) string, args ...any) error {
		rows, err := s.db.R.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h Happening
			if err := rows.Scan(&h.At, &h.Kind, &h.Text, &h.Ref); err != nil {
				return err
			}
			if kind != nil {
				h.Kind = kind(h.Kind)
			}
			out = append(out, h)
		}
		return rows.Err()
	}
	const limit = 300
	steps := []struct {
		q    string
		kind func(string) string
		args []any
	}{
		{`SELECT created_at, 'invoice', kind || ' ' || package_name || ': ' || printf('%d.%02d ', amount_minor / 100, amount_minor % 100) || upper(currency) || ' (' || status || ')', id
			FROM orders WHERE account_id = ? ORDER BY created_at DESC LIMIT ?`, nil, []any{accountID, limit}},
		{`SELECT p.created_at, p.kind, p.method || ' ' || printf('%d.%02d ', p.amount_minor / 100, p.amount_minor % 100) || upper(p.currency) || CASE WHEN p.reference <> '' THEN ' ' || p.reference ELSE '' END, p.order_id
			FROM payments p JOIN orders o ON o.id = p.order_id WHERE o.account_id = ? ORDER BY p.created_at DESC LIMIT ?`, nil, []any{accountID, limit}},
		{`SELECT created_at, 'credit', printf('%+d.%02d ', amount_minor / 100, abs(amount_minor) % 100) || upper(currency) || ': ' || reason, order_id
			FROM credit_ledger WHERE account_id = ? ORDER BY created_at DESC LIMIT ?`, nil, []any{accountID, limit}},
		{`SELECT e.created_at, 'email', e.subject || ' (' || e.status || ')', '' FROM billing_emails e
			WHERE lower(e.to_addr) = (SELECT lower(email) FROM subscriptions WHERE account_id = ?) ORDER BY e.created_at DESC LIMIT ?`, nil, []any{accountID, limit}},
		{`SELECT created_at, 'ticket', subject || ' (' || status || ')', id FROM tickets WHERE account_id = ? ORDER BY created_at DESC LIMIT ?`, nil, []any{accountID, limit}},
		{`SELECT at, 'event', action || CASE WHEN result <> 'ok' THEN ' (' || result || ')' ELSE '' END, target_id FROM audit_events WHERE account_id = ? ORDER BY id DESC LIMIT ?`, nil, []any{accountID, limit}},
	}
	for _, st := range steps {
		if err := add(st.q, st.kind, st.args...); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b Happening) int { return strings.Compare(b.At, a.At) })
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []Happening{}
	}
	return out, nil
}

// ---- forgetting a customer ----

// Privacy is how long a gone customer's name and address stay on their invoices.
type Privacy struct {
	RetentionYears int `json:"retention_years"` // 0: kept for ever; else taken off this many years after the invoice was paid
}

func cleanPrivacy(p Privacy) (*Privacy, error) {
	if p.RetentionYears < 0 || p.RetentionYears > 30 || (p.RetentionYears > 0 && p.RetentionYears < 5) {
		return nil, bad("privacy", "keep invoices 5 to 30 years (most tax laws ask for 6 to 10), or 0 for ever")
	}
	return &p, nil
}

// Erased is what forgetting a customer changed.
type Erased struct {
	Orders   int `json:"orders"`   // orders and unpaid invoices without the email, name and address
	Invoices int `json:"invoices"` // numbered invoices kept as they are until the retention time (only the email is taken off)
	Emails   int `json:"emails"`   // copies of emails sent to them, deleted
}

// EraseCustomer forgets a customer who has no account left, by email: what tax law does not ask the store to keep goes now.
func (s *Service) EraseCustomer(ctx context.Context, c auth.Client, p *auth.Principal, email string) (Erased, error) {
	if err := admin(p); err != nil {
		return Erased{}, err
	}
	email, err := validate.Email(email)
	if err != nil {
		return Erased{}, bad("email", "an email address")
	}
	var live int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriptions su JOIN accounts a ON a.id = su.account_id WHERE lower(su.email) = ?`, email).Scan(&live); err != nil {
		return Erased{}, err
	}
	if live > 0 {
		return Erased{}, apperr.NewConflict("customer_has_accounts", "this customer still has an account: remove it first")
	}
	var out Erased
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE orders SET email = '', username = '', buyer = '' WHERE lower(email) = ? AND seller_id = '' AND invoice_no IS NULL`, email)
		if err != nil {
			return err
		}
		n, _ := r.RowsAffected()
		out.Orders = int(n)
		if r, err = tx.ExecContext(ctx, `UPDATE orders SET email = '', username = '' WHERE lower(email) = ? AND seller_id = '' AND invoice_no IS NOT NULL`, email); err != nil {
			return err
		}
		n, _ = r.RowsAffected()
		out.Invoices = int(n)
		if r, err = tx.ExecContext(ctx, `DELETE FROM billing_emails WHERE lower(to_addr) = ? AND seller_id = ''`, email); err != nil {
			return err
		}
		n, _ = r.RowsAffected()
		out.Emails = int(n)
		if _, err := tx.ExecContext(ctx, `DELETE FROM billing_mail_prefs WHERE email = ?`, email); err != nil {
			return err
		}
		// The audit trail names an id, not the address, so the address is not written there either.
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.customer_erased", ids.New(), map[string]any{"orders": out.Orders, "invoices": out.Invoices, "emails": out.Emails}))
	})
	return out, err
}

// retire takes the buyer off numbered invoices of gone customers, once they are older than the store keeps them; and their emails.
func (s *Service) retire(ctx context.Context) (int, error) {
	st, err := s.stored(ctx)
	if err != nil || st.Privacy == nil || st.Privacy.RetentionYears == 0 {
		return 0, err
	}
	before := store.FormatTime(s.now().AddDate(-st.Privacy.RetentionYears, 0, 0))
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, buyer FROM orders WHERE anonymised = 0 AND invoice_no IS NOT NULL AND paid_at < ? AND seller_id = ?
		AND (account_id = '' OR account_id NOT IN (SELECT id FROM accounts))`, before, sellerOf(ctx))
	if err != nil {
		return 0, err
	}
	type row struct{ id, buyer string }
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.buyer); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, r := range list {
			var b Profile
			_ = json.Unmarshal([]byte(r.buyer), &b)
			kept := Profile{Country: b.Country, Region: b.Region, Type: b.Type} // what the tax report of the period needs
			if _, err := tx.ExecContext(ctx, `UPDATE orders SET buyer = ?, email = '', username = '', anonymised = 1 WHERE id = ?`, profileJSON(kept), r.id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM billing_emails WHERE created_at < ? AND seller_id = ?`, before, sellerOf(ctx))
		return err
	})
	return len(list), err
}
