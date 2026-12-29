package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ---- editing unpaid invoices, part payments and late fees (ADR-0216) ----

// EditInvoiceInput changes an unpaid invoice. A field left out keeps its value.
type EditInvoiceInput struct {
	Lines *[]Line    `json:"lines"`  // manual and renewal invoices only
	DueAt *time.Time `json:"due_at"` // any unpaid invoice
	// A new hosting order of one line (ADR-0236): another package or cycle, priced from the store, or its own price.
	PackageID  string `json:"package_id"`
	Cycle      string `json:"cycle"`
	PriceMinor *int64 `json:"price_minor"`
}

// editableLines are the kinds whose lines may be rewritten: the others are priced by what they set up.
var editableLines = []string{"manual", "renewal"}

func cleanLines(lines []Line) ([]Line, int64, error) {
	if len(lines) == 0 || len(lines) > 50 {
		return nil, 0, bad("lines", "1 to 50 lines")
	}
	var total int64
	out := make([]Line, len(lines))
	for i, l := range lines {
		l.Description = strings.TrimSpace(l.Description)
		if l.Description == "" || len(l.Description) > 200 || strings.ContainsAny(l.Description, "<>") {
			return nil, 0, bad("lines", "each line needs a description of up to 200 characters, without < or >")
		}
		if l.AmountMinor < -100_000_000 || l.AmountMinor > 100_000_000 {
			return nil, 0, bad("lines", "a line is up to 1000000.00 either way")
		}
		out[i] = l
		total += l.AmountMinor
	}
	if total <= 0 {
		return nil, 0, bad("lines", "the invoice must come to more than zero")
	}
	return out, total, nil
}

// unpaid is what an edit needs to know of an invoice.
type unpaid struct {
	kind, buyer, lines, cur, pkg, domain, cycle string
	price, discount, paid                       int64 // paid: from credit and in parts
}

func (s *Service) unpaidInvoice(ctx context.Context, id string) (unpaid, error) {
	var u unpaid
	var price sql.NullInt64
	err := s.db.R.QueryRowContext(ctx, `SELECT kind, buyer, lines, currency, package_name, domain, cycle, price_minor, discount_minor, credit_minor + part_minor, status
		FROM orders WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)).Scan(&u.kind, &u.buyer, &u.lines, &u.cur, &u.pkg, &u.domain, &u.cycle, &price, &u.discount, &u.paid, new(string))
	if errors.Is(err, sql.ErrNoRows) {
		return u, store.ErrNotFound
	}
	u.price = price.Int64
	return u, err
}

// linesOf is an invoice's lines: its own, or the one line it is described by.
func (u unpaid) linesOf() []Line {
	var out []Line
	if u.lines != "" {
		_ = json.Unmarshal([]byte(u.lines), &out)
	}
	if len(out) == 0 {
		out = []Line{{Description: describe(u.kind, u.pkg, u.domain, u.cycle), AmountMinor: u.price}}
	}
	return out
}

// reprice works out the invoice again from new lines, with its discount and its buyer's tax, and saves it while it is still unpaid.
// What the subscription renews at is kept first, so a late fee or a changed line is charged once, not every period.
func (s *Service) reprice(ctx context.Context, c auth.Client, p *auth.Principal, id string, u unpaid, lines []Line, total int64, action string, extra string) error {
	var buyer Profile
	if u.buyer != "" {
		_ = json.Unmarshal([]byte(u.buyer), &buyer)
	}
	ch, err := s.chargeFor(ctx, total, min(u.discount, total), buyer)
	if err != nil {
		return err
	}
	if ch.TotalMinor < u.paid {
		return bad("lines", "the invoice cannot come to less than what was already paid towards it ("+money(u.paid, u.cur)+")")
	}
	raw, _ := json.Marshal(lines)
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE orders SET lines = ?, `+extra+`recurring_minor = COALESCE(recurring_minor, price_minor) WHERE id = ? AND status = ? AND invoice_no IS NULL`, string(raw), id, AwaitingPayment) //nolint:gosec // G202: extra is a fixed column list from this file
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("not_awaiting_payment", "only an unpaid invoice can be changed")
		}
		if err := setCharge(ctx, tx, id, ch); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, id, map[string]any{"amount_minor": ch.TotalMinor}))
	})
}

// EditInvoice changes the lines or the due date of an unpaid invoice; the tax is worked out again.
func (s *Service) EditInvoice(ctx context.Context, c auth.Client, p *auth.Principal, id string, in EditInvoiceInput) (Invoice, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return Invoice{}, err
	}
	u, err := s.unpaidInvoice(ctx, id)
	if err != nil {
		return Invoice{}, err
	}
	if in.DueAt != nil {
		if in.DueAt.Before(s.now().AddDate(0, 0, -1)) || in.DueAt.After(s.now().AddDate(1, 0, 0)) {
			return Invoice{}, bad("due_at", "from today to a year ahead")
		}
		err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			// A new due date starts the reminders again.
			r, err := tx.ExecContext(ctx, `UPDATE orders SET due_at = ?, reminded = '' WHERE id = ? AND status = ? AND seller_id = ?`, store.FormatTime(in.DueAt.UTC()), id, AwaitingPayment, sellerOf(ctx))
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return apperr.NewConflict("not_awaiting_payment", "only an unpaid invoice can be changed")
			}
			return s.audit.RecordTx(ctx, tx, event(c, p, "store.invoice_due", id, map[string]any{"due_at": in.DueAt.UTC()}))
		})
		if err != nil {
			return Invoice{}, err
		}
	}
	if in.PackageID != "" || in.Cycle != "" || in.PriceMinor != nil {
		if err := s.modifyOrder(ctx, c, p, id, u, in); err != nil {
			return Invoice{}, err
		}
	}
	if in.Lines != nil {
		if !slices.Contains(editableLines, u.kind) {
			return Invoice{}, apperr.NewConflict("not_editable", "only the lines of a manual or renewal invoice can be changed")
		}
		lines, total, err := cleanLines(*in.Lines)
		if err != nil {
			return Invoice{}, err
		}
		if err := s.reprice(ctx, c, p, id, u, lines, total, "store.invoice_edit", ""); err != nil {
			return Invoice{}, err
		}
		if u.kind == "manual" {
			if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET package_name = ? WHERE id = ? AND status = ?`, truncate(lines[0].Description, 120), id, AwaitingPayment); err != nil {
				return Invoice{}, err
			}
		}
	}
	return s.Invoice(ctx, id)
}

// partPayment records money that pays part of an invoice; the invoice stays open for the rest.
func (s *Service) partPayment(ctx context.Context, c auth.Client, p *auth.Principal, id string, in MarkPaidInput) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var account, cur, st string
		var due int64
		if err := tx.QueryRowContext(ctx, `SELECT account_id, currency, status, amount_minor - credit_minor - part_minor FROM orders WHERE id = ?`, id).Scan(&account, &cur, &st, &due); err != nil {
			return err
		}
		switch {
		case account == "":
			return bad("amount_minor", "an order without an account is paid only in full")
		case st != AwaitingPayment:
			return apperr.NewConflict("not_awaiting_payment", "this order is not waiting for payment")
		case in.AmountMinor >= due:
			return bad("amount_minor", "a part payment is less than what is due")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET part_minor = part_minor + ? WHERE id = ?`, in.AmountMinor, id); err != nil {
			return err
		}
		if err := recordPayment(ctx, tx, id, sellerOf(ctx), payIn, in.Method, in.AmountMinor, cur, in.Reference, in.Note, p.Login.ID, store.FormatTime(s.now())); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.part_paid", id, map[string]any{"amount_minor": in.AmountMinor, "method": in.Method}))
	})
}

// lateFees adds the store's late fee, once, to each invoice that many days overdue.
func (s *Service) lateFees(ctx context.Context, inv Invoicing) (int, error) {
	if inv.LateFeeBP <= 0 {
		return 0, nil
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id FROM orders WHERE status = ? AND late_fee = 0 AND due_at IS NOT NULL AND due_at <= ? AND seller_id = ? AND invoice_no IS NULL`,
		AwaitingPayment, store.FormatTime(s.now().AddDate(0, 0, -inv.LateFeeDays)), sellerOf(ctx))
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
	n := 0
	for _, id := range list {
		u, err := s.unpaidInvoice(ctx, id)
		if err != nil {
			return n, err
		}
		lines := u.linesOf()
		var total int64
		for _, l := range lines {
			total += l.AmountMinor
		}
		fee := (total*int64(inv.LateFeeBP) + 5000) / 10000
		if fee <= 0 {
			continue
		}
		lines = append(lines, Line{Description: "Late payment fee", AmountMinor: fee})
		if err := s.reprice(ctx, auth.Client{RequestID: "invoices"}, system, id, u, lines, total+fee, "store.late_fee", "late_fee = 1, "); err != nil {
			var conflict *apperr.Conflict
			if errors.As(err, &conflict) {
				continue // paid or cancelled meanwhile
			}
			return n, err
		}
		n++
	}
	return n, nil
}

// modifyOrder moves an unpaid new hosting order to another package or cycle, or gives it its own price, and prices it again.
// Its Stripe page is dropped: one opened before would ask the old amount, so it is opened again when the customer pays.
func (s *Service) modifyOrder(ctx context.Context, c auth.Client, p *auth.Principal, id string, u unpaid, in EditInvoiceInput) error {
	var pkgID, cycle string
	if err := s.db.R.QueryRowContext(ctx, `SELECT package_id, cycle FROM orders WHERE id = ?`, id).Scan(&pkgID, &cycle); err != nil {
		return err
	}
	if u.kind != "new" || u.lines != "" {
		return apperr.NewConflict("not_modifiable", "only a new hosting order of one line can be changed; cancel an order with add-ons, a trial or a domain and place it again")
	}
	if in.PackageID == "" {
		in.PackageID = pkgID
	}
	if in.Cycle == "" {
		in.Cycle = cycle
	}
	pl, err := s.plans(ctx, false, in.PackageID)
	if err != nil {
		return err
	}
	if len(pl) == 0 {
		return bad("package_id", "a package with a price in this store")
	}
	plan := firstPlan(pl)
	if !strings.EqualFold(plan.Currency, u.cur) {
		return bad("package_id", "a package priced in "+strings.ToUpper(u.cur)+", the order's currency")
	}
	price, ok := priceFor(plan, in.Cycle)
	if !ok {
		return bad("cycle", "a billing cycle the package is sold on")
	}
	if in.PriceMinor != nil {
		if *in.PriceMinor < 0 || *in.PriceMinor > 100_000_000 {
			return bad("price_minor", "0 to 1000000.00")
		}
		price = *in.PriceMinor
	}
	var buyer Profile
	if u.buyer != "" {
		_ = json.Unmarshal([]byte(u.buyer), &buyer)
	}
	ch, err := s.chargeFor(ctx, price, min(u.discount, price), buyer)
	if err != nil {
		return err
	}
	if ch.TotalMinor < u.paid {
		return bad("price_minor", "the order cannot come to less than what was already paid towards it ("+money(u.paid, u.cur)+")")
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := execOne(ctx, tx, `UPDATE orders SET package_id = ?, package_name = ?, cycle = ?, recurring_minor = ?, stripe_session = '' WHERE id = ? AND status = ? AND kind = 'new' AND seller_id = ?`,
			plan.PackageID, plan.Name, in.Cycle, price, id, AwaitingPayment, sellerOf(ctx)); errors.Is(err, store.ErrNotFound) {
			return apperr.NewConflict("not_awaiting_payment", "only an unpaid order can be changed")
		} else if err != nil {
			return err
		}
		if err := setCharge(ctx, tx, id, ch); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.order_modify", id, map[string]any{"package_id": plan.PackageID, "cycle": in.Cycle, "price_minor": price, "amount_minor": ch.TotalMinor}))
	})
}
