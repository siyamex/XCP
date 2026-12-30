package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Cancelled is an invoice nobody has to pay any more (the customer stopped renewing, or the admin withdrew it).
const Cancelled = "cancelled"

// Invoicing is when invoices are raised and what happens when they are not paid (ADR-0171).
type Invoicing struct {
	DaysBefore    int    `json:"days_before"`    // raise the renewal invoice this many days before the paid time ends; 0: only when the customer renews
	GraceDays     int    `json:"grace_days"`     // suspend this many days after the paid time ended (default 3)
	TerminateDays int    `json:"terminate_days"` // remove a suspended account this many days later; 0: never
	Bank          string `json:"bank"`           // bank transfer instructions; empty: no bank transfer
	LateFeeBP     int    `json:"late_fee_bp"`    // a fee of this part of the invoice (basis points) added once when it is late (ADR-0216); 0: none
	LateFeeDays   int    `json:"late_fee_days"`  // added this many days after the due date
	AutoCharge    bool   `json:"auto_charge"`    // Stripe checkouts save the card, and account invoices are charged to it (ADR-0222)
	// What invoices say (ADR-0237): the words for an invoice and an unpaid one, a prefix to the number, and text above and below.
	Title    string `json:"invoice_title"`
	Proforma string `json:"proforma_title"`
	Prefix   string `json:"number_prefix"`
	Header   string `json:"header"`
	Footer   string `json:"footer"`
}

var invoicePrefix = regexp.MustCompile(`^[A-Za-z0-9/_.-]{0,12}$`)

func cleanInvoicing(in Invoicing) (Invoicing, error) {
	in.Bank = strings.TrimSpace(in.Bank)
	in.Title, in.Proforma, in.Prefix = strings.TrimSpace(in.Title), strings.TrimSpace(in.Proforma), strings.TrimSpace(in.Prefix)
	in.Header, in.Footer = strings.TrimSpace(in.Header), strings.TrimSpace(in.Footer)
	switch {
	case !plainText(in.Title, 40) || !plainText(in.Proforma, 40) || strings.Contains(in.Title+in.Proforma, "\n"):
		return in, bad("invoicing", "the invoice titles are one line of up to 40 characters, without < or >")
	case !invoicePrefix.MatchString(in.Prefix):
		return in, bad("invoicing", "the number prefix is up to 12 letters, digits and / _ . -")
	case !plainText(in.Header, 1000) || !plainText(in.Footer, 2000):
		return in, bad("invoicing", "the header is up to 1000 and the footer up to 2000 characters, without < or >")
	case in.DaysBefore < 0 || in.DaysBefore > 60:
		return in, bad("invoicing", "raise invoices 0 to 60 days before")
	case in.GraceDays < 0 || in.GraceDays > 60:
		return in, bad("invoicing", "0 to 60 grace days")
	case in.TerminateDays < 0 || in.TerminateDays > 365:
		return in, bad("invoicing", "remove after 0 (never) to 365 days")
	case in.TerminateDays > 0 && in.TerminateDays < 7:
		return in, bad("invoicing", "remove accounts no sooner than 7 days after they are suspended")
	case in.LateFeeBP < 0 || in.LateFeeBP > 5000:
		return in, bad("invoicing", "a late fee of 0 to 50%")
	case in.LateFeeDays < 0 || in.LateFeeDays > 90:
		return in, bad("invoicing", "a late fee 0 to 90 days after the due date")
	case len(in.Bank) > 1000 || strings.ContainsAny(in.Bank, "<>"):
		return in, bad("invoicing", "bank instructions are up to 1000 characters, without < or >")
	}
	return in, nil
}

// grace is how many days an unpaid account stays up, by the settings.
func (s *Service) grace(ctx context.Context) int {
	st, err := s.stored(ctx)
	if err != nil || st.Invoicing == nil {
		return graceDays
	}
	return st.Invoicing.GraceDays
}

func (s *Service) invoicing(ctx context.Context) Invoicing {
	st, err := s.stored(ctx)
	if err != nil || st.Invoicing == nil {
		return Invoicing{GraceDays: graceDays}
	}
	return *st.Invoicing
}

// ---- reading an invoice ----

// Invoice is an order as its customer sees it, paid or not: a receipt once paid.
type Invoice struct {
	Receipt
	ID               string          `json:"id"`
	Status           string          `json:"status"` // awaiting_payment, paid, active, needs_attention, cancelled
	Created          time.Time       `json:"created_at"`
	DueAt            *time.Time      `json:"due_at,omitempty"`
	DueMinor         int64           `json:"due_minor"`  // still to pay: the total less credit and part payments
	PartMinor        int64           `json:"part_minor"` // paid in parts so far, not yet settling it (ADR-0216)
	Lines            []Line          `json:"lines"`
	Methods          []string        `json:"methods"` // how it can be paid now: stripe, paypal, bank
	BankInstructions string          `json:"bank_instructions,omitempty"`
	Title            string          `json:"title"`              // the store's words with the number: "Tax invoice INV-12", or the unpaid one's; empty: not set (ADR-0237)
	Header           string          `json:"header"`             // the store's text above the lines
	Footer           string          `json:"footer"`             // and below them
	Gateways         []GatewayOption `json:"gateways,omitempty"` // the store's own gateways among the methods, with their names
	RefundedMinor    int64           `json:"refunded_minor"`
	Payments         []Payment       `json:"payments"` // how it was paid, and each refund (ADR-0203)
}

// Line is one line of an invoice.
type Line struct {
	Description string `json:"description"`
	AmountMinor int64  `json:"amount_minor"` // list price of the line
}

// Invoice returns any order as an invoice; its id is the secret, as for the receipt.
func (s *Service) Invoice(ctx context.Context, id string) (Invoice, error) {
	ctx = s.byOrder(ctx, id)
	var x Invoice
	var created, paid, sj, buyer, lines string
	var due sql.NullString
	var number sql.NullInt64
	var price, net, tax sql.NullInt64
	err := s.db.R.QueryRowContext(ctx, `SELECT id, status, created_at, due_at, invoice_no, COALESCE(paid_at, ''), kind, package_name, domain, email, amount_minor, currency, seller, cycle,
		price_minor, net_minor, tax_minor, discount_minor, credit_minor, tax_name, tax_bp, reverse_charge, buyer, refunded_at IS NOT NULL, refunded_minor, method, lines, tax2_name, tax2_bp, tax2_minor, part_minor FROM orders WHERE id = ?`, id).
		Scan(&x.ID, &x.Status, &created, &due, &number, &paid, &x.Kind, &x.Package, &x.Domain, &x.Email, &x.AmountMinor, &x.Currency, &sj, &x.Cycle,
			&price, &net, &tax, &x.DiscountMinor, &x.CreditMinor, &x.TaxName, &x.TaxBP, &x.ReverseCharge, &buyer, &x.Refunded, &x.RefundedMinor, &x.Method, &lines, &x.Tax2Name, &x.Tax2BP, &x.Tax2Minor, &x.PartMinor)
	if errors.Is(err, sql.ErrNoRows) {
		return x, store.ErrNotFound
	}
	if err != nil {
		return x, err
	}
	x.Number = number.Int64
	if x.Created, err = store.ParseTime(created); err != nil {
		return x, err
	}
	if paid != "" {
		if x.Date, err = store.ParseTime(paid); err != nil {
			return x, err
		}
	}
	if due.Valid {
		t, err := store.ParseTime(due.String)
		if err != nil {
			return x, err
		}
		x.DueAt = &t
	}
	if sj == "" {
		sj = s.sellerJSON(ctx) // unpaid: who will bill it
	}
	_ = json.Unmarshal([]byte(sj), &x.Seller)
	if buyer != "" {
		var b Profile
		if json.Unmarshal([]byte(buyer), &b) == nil {
			x.Buyer = &b
		}
	}
	if tax.Valid {
		x.TaxMinor, x.NetMinor, x.PriceMinor = tax.Int64, net.Int64, price.Int64
	} else {
		bp := int64(x.Seller.TaxBP)
		x.TaxMinor = (x.AmountMinor*bp + (10000+bp)/2) / (10000 + bp)
		x.NetMinor = x.AmountMinor - x.TaxMinor
		x.PriceMinor, x.TaxName, x.TaxBP = x.AmountMinor, x.Seller.TaxName, x.Seller.TaxBP
	}
	if x.Payments, err = paymentsOf(ctx, s.db.R, x.ID); err != nil {
		return x, err
	}
	x.Lines = []Line{}
	if lines != "" {
		_ = json.Unmarshal([]byte(lines), &x.Lines)
	}
	if len(x.Lines) == 0 {
		x.Lines = []Line{{Description: describe(x.Kind, x.Package, x.Domain, x.Cycle), AmountMinor: x.PriceMinor}}
	}
	x.Methods = []string{}
	if x.Status == AwaitingPayment {
		x.DueMinor = x.AmountMinor - x.CreditMinor - x.PartMinor
		key, _, site, err := s.secrets(ctx)
		if err != nil {
			return x, err
		}
		if key != "" && site != "" {
			x.Methods = append(x.Methods, "stripe")
		}
		if s.paypalReady(ctx) && paypalPayable(x.DueMinor, x.Currency) {
			x.Methods = append(x.Methods, "paypal")
		}
		if st, err := s.stored(ctx); err == nil && site != "" {
			for _, g := range st.Gateways {
				x.Methods = append(x.Methods, g.ID)
				x.Gateways = append(x.Gateways, GatewayOption{ID: g.ID, Name: g.Name})
			}
		}
		if b := s.invoicing(ctx).Bank; b != "" {
			x.Methods = append(x.Methods, "bank")
			x.BankInstructions = b
		}
	}
	iv := s.invoicing(ctx)
	x.Header, x.Footer = iv.Header, iv.Footer
	x.Title = iv.Proforma // empty: the reader's own words (the PDF's, the page's translation)
	if x.Number > 0 {
		x.Title = ""
		if iv.Title != "" || iv.Prefix != "" {
			x.Title = firstNonEmpty(iv.Title, "Invoice") + " " + iv.Prefix + strconv.FormatInt(x.Number, 10)
		}
	}
	return x, nil
}

// otherWays reports whether an amount can be paid without Stripe: by PayPal, the store's own gateways or a bank transfer.
func (s *Service) otherWays(ctx context.Context, minor int64, cur string) bool {
	if (s.paypalReady(ctx) && paypalPayable(minor, cur)) || s.invoicing(ctx).Bank != "" {
		return true
	}
	st, _ := s.stored(ctx)
	return len(st.Gateways) > 0 && st.SiteURL != ""
}

// describe is the line of an order that has no lines of its own.
func describe(kind, pkg, domain, cycle string) string {
	period := ""
	if w := cycleWords[cycle]; w != "" {
		period = " (" + w + ")"
	}
	switch kind {
	case "renewal":
		return pkg + " hosting, renewal" + period
	case "domain":
		return "Domain registration: " + domain
	case "domain_renewal":
		return "Domain renewal: " + domain
	default:
		if domain != "" {
			return pkg + " hosting for " + domain + period
		}
		return pkg + period
	}
}

// PayInput chooses how to pay an invoice.
type PayInput struct {
	Method string `json:"method"` // stripe, paypal or one of the store's gateways
}

// Pay opens a payment page for an unpaid invoice; the id is the secret. A bank transfer needs no call: the invoice shows the instructions.
func (s *Service) Pay(ctx context.Context, c auth.Client, id string, in PayInput) (OrderResult, error) {
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	ctx = s.byOrder(ctx, id)
	inv, err := s.Invoice(ctx, id)
	if err != nil {
		return OrderResult{}, err
	}
	if inv.Status != AwaitingPayment {
		return OrderResult{}, apperr.NewConflict("not_awaiting_payment", "this invoice is not waiting for payment")
	}
	if !slices.Contains(inv.Methods, in.Method) || in.Method == "bank" {
		return OrderResult{}, bad("method", "pay by "+strings.Join(inv.Methods, " or "))
	}
	name := inv.Lines[0].Description
	// A payment made already, whose buyer did not come back, settles the invoice before a second page opens.
	if st, err := s.CheckGateways(ctx, c, id); err == nil && st != AwaitingPayment {
		return OrderResult{ID: id, Status: st}, nil
	}
	if slices.ContainsFunc(inv.Gateways, func(g GatewayOption) bool { return g.ID == in.Method }) {
		addr, err := s.openGateway(ctx, in.Method, id, inv.Email, name, inv.Currency, inv.DueMinor)
		if err != nil {
			return OrderResult{}, err
		}
		return OrderResult{ID: id, Status: AwaitingPayment, CheckoutURL: addr}, nil
	}
	if in.Method == "paypal" {
		addr, err := s.openPayPal(ctx, id, name, inv.Currency, inv.DueMinor)
		if err != nil {
			return OrderResult{}, err
		}
		return OrderResult{ID: id, Status: AwaitingPayment, CheckoutURL: addr}, nil
	}
	key, _, site, err := s.secrets(ctx)
	if err != nil {
		return OrderResult{}, err
	}
	addr, err := s.openCheckout(ctx, key, site, id, inv.Email, name, inv.Currency, inv.DueMinor)
	if err != nil {
		return OrderResult{}, err
	}
	if addr == "" { // the customer chose a card; the invoice still offers the other ways
		return OrderResult{}, apperr.NewConflict("payments_failed", "the card payment page could not be opened; pay by another way below or try again later")
	}
	return OrderResult{ID: id, Status: AwaitingPayment, CheckoutURL: addr}, nil
}

// payURL is where a customer opens an invoice.
func (s *Service) payURL(ctx context.Context, id string) string {
	ctx = s.byOrder(ctx, id)
	if _, _, site, err := s.secrets(ctx); err == nil && site != "" {
		return s.storeLink(ctx, site, "invoice="+id)
	}
	return ""
}

// CancelInvoice withdraws an unpaid invoice; credit used on it goes back to the account.
func (s *Service) CancelInvoice(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	if sellerOf(s.byOrder(ctx, id)) != sellerOf(ctx) {
		return store.ErrNotFound
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		n, err := s.cancelInvoice(ctx, tx, id, p.Login.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return apperr.NewConflict("not_awaiting_payment", "only an unpaid invoice can be cancelled")
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.invoice_cancel", id, nil))
	})
}

// cancelInvoice cancels one unpaid order and gives its credit back; it reports whether one was cancelled.
func (s *Service) cancelInvoice(ctx context.Context, tx *sql.Tx, id, actor string) (int64, error) {
	var account, cur string
	var credit, part int64
	err := tx.QueryRowContext(ctx, `SELECT account_id, currency, credit_minor, part_minor FROM orders WHERE id = ? AND status = ?`, id, AwaitingPayment).Scan(&account, &cur, &credit, &part)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, credit_minor = 0, part_minor = 0 WHERE id = ?`, Cancelled, id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE billable_items SET order_id = '' WHERE order_id = ?`, id); err != nil { // they wait for the next one
		return 0, err
	}
	if credit > 0 && account != "" {
		if err := s.ledger(ctx, tx, account, credit, cur, "Invoice cancelled: its credit returned", id, actor); err != nil {
			return 0, err
		}
	}
	if part > 0 { // part payments are only taken on an account's invoice, so there is an account to keep them
		if err := s.ledger(ctx, tx, account, part, cur, "Invoice cancelled: its part payments kept as credit", id, actor); err != nil {
			return 0, err
		}
	}
	return 1, nil
}

// cancelOpenRenewals cancels the account's unpaid renewal, upgrade and add-on invoices (the hosting stops renewing or is gone).
func (s *Service) cancelOpenRenewals(ctx context.Context, tx *sql.Tx, accountID, actor string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM orders WHERE account_id = ? AND kind IN ('renewal', 'upgrade', 'addon') AND status = ?`, accountID, AwaitingPayment)
	if err != nil {
		return err
	}
	var list []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		list = append(list, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range list {
		if _, err := s.cancelInvoice(ctx, tx, id, actor); err != nil {
			return err
		}
	}
	return nil
}

// ---- credit ----

// CreditEntry is one line of an account's credit.
type CreditEntry struct {
	ID          string    `json:"id"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Reason      string    `json:"reason"`
	OrderID     string    `json:"order_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Credit is an account's balance per currency and its history, newest first.
type Credit struct {
	Balance []Money       `json:"balance"`
	Entries []CreditEntry `json:"entries"`
}

func (s *Service) ledger(ctx context.Context, tx *sql.Tx, accountID string, amount int64, currency, reason, orderID, actor string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO credit_ledger (id, account_id, amount_minor, currency, reason, order_id, actor, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.New(), accountID, amount, strings.ToLower(currency), reason, orderID, actor, store.FormatTime(s.now()))
	return err
}

func balance(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID, currency string,
) (int64, error) {
	var b int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_minor), 0) FROM credit_ledger WHERE account_id = ? AND currency = ?`, accountID, strings.ToLower(currency)).Scan(&b)
	return b, err
}

func (s *Service) credit(ctx context.Context, accountID string) (Credit, error) {
	out := Credit{Balance: []Money{}, Entries: []CreditEntry{}}
	rows, err := s.db.R.QueryContext(ctx, `SELECT currency, SUM(amount_minor) FROM credit_ledger WHERE account_id = ? GROUP BY currency HAVING SUM(amount_minor) <> 0 ORDER BY currency`, accountID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var m Money
		if err := rows.Scan(&m.Currency, &m.AmountMinor); err != nil {
			rows.Close()
			return out, err
		}
		out.Balance = append(out.Balance, m)
	}
	rows.Close()
	rows, err = s.db.R.QueryContext(ctx, `SELECT id, amount_minor, currency, reason, order_id, created_at FROM credit_ledger WHERE account_id = ? ORDER BY created_at DESC, id DESC LIMIT 200`, accountID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var e CreditEntry
		var at string
		if err := rows.Scan(&e.ID, &e.AmountMinor, &e.Currency, &e.Reason, &e.OrderID, &at); err != nil {
			return out, err
		}
		if e.CreatedAt, err = store.ParseTime(at); err != nil {
			return out, err
		}
		out.Entries = append(out.Entries, e)
	}
	return out, rows.Err()
}

// AccountCredit is the admin's view of an account's credit.
func (s *Service) AccountCredit(ctx context.Context, p *auth.Principal, accountID string) (Credit, error) {
	if err := admin(p); err != nil {
		return Credit{}, err
	}
	return s.credit(ctx, accountID)
}

// CreditInput adds (or with a negative amount, takes away) credit.
type CreditInput struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Reason      string `json:"reason"`
}

// AddCredit is the admin giving an account credit (a goodwill gesture, a payment made outside the store) or taking it back.
func (s *Service) AddCredit(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in CreditInput) (Credit, error) {
	if err := admin(p); err != nil {
		return Credit{}, err
	}
	cur := strings.ToLower(strings.TrimSpace(in.Currency))
	reason := strings.TrimSpace(in.Reason)
	switch {
	case in.AmountMinor == 0 || in.AmountMinor > 100_000_000 || in.AmountMinor < -100_000_000:
		return Credit{}, bad("amount_minor", "an amount up to 1000000.00 either way, not 0")
	case !validCurrency(cur):
		return Credit{}, bad("currency", "a three-letter code with cents, such as usd or eur (currencies without cents, such as jpy, are not sold yet)")
	case reason == "" || len(reason) > 200:
		return Credit{}, bad("reason", "say why, in up to 200 characters")
	}
	if _, err := s.accts.Get(ctx, p, accountID); err != nil {
		return Credit{}, err
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		b, err := balance(ctx, tx, accountID, cur)
		if err != nil {
			return err
		}
		if b+in.AmountMinor < 0 {
			return bad("amount_minor", "the credit would fall below zero")
		}
		if err := s.ledger(ctx, tx, accountID, in.AmountMinor, cur, reason, "", p.Login.ID); err != nil {
			return err
		}
		e := event(c, p, "store.credit", accountID, map[string]any{"amount_minor": in.AmountMinor, "currency": cur, "reason": reason})
		e.TargetType = "account"
		return s.audit.RecordTx(ctx, tx, e)
	})
	if err != nil {
		return Credit{}, err
	}
	return s.credit(ctx, accountID)
}

// applyCredit uses the account's credit on an unpaid order, as much as there is; it reports what is still to pay.
func (s *Service) applyCredit(ctx context.Context, tx *sql.Tx, orderID string) (int64, error) {
	var account, cur, st string
	var amount, used, part int64
	if err := tx.QueryRowContext(ctx, `SELECT account_id, currency, amount_minor, credit_minor, part_minor, status FROM orders WHERE id = ?`, orderID).Scan(&account, &cur, &amount, &used, &part, &st); err != nil {
		return 0, err
	}
	due := amount - used - part
	if account == "" || st != AwaitingPayment || due <= 0 {
		return due, nil
	}
	b, err := balance(ctx, tx, account, cur)
	if err != nil || b <= 0 {
		return due, err
	}
	use := min(b, due)
	if err := s.ledger(ctx, tx, account, -use, cur, "Paid towards an invoice", orderID, "system"); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE orders SET credit_minor = credit_minor + ? WHERE id = ?`, use, orderID); err != nil {
		return 0, err
	}
	return due - use, nil
}

// creditAndSettle uses credit on an order and marks it paid when nothing is left to pay.
func (s *Service) creditAndSettle(ctx context.Context, c auth.Client, orderID string) error {
	var left int64
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		left, err = s.applyCredit(ctx, tx, orderID)
		return err
	}); err != nil {
		return err
	}
	if left == 0 {
		return s.markPaid(ctx, c, system, orderID, "", "", 0, "", "credit")
	}
	return nil
}

// UseMyCredit is the signed-in customer paying one of their invoices from their credit (all of it, or as much as the credit covers).
func (s *Service) UseMyCredit(ctx context.Context, c auth.Client, p *auth.Principal, orderID string) (Invoice, error) {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return Invoice{}, apperr.ErrForbidden
	}
	var account string
	if err := s.db.R.QueryRowContext(ctx, `SELECT account_id FROM orders WHERE id = ?`, orderID).Scan(&account); errors.Is(err, sql.ErrNoRows) || (err == nil && account != p.Login.AccountID) {
		return Invoice{}, store.ErrNotFound
	} else if err != nil {
		return Invoice{}, err
	}
	if err := s.creditAndSettle(ctx, c, orderID); err != nil {
		return Invoice{}, err
	}
	return s.Invoice(ctx, orderID)
}

// ---- the daily run ----

// issueInvoices raises the renewal invoice of each subscription whose paid time ends within the settings' days, once per period.
func (s *Service) issueInvoices(ctx context.Context, days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT account_id FROM subscriptions s WHERE cancelled = 0 AND paid_until < ? AND seller_id = ?
		AND NOT EXISTS (SELECT 1 FROM orders o WHERE o.account_id = s.account_id AND o.kind = 'renewal' AND o.status IN (?, ?))`,
		store.FormatTime(s.now().AddDate(0, 0, days)), sellerOf(ctx), AwaitingPayment, Paid)
	if err != nil {
		return 0, err
	}
	var list []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range list {
		sub, err := s.subscriptionWhere(ctx, `account_id = ?`, id)
		if err != nil {
			return 0, err
		}
		if _, err := s.raiseRenewal(ctx, auth.Client{RequestID: "invoices"}, sub, true); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// reminderStages are the reminders of an unpaid invoice, by days past its due date.
var reminderStages = []struct {
	name string
	days int
}{{"due", 0}, {"overdue1", 1}, {"overdue3", 3}, {"overdue7", 7}}

// remindInvoices writes about unpaid invoices on their due date and 1, 3 and 7 days after; only the latest stage reached, once.
func (s *Service) remindInvoices(ctx context.Context) (int, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, email, due_at, reminded, amount_minor - credit_minor - part_minor, currency FROM orders WHERE status = ? AND due_at IS NOT NULL AND due_at <= ? AND seller_id = ?`,
		AwaitingPayment, store.FormatTime(s.now()), sellerOf(ctx))
	if err != nil {
		return 0, err
	}
	type inv struct {
		id, email, due, reminded, cur string
		amount                        int64
	}
	var list []inv
	for rows.Next() {
		var x inv
		if err := rows.Scan(&x.id, &x.email, &x.due, &x.reminded, &x.amount, &x.cur); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sent := 0
	grace := s.grace(ctx)
	for _, x := range list {
		due, err := store.ParseTime(x.due)
		if err != nil {
			return sent, err
		}
		late := int(s.now().Sub(due).Hours() / 24)
		stage, done := "", slices.IndexFunc(reminderStages, func(st struct {
			name string
			days int
		},
		) bool {
			return st.name == x.reminded
		})
		for i, st := range reminderStages {
			if late >= st.days && i > done {
				stage = st.name
			}
		}
		if stage == "" {
			continue
		}
		subject, body := "Invoice due today", "Your invoice of "+money(x.amount, x.cur)+" is due today."
		if stage != "due" {
			subject, body = "Invoice overdue", fmt.Sprintf("Your invoice of %s was due on %s and is not paid yet.", money(x.amount, x.cur), due.Format("2 January 2006"))
		}
		body += "\n\nPay it at " + s.payURL(ctx, x.id) + fmt.Sprintf("\n\nHosting that is not paid %d days after its due date is suspended until it is.\n", grace)
		s.notify(ctx, x.email, "invoice_reminder", kv("invoice_id", x.id, "amount", money(x.amount, x.cur), "due", due.Format("2 January 2006"), "pay_url", s.payURL(ctx, x.id), "stage", stage), subject, body)
		if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET reminded = ? WHERE id = ?`, stage, x.id); err != nil {
			return sent, err
		}
		if stage != "due" {
			s.emit(ctx, "invoice.overdue", map[string]any{"order_id": x.id, "amount_minor": x.amount, "currency": x.cur, "due_at": due.UTC().Format(time.RFC3339), "days_late": late, "email": x.email})
		}
		sent++
	}
	return sent, nil
}

// money writes an amount for an email: "12.50 EUR".
func money(minor int64, cur string) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%s%d.%02d %s", sign, minor/100, minor%100, strings.ToUpper(cur))
}

// terminateLapsed removes accounts suspended for non-payment longer than the settings allow. Off unless the admin set a number of days.
func (s *Service) terminateLapsed(ctx context.Context, inv Invoicing) (int, error) {
	if inv.TerminateDays <= 0 {
		return 0, nil
	}
	before := s.now().AddDate(0, 0, -(inv.GraceDays + inv.TerminateDays))
	rows, err := s.db.R.QueryContext(ctx, `SELECT account_id, username, email FROM subscriptions WHERE state = 'suspended' AND paid_until < ? AND seller_id = ?`, store.FormatTime(before), sellerOf(ctx))
	if err != nil {
		return 0, err
	}
	type sub struct{ id, user, email string }
	var list []sub
	for rows.Next() {
		var x sub
		if err := rows.Scan(&x.id, &x.user, &x.email); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	owner, err := s.owner(ctx)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, x := range list {
		if _, err := s.accts.Terminate(ctx, auth.Client{RequestID: "renewals"}, owner, x.id, x.user); err != nil && !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("store: removing an unpaid account", "account", x.id, "error", err)
			continue
		}
		if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			if err := s.cancelOpenRenewals(ctx, tx, x.id, "system"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM subscriptions WHERE account_id = ?`, x.id)
			return err
		}); err != nil {
			return done, err
		}
		s.notify(ctx, x.email, "hosting_removed", kv("username", x.user), "Your hosting was removed", "Your hosting ("+x.user+") was suspended for non-payment and has now been removed, with its files, mail and databases.\n")
		done++
	}
	return done, nil
}
