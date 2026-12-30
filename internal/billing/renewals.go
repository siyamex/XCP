package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// JobRenewals suspends accounts whose subscription ran out, once a day.
const JobRenewals = "billing.renewals"

// graceDays is how long an account stays up after its paid time ended.
const graceDays = 3

// Schedule adds the daily check.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	if err := sched.Every("23 4 * * *", JobRenewals, struct{}{}); err != nil {
		return err
	}
	return sched.Every("*/10 * * * *", JobPayPalSweep, struct{}{})
}

// RenewInput names the subscription to pay for. The email must be the one of the order.
type RenewInput struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

// Renew opens a payment for the next period. It works for a suspended account too (its owner cannot sign in), so it is public and asks for the
// username and the order's email; a wrong pair gets the same answer as an unknown username.
func (s *Service) Renew(ctx context.Context, c auth.Client, in RenewInput) (OrderResult, error) {
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	user, email := strings.ToLower(strings.TrimSpace(in.Username)), strings.ToLower(strings.TrimSpace(in.Email))
	sub, err := s.subscriptionWhere(ctx, `username = ? AND email = ?`, user, email)
	if errors.Is(err, sql.ErrNoRows) || user == "" {
		return OrderResult{}, apperr.NewConflict("no_subscription", "no subscription matches this username and email")
	}
	if err != nil {
		return OrderResult{}, err
	}
	return s.startRenewal(ctx, c, sub)
}

// RenewMine is the signed-in customer renewing their own account (no email needed: they are logged in).
func (s *Service) RenewMine(ctx context.Context, c auth.Client, p *auth.Principal) (OrderResult, error) {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return OrderResult{}, apperr.ErrForbidden
	}
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	sub, err := s.subscriptionWhere(ctx, `account_id = ?`, p.Login.AccountID)
	if errors.Is(err, sql.ErrNoRows) {
		return OrderResult{}, apperr.NewConflict("no_subscription", "this account does not renew: nothing to pay")
	}
	if err != nil {
		return OrderResult{}, err
	}
	return s.startRenewal(ctx, c, sub)
}

type subRow struct {
	AccountID, Username, Email, Name, Currency, Cycle string
	Amount                                            int64
	PackageID, NextPackageID, Coupon, Seller          string
	NextCycle                                         string // the cycle the customer chose for the next renewal (ADR-0231)
}

func (s *Service) subscriptionWhere(ctx context.Context, where string, args ...any) (subRow, error) {
	var sub subRow
	err := s.db.R.QueryRowContext(ctx, `SELECT account_id, username, email, package_name, currency, cycle, amount_minor, package_id, next_package_id, coupon, seller_id, next_cycle FROM subscriptions WHERE `+where, args...).
		Scan(&sub.AccountID, &sub.Username, &sub.Email, &sub.Name, &sub.Currency, &sub.Cycle, &sub.Amount, &sub.PackageID, &sub.NextPackageID, &sub.Coupon, &sub.Seller, &sub.NextCycle)
	return sub, err
}

// startRenewal is a customer asking to pay the next period: the renewal invoice (the open one, or a new one), and its Stripe page when Stripe is set
// up. Without Stripe the store page shows the invoice's other ways to pay.
func (s *Service) startRenewal(ctx context.Context, c auth.Client, sub subRow) (OrderResult, error) {
	ctx = withSeller(ctx, sub.Seller)
	id, err := s.raiseRenewal(ctx, c, sub, false)
	if err != nil {
		return OrderResult{}, err
	}
	inv, err := s.Invoice(ctx, id)
	if err != nil {
		return OrderResult{}, err
	}
	if inv.Status != AwaitingPayment {
		return OrderResult{ID: id, Status: Paid}, nil
	}
	if !slices.Contains(inv.Methods, "stripe") {
		if len(inv.Methods) == 0 {
			return OrderResult{}, apperr.NewConflict("payments_off", "online payment is not set up yet")
		}
		return OrderResult{ID: id, Status: AwaitingPayment}, nil
	}
	return s.Pay(ctx, c, id, PayInput{Method: "stripe"})
}

// raiseRenewal returns the subscription's open renewal invoice, or makes one due when the paid time ends, with the account's credit used on it.
// issued says the daily run made it, which writes to the customer.
func (s *Service) raiseRenewal(ctx context.Context, c auth.Client, sub subRow, issued bool) (string, error) {
	ctx = withSeller(ctx, sub.Seller)
	var open string
	err := s.db.R.QueryRowContext(ctx, `SELECT id FROM orders WHERE account_id = ? AND kind = 'renewal' AND status = ? ORDER BY created_at DESC LIMIT 1`, sub.AccountID, AwaitingPayment).Scan(&open)
	if err == nil {
		return open, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if sub.NextPackageID != "" { // the customer chose another package from this renewal on: it is charged at that package's price
		if pl, err := s.plans(ctx, true, sub.NextPackageID); err == nil && len(pl) == 1 && pl[0].Cycle != "once" {
			price, ok := priceFor(pl[0], sub.Cycle) // the same cycle when the new package has it, else its default
			cycle := sub.Cycle
			if !ok {
				price, cycle = pl[0].PriceMinor, pl[0].Cycle
			}
			sub.PackageID, sub.Name, sub.Amount, sub.Currency, sub.Cycle = pl[0].PackageID, pl[0].Name, price, pl[0].Currency, cycle
		}
	}
	if sub.NextCycle != "" && sub.NextCycle != sub.Cycle { // the customer chose another cycle: that cycle's price of the package (ADR-0231)
		if pl, err := s.plans(ctx, true, sub.PackageID); err == nil && len(pl) == 1 {
			if price, ok := priceFor(pl[0], sub.NextCycle); ok {
				sub.Amount, sub.Cycle, sub.Currency = price, sub.NextCycle, pl[0].Currency
			}
		}
	}
	buyer, err := profileOf(ctx, s.db.R, sub.AccountID)
	if err != nil {
		return "", err
	}
	discount, err := s.renewalDiscount(ctx, sub)
	if err != nil {
		return "", err
	}
	discount += s.groupDiscount(ctx, sub.AccountID, sub.Amount, discount) // ADR-0231
	items, err := s.items(ctx, sub.AccountID, true, sub.Currency)         // ADR-0255
	if err != nil {
		return "", err
	}
	extra, extraMinor := itemLines(items)
	ch, err := s.chargeFor(ctx, sub.Amount+extraMinor, discount, buyer)
	if err != nil {
		return "", err
	}
	var open1h int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = ? AND created_at > ?`, AwaitingPayment, store.FormatTime(s.now().Add(-time.Hour))).Scan(&open1h); err != nil {
		return "", err
	}
	if !issued && open1h >= maxOpenOrders {
		return "", apperr.NewConflict("busy", "too many orders are open right now; try again later")
	}
	var until string
	if err := s.db.R.QueryRowContext(ctx, `SELECT paid_until FROM subscriptions WHERE account_id = ?`, sub.AccountID).Scan(&until); err != nil {
		return "", err
	}
	due := until
	if t, err := store.ParseTime(until); err == nil && t.Before(s.now()) {
		due = store.FormatTime(s.now()) // already late: due now
	}
	// The line names the period it pays for, from the end of the paid time (or today, when that is past).
	from := s.now()
	if t, err := store.ParseTime(until); err == nil && t.After(from) {
		from = t
	}
	lines, _ := json.Marshal(append([]Line{{Description: describe("renewal", sub.Name, "", sub.Cycle) + ", " + from.Format("2 Jan 2006") + " to " + addCycle(from, sub.Cycle).Format("2 Jan 2006"), AmountMinor: sub.Amount}}, extra...))
	id := ids.New()
	var left int64
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		// Asked again in the write transaction, which SQLite runs one at a time: the daily run and the customer's "Renew now" at the
		// same moment both found none above, and only one may make it (B4).
		switch err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE account_id = ? AND kind = 'renewal' AND status = ? LIMIT 1`, sub.AccountID, AwaitingPayment).Scan(&open); {
		case err == nil:
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, account_id, buyer, due_at, coupon, seller_id, lines, recurring_minor)
			VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, 'renewal', ?, ?, ?, ?, ?, ?, ?)`, id, sub.PackageID, sub.Name, sub.Email, sub.Username, ch.TotalMinor, sub.Currency, AwaitingPayment,
			store.FormatTime(s.now()), sub.Cycle, sub.AccountID, profileJSON(buyer.onInvoice()), due, sub.Coupon, sub.Seller, string(lines), sub.Amount); err != nil {
			return err
		}
		if err := claimItems(ctx, tx, id, items); err != nil {
			return err
		}
		if err := setCharge(ctx, tx, id, ch); err != nil {
			return err
		}
		if left, err = s.applyCredit(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, "store.renewal", id, map[string]any{"account_id": sub.AccountID, "amount_minor": ch.TotalMinor}))
	})
	if err != nil || open != "" {
		return open, err
	}
	if left == 0 {
		method := "credit"
		if ch.TotalMinor == 0 {
			method = "free"
		}
		return id, s.markPaid(ctx, c, system, id, "", "", 0, "", method)
	}
	if issued {
		d, _ := store.ParseTime(due)
		s.notify(ctx, sub.Email, "renewal_invoice", kv("invoice_id", id, "package", sub.Name, "username", sub.Username, "amount", money(left, sub.Currency), "due", d.Format("2 January 2006"), "pay_url", s.payURL(ctx, id)), "New invoice: "+sub.Name+" hosting", "Your invoice for the next period of your "+sub.Name+" hosting ("+sub.Username+") is ready: "+
			money(left, sub.Currency)+", due on "+d.Format("2 January 2006")+".\n\nView and pay it at "+s.payURL(ctx, id)+"\n")
	}
	return id, nil
}

// MyBilling is what a customer sees of their own billing.
type MyBilling struct {
	Subscription *Subscription `json:"subscription,omitempty"`
	Receipts     []MyReceipt   `json:"receipts"`
	Invoices     []Invoice     `json:"invoices"` // unpaid, the oldest first (ADR-0171)
	Credit       []Money       `json:"credit"`   // the account's credit, per currency
	Pending      []Item        `json:"pending"`  // goes on the next invoice (ADR-0255)
	Store        string        `json:"store"`    // the reseller whose store bills the account (its username), or "" for the admins' store
}

// MyReceipt is one paid order of the account; its order id opens the receipt on the store page.
type MyReceipt struct {
	OrderID     string    `json:"order_id"`
	Number      int64     `json:"number"`
	Date        time.Time `json:"date"`
	Kind        string    `json:"kind"`
	Package     string    `json:"package"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Refunded    bool      `json:"refunded"`
}

// Billing returns the signed-in customer's subscription and receipts; an account that was never sold here gets nothing.
func (s *Service) Billing(ctx context.Context, p *auth.Principal) (MyBilling, error) {
	out := MyBilling{Receipts: []MyReceipt{}, Invoices: []Invoice{}, Credit: []Money{}, Pending: []Item{}}
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return out, apperr.ErrForbidden
	}
	ctx = s.byAccount(ctx, p.Login.AccountID)
	out.Store = s.sellerName(ctx)
	var err error
	if out.Pending, err = s.items(ctx, p.Login.AccountID, true, ""); err != nil {
		return out, err
	}
	var sub Subscription
	var until string
	err = s.db.R.QueryRowContext(ctx, `SELECT account_id, username, email, package_name, amount_minor, currency, cycle, paid_until, state, cancelled, package_id, next_package_id, next_cycle FROM subscriptions WHERE account_id = ?`, p.Login.AccountID).
		Scan(&sub.AccountID, &sub.Username, &sub.Email, &sub.Package, &sub.AmountMinor, &sub.Currency, &sub.Cycle, &until, &sub.State, &sub.Cancelled, &sub.PackageID, &sub.NextPackageID, &sub.NextCycle)
	switch {
	case err == nil:
		if sub.PaidUntil, err = store.ParseTime(until); err != nil {
			return out, err
		}
		out.Subscription = &sub
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, invoice_no, paid_at, kind, package_name, amount_minor, currency, refunded_at IS NOT NULL FROM orders
		WHERE account_id = ? AND invoice_no IS NOT NULL ORDER BY invoice_no DESC LIMIT 100`, p.Login.AccountID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x MyReceipt
		var paid string
		if err := rows.Scan(&x.OrderID, &x.Number, &paid, &x.Kind, &x.Package, &x.AmountMinor, &x.Currency, &x.Refunded); err != nil {
			return out, err
		}
		if x.Date, err = store.ParseTime(paid); err != nil {
			return out, err
		}
		out.Receipts = append(out.Receipts, x)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	cr, err := s.credit(ctx, p.Login.AccountID)
	if err != nil {
		return out, err
	}
	out.Credit = cr.Balance
	open, err := s.db.R.QueryContext(ctx, `SELECT id FROM orders WHERE account_id = ? AND status = ? ORDER BY created_at`, p.Login.AccountID, AwaitingPayment)
	if err != nil {
		return out, err
	}
	var list []string
	for open.Next() {
		var id string
		if err := open.Scan(&id); err != nil {
			open.Close()
			return out, err
		}
		list = append(list, id)
	}
	open.Close()
	for _, id := range list {
		inv, err := s.Invoice(ctx, id)
		if err != nil {
			return out, err
		}
		out.Invoices = append(out.Invoices, inv)
	}
	return out, open.Err()
}

// renewed adds a period to the subscription and lets a suspended account back in, once: the order turns active in the same transaction.
func (s *Service) renewed(ctx context.Context, owner *auth.Principal, orderID, accountID string, r jobs.Reporter) error {
	var state, until, curPackage string
	err := s.db.R.QueryRowContext(ctx, `SELECT state, paid_until, package_id FROM subscriptions WHERE account_id = ?`, accountID).Scan(&state, &until, &curPackage)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.Permanent(s.attentionErr(ctx, orderID, "the subscription is gone (the account was removed?)"))
	}
	if err != nil {
		return err
	}
	// What was paid for decides the next period: its cycle and price, and its package when the customer chose another one.
	var pkg, name, cycle, cur string
	var amount int64
	if err := s.db.R.QueryRowContext(ctx, `SELECT package_id, package_name, cycle, COALESCE(recurring_minor, price_minor, amount_minor), currency FROM orders WHERE id = ?`, orderID).Scan(&pkg, &name, &cycle, &amount, &cur); err != nil {
		return err
	}
	if state == "suspended" {
		if _, err := s.accts.Unsuspend(ctx, auth.Client{RequestID: "order-" + orderID}, owner, accountID); err != nil {
			var inv *validate.Error
			var conflict *apperr.Conflict
			if !errors.As(err, &inv) && !errors.As(err, &conflict) {
				return err // temporary
			}
			r.Logf("the account was not suspended: %v", err) // an admin already lifted it
		}
	}
	from := s.now()
	if t, err := store.ParseTime(until); err == nil && t.After(from) {
		from = t // paying early does not lose the days left
	}
	var to string
	_ = s.db.R.QueryRowContext(ctx, `SELECT email FROM subscriptions WHERE account_id = ?`, accountID).Scan(&to)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET paid_until = ?, state = 'active', cancelled = 0, cycle = ?, amount_minor = ?, currency = ?, package_name = ?,
			package_id = CASE WHEN ? <> '' THEN ? ELSE package_id END, next_package_id = '', next_cycle = '' WHERE account_id = ?`,
			store.FormatTime(addCycle(from, cycle)), cycle, amount, cur, name, pkg, pkg, accountID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '' WHERE id = ?`, Active, orderID)
		return err
	})
	if err != nil {
		return err
	}
	if pkg != "" && pkg != curPackage { // the paid-for package differs: move the account to it, the period is paid either way
		if why := s.movePackage(ctx, owner, accountID, pkg); why != "" {
			r.Logf("the package change failed: %s", why)
			_, _ = s.db.W.ExecContext(ctx, `UPDATE orders SET detail = ? WHERE id = ?`, "Paid and renewed, but the account could not be moved to the new package: "+why, orderID)
		}
	}
	s.notify(ctx, to, "renewal_received", kv("invoice_id", orderID, "until", addCycle(from, cycle).Format("2 January 2006")), "Renewal received", "Thank you: your hosting is paid until "+addCycle(from, cycle).Format("2 January 2006")+".\n")
	return nil
}

// movePackage puts the account on another package, keeping its email and PHP version; it returns why it could not, or "".
func (s *Service) movePackage(ctx context.Context, owner *auth.Principal, accountID, pkg string) string {
	cur, err := s.accts.Get(ctx, owner, accountID)
	if err != nil {
		return err.Error()
	}
	if _, err := s.accts.Update(ctx, auth.Client{RequestID: "renewal"}, owner, accountID, accounts.UpdateInput{PackageID: pkg, Email: cur.Email, PHPVersion: cur.PHPVersion}); err != nil {
		return err.Error()
	}
	return ""
}

// SetNextPlan lets a signed-in customer choose the package they move to at the next renewal ("" takes the choice back). Nothing changes now: no
// proration, no extra charge; the renewal is charged at the new package's price and the account moves when it is paid.
func (s *Service) SetNextPlan(ctx context.Context, c auth.Client, p *auth.Principal, packageID, cycle string) error {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return apperr.ErrForbidden
	}
	ctx = s.byAccount(ctx, p.Login.AccountID)
	var cur, curCycle string
	if err := s.db.R.QueryRowContext(ctx, `SELECT package_id, cycle FROM subscriptions WHERE account_id = ?`, p.Login.AccountID).Scan(&cur, &curCycle); errors.Is(err, sql.ErrNoRows) {
		return apperr.NewConflict("no_subscription", "this account does not renew: there is nothing to change")
	} else if err != nil {
		return err
	}
	if packageID != "" {
		pl, err := s.plans(ctx, true, packageID)
		if err != nil {
			return err
		}
		switch {
		case len(pl) == 0:
			return bad("package_id", "this package is not for sale")
		case pl[0].Cycle == "once":
			return bad("package_id", "this package is paid once and cannot be moved to")
		case packageID == cur:
			packageID = "" // choosing the package it is on is the same as no change
		}
	}
	if cycle == curCycle {
		cycle = ""
	}
	if cycle != "" { // ADR-0231: another cycle of the current package (a new package takes its own cycle)
		if packageID != "" {
			return bad("cycle", "choose a new package or a new billing cycle, not both")
		}
		pl, err := s.plans(ctx, true, cur)
		if err != nil {
			return err
		}
		if _, ok := priceFor(firstPlan(pl), cycle); !ok || cycle == "once" {
			return bad("cycle", "your package is not sold on that cycle")
		}
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET next_package_id = ?, next_cycle = ? WHERE account_id = ?`, packageID, cycle, p.Login.AccountID); err != nil {
			return err
		}
		e := event(c, p, "store.next_plan", p.Login.AccountID, map[string]any{"package_id": packageID, "cycle": cycle})
		e.TargetType = "subscription"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// renewalsJob runs the day's billing for every store: the admins' and each reseller's with customers, by that store's settings.
func (s *Service) renewalsJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT '' UNION SELECT seller_id FROM subscriptions UNION SELECT seller_id FROM orders WHERE status = ?`, AwaitingPayment)
	if err != nil {
		return nil, err
	}
	var sellers []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		sellers = append(sellers, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.syncRates(ctx); err != nil { // a failed look keeps yesterday's rates
		r.Logf("exchange rates: %v", err)
	}
	total := map[string]int{}
	var errs []error
	for _, id := range sellers { // one store failing (a reseller removed, say) does not stop the others
		got, err := s.renewalsFor(withSeller(ctx, id), r)
		if err != nil {
			r.Logf("store %q: %v", id, err)
			errs = append(errs, err)
		}
		for k, v := range got {
			total[k] += v
		}
	}
	return total, errors.Join(errs...)
}

// renewalsFor is one store's day: invoices, suspensions of the accounts past their paid time and the grace days, reminders and removals.
func (s *Service) renewalsFor(ctx context.Context, r jobs.Reporter) (map[string]int, error) {
	inv := s.invoicing(ctx)
	if err := s.overRun(ctx, r); err != nil {
		r.Logf("traffic over the limit: %v", err) // tried again tomorrow
	}
	issued, err := s.issueInvoices(ctx, inv.DaysBefore)
	if err != nil {
		return nil, err
	}
	extras, err := s.itemRun(ctx, r)
	if err != nil {
		return nil, err
	}
	issued += extras
	if sellerOf(ctx) == "" { // add-ons and domains are sold by the admins' store only
		addons, err := s.addonRun(ctx, inv)
		if err != nil {
			return nil, err
		}
		issued += addons
		domains, err := s.domainRenewals(ctx, r)
		if err != nil {
			return nil, err
		}
		issued += domains
	}
	charged, err := s.autoCharge(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT account_id FROM subscriptions WHERE state = 'active' AND seller_id = ? AND paid_until < CASE cancelled WHEN 1 THEN ? ELSE ? END`, sellerOf(ctx), store.FormatTime(s.now()), store.FormatTime(s.now().AddDate(0, 0, -inv.GraceDays)))
	if err != nil {
		return nil, err
	}
	var due []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	done, failed := 0, 0
	for _, id := range due {
		_, err := s.accts.Suspend(ctx, auth.Client{RequestID: "renewals"}, owner, id, "Not renewed: pay the renewal at the store page to continue.")
		var conflict *apperr.Conflict
		var inv *validate.Error
		switch {
		case errors.Is(err, store.ErrNotFound):
			_, err = s.db.W.ExecContext(ctx, `DELETE FROM subscriptions WHERE account_id = ?`, id) // the account is gone
		case errors.As(err, &conflict) || errors.As(err, &inv):
			r.Logf("account %s: %v", id, err) // suspended by an admin already, or busy: left as it is, so a payment never lifts an admin's suspension
			err = nil
		case err != nil:
			// B11: an account that cannot be suspended now (its node is offline, say) is noted for the alerts, and the run goes on.
			r.Logf("account %s: could not suspend: %v", id, err)
			failed++
			_, err = s.db.W.ExecContext(ctx, `UPDATE subscriptions SET suspend_error = ? WHERE account_id = ?`, err.Error(), id)
		default:
			_, err = s.db.W.ExecContext(ctx, `UPDATE subscriptions SET state = 'suspended', suspend_error = '' WHERE account_id = ?`, id)
			var to string
			var ended bool
			_ = s.db.R.QueryRowContext(ctx, `SELECT email, cancelled FROM subscriptions WHERE account_id = ?`, id).Scan(&to, &ended)
			if ended {
				s.notify(ctx, to, "hosting_ended", kv("store_url", s.storeURL(ctx)), "Your hosting has ended", "As you asked, your hosting was not renewed and has now been suspended.\n\nChanged your mind? Renew at "+s.storeURL(ctx)+" with your username and this email address, and it is switched on again.\n")
			} else {
				s.notify(ctx, to, "hosting_suspended", kv("store_url", s.storeURL(ctx)), "Your hosting was suspended", "Your hosting was suspended because the renewal was not paid.\n\nPay at "+s.storeURL(ctx)+" with your username and this email address, and it is switched on again.\n")
			}
			done++
		}
		if err != nil {
			return nil, err
		}
	}
	reminded := 0
	if inv.DaysBefore == 0 { // no early invoices: the reminder before the end is the only one
		if reminded, err = s.remind(ctx); err != nil {
			return nil, err
		}
	}
	fees, err := s.lateFees(ctx, inv)
	if err != nil {
		return nil, err
	}
	nudged, err := s.remindInvoices(ctx)
	if err != nil {
		return nil, err
	}
	removed, err := s.terminateLapsed(ctx, inv)
	if err != nil {
		return nil, err
	}
	retired, err := s.retire(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]int{"issued": issued, "suspended": done, "suspend_failed": failed, "reminded": reminded + nudged, "removed": removed, "late_fees": fees, "anonymised": retired, "charged": charged}, nil
}

// renewHint is the sentence about renewing in an email; "" for a package that is paid once.
func (s *Service) renewHint(ctx context.Context, cycle string) string {
	if cycle == "once" || cycle == "" {
		return ""
	}
	return "\nThis hosting renews every " + cycleWords[cycle] + ". Renew at " + s.storeURL(ctx) + " with your username and this email address.\n"
}

// remind writes once per period to customers whose paid time ends within a week.
func (s *Service) remind(ctx context.Context) (int, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT account_id, username, email, package_name, paid_until, cycle FROM subscriptions
		WHERE state = 'active' AND paid_until < ? AND cancelled = 0 AND reminded <> paid_until AND seller_id = ?`, store.FormatTime(s.now().AddDate(0, 0, 7)), sellerOf(ctx))
	if err != nil {
		return 0, err
	}
	type due struct{ id, user, email, pkg, until, cycle string }
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.user, &d.email, &d.pkg, &d.until, &d.cycle); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, d := range list {
		t, _ := store.ParseTime(d.until)
		s.notify(ctx, d.email, "renews_soon", kv("package", d.pkg, "username", d.user, "until", t.Format("2 January 2006"), "store_url", s.storeURL(ctx)), "Your hosting renews soon", "Your "+d.pkg+" hosting ("+d.user+") is paid until "+t.Format("2 January 2006")+".\n\nPay the next period at "+s.storeURL(ctx)+" with your username and this email address. If it is not paid "+strconv.Itoa(s.grace(ctx))+" days after that date, the account is suspended until it is.\n")
		if _, err := s.db.W.ExecContext(ctx, `UPDATE subscriptions SET reminded = ? WHERE account_id = ?`, d.until, d.id); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// limit allows 20 order or renewal requests per client address in ten minutes (the public form, so guessing usernames and emails is slow too).
func (s *Service) limit(c auth.Client) error {
	if ok, wait := s.lim.Allowed(c.IP); !ok {
		return &auth.RateLimitedError{RetryAfter: wait}
	}
	s.lim.Fail(c.IP)
	return nil
}

// Subscription is one renewing account as the admin sees it.
type Subscription struct {
	AccountID     string    `json:"account_id"`
	Username      string    `json:"username"`
	Email         string    `json:"email"`
	Package       string    `json:"package"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	Cycle         string    `json:"cycle"`
	PaidUntil     time.Time `json:"paid_until"`
	State         string    `json:"state"`
	Cancelled     bool      `json:"cancelled"` // stops at the end of the paid time, with no grace days
	PackageID     string    `json:"package_id"`
	NextPackageID string    `json:"next_package_id"` // the package the customer chose for the next renewal, or empty
	NextCycle     string    `json:"next_cycle"`      // the cycle chosen for the next renewal, or empty (ADR-0231)
}

// Subscriptions lists them, the soonest to end first.
func (s *Service) Subscriptions(ctx context.Context, p *auth.Principal) ([]Subscription, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT account_id, username, email, package_name, amount_minor, currency, cycle, paid_until, state, cancelled, package_id, next_package_id, next_cycle FROM subscriptions WHERE seller_id = ? ORDER BY paid_until, username`, sellerOf(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		var x Subscription
		var until string
		if err := rows.Scan(&x.AccountID, &x.Username, &x.Email, &x.Package, &x.AmountMinor, &x.Currency, &x.Cycle, &until, &x.State, &x.Cancelled, &x.PackageID, &x.NextPackageID, &x.NextCycle); err != nil {
			return nil, err
		}
		if x.PaidUntil, err = store.ParseTime(until); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SetPaidUntil moves the end of the paid time (a gift, a bank transfer for longer, a mistake). A suspended account is let back in when the new
// date is in the future.
func (s *Service) SetPaidUntil(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, until time.Time) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	if until.Before(s.now().AddDate(-1, 0, 0)) || until.After(s.now().AddDate(10, 0, 0)) {
		return bad("paid_until", "a date from one year ago to ten years ahead")
	}
	var state string
	if err := s.db.R.QueryRowContext(ctx, `SELECT state FROM subscriptions WHERE account_id = ? AND seller_id = ?`, accountID, sellerOf(ctx)).Scan(&state); errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	} else if err != nil {
		return err
	}
	if state == "suspended" && until.After(s.now()) {
		if _, err := s.accts.Unsuspend(ctx, c, p, accountID); err != nil {
			return err
		}
		state = "active"
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET paid_until = ?, state = ? WHERE account_id = ?`, store.FormatTime(until), state, accountID); err != nil {
			return err
		}
		e := event(c, p, "store.paid_until", accountID, map[string]any{"paid_until": until})
		e.TargetType = "subscription"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// CancelSubscription ends the renewing: the account stays as it is and is never suspended for non-payment again. It does not suspend or remove it.
func (s *Service) CancelSubscription(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM subscriptions WHERE account_id = ? AND seller_id = ?`, accountID, sellerOf(ctx))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		if err := s.cancelOpenRenewals(ctx, tx, accountID, p.Login.ID); err != nil {
			return err
		}
		e := event(c, p, "store.cancel", accountID, nil)
		e.TargetType = "subscription"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// Receipt is what a customer may keep: proof of one payment, with the seller, the buyer and the tax (ADR-0131, ADR-0170).
type Receipt struct {
	Number        int64     `json:"number"`
	Date          time.Time `json:"date"`
	Kind          string    `json:"kind"`
	Package       string    `json:"package"`
	Domain        string    `json:"domain,omitempty"`
	Email         string    `json:"email"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
	Seller        Seller    `json:"seller"`
	TaxMinor      int64     `json:"tax_minor"` // the part of the amount that is tax; 0 when none is charged
	NetMinor      int64     `json:"net_minor"`
	Cycle         string    `json:"cycle"`
	PriceMinor    int64     `json:"price_minor"`
	DiscountMinor int64     `json:"discount_minor"`
	CreditMinor   int64     `json:"credit_minor"` // paid from the account's credit
	TaxName       string    `json:"tax_name"`
	TaxBP         int       `json:"tax_bp"`
	ReverseCharge bool      `json:"reverse_charge"`      // no tax: the buyer accounts for it (EU)
	Tax2Name      string    `json:"tax2_name,omitempty"` // a second tax, part of tax_minor (ADR-0212)
	Tax2BP        int       `json:"tax2_bp,omitempty"`
	Tax2Minor     int64     `json:"tax2_minor,omitempty"`
	Buyer         *Profile  `json:"buyer,omitempty"`
	Refunded      bool      `json:"refunded"`
	Method        string    `json:"method"`
}

// Receipt returns the receipt of a paid order; the order id is the secret, as for its status.
func (s *Service) Receipt(ctx context.Context, id string) (Receipt, error) {
	var x Receipt
	var paid, sj, buyer string
	var price, net, tax sql.NullInt64
	err := s.db.R.QueryRowContext(ctx, `SELECT invoice_no, paid_at, kind, package_name, domain, email, amount_minor, currency, seller, cycle, price_minor, net_minor, tax_minor,
		discount_minor, credit_minor, tax_name, tax_bp, reverse_charge, buyer, refunded_at IS NOT NULL, method, tax2_name, tax2_bp, tax2_minor FROM orders WHERE id = ? AND invoice_no IS NOT NULL`, id).
		Scan(&x.Number, &paid, &x.Kind, &x.Package, &x.Domain, &x.Email, &x.AmountMinor, &x.Currency, &sj, &x.Cycle, &price, &net, &tax,
			&x.DiscountMinor, &x.CreditMinor, &x.TaxName, &x.TaxBP, &x.ReverseCharge, &buyer, &x.Refunded, &x.Method, &x.Tax2Name, &x.Tax2BP, &x.Tax2Minor)
	if errors.Is(err, sql.ErrNoRows) {
		return x, store.ErrNotFound
	}
	if err != nil {
		return x, err
	}
	if sj != "" {
		_ = json.Unmarshal([]byte(sj), &x.Seller)
	}
	if buyer != "" {
		var b Profile
		if json.Unmarshal([]byte(buyer), &b) == nil {
			x.Buyer = &b
		}
	}
	if tax.Valid { // split when the order was made
		x.TaxMinor, x.NetMinor, x.PriceMinor = tax.Int64, net.Int64, price.Int64
	} else { // an order from before ADR-0170: the seller's one rate, included in the price
		bp := int64(x.Seller.TaxBP)
		x.TaxMinor = (x.AmountMinor*bp + (10000+bp)/2) / (10000 + bp)
		x.NetMinor = x.AmountMinor - x.TaxMinor
		x.PriceMinor, x.TaxName, x.TaxBP = x.AmountMinor, x.Seller.TaxName, x.Seller.TaxBP
	}
	x.Date, err = store.ParseTime(paid)
	return x, err
}

// Seller is who the receipt is from and the tax the prices include.
type Seller struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	TaxID   string `json:"tax_id"`
	TaxName string `json:"tax_name"` // VAT, GST, ...
	TaxBP   int    `json:"tax_bp"`   // the rate in basis points: 2000 = 20%. Prices include it.
}

func cleanSeller(x Seller) (Seller, error) {
	x.Name, x.Address, x.TaxID, x.TaxName = strings.TrimSpace(x.Name), strings.TrimSpace(x.Address), strings.TrimSpace(x.TaxID), strings.TrimSpace(x.TaxName)
	switch {
	case len(x.Name) > 120 || len(x.TaxID) > 60 || len(x.TaxName) > 20:
		return x, bad("seller", "name up to 120, tax number up to 60 and tax name up to 20 characters")
	case len(x.Address) > 400:
		return x, bad("seller", "address up to 400 characters")
	case x.TaxBP < 0 || x.TaxBP > 10000:
		return x, bad("seller", "the tax rate is 0 to 100 percent")
	case x.TaxBP > 0 && x.TaxName == "":
		return x, bad("seller", "name the tax (VAT, GST, ...)")
	}
	return x, nil
}

// sellerJSON is the seller block as it is now, for the order being paid.
func (s *Service) sellerJSON(ctx context.Context) string {
	st, err := s.stored(ctx)
	if err != nil {
		return ""
	}
	b, _ := json.Marshal(st.Seller)
	return string(b)
}

// showLimits picks what a visitor wants to see of a package's limits; a missing number is unlimited.
func showLimits(raw string) map[string]*int64 {
	var l plans.Limits
	_ = json.Unmarshal([]byte(raw), &l)
	return map[string]*int64{
		"disk_mb": l.DiskMB, "bandwidth_mb": l.BandwidthMB, "addon_domains": l.AddonDomains, "mailboxes": l.Mailboxes,
		"databases": l.Databases, "ftp_accounts": l.FTPAccounts,
	}
}

// RefundInput says how much goes back, and where to.
type RefundInput struct {
	ToCredit    bool   `json:"to_credit"`    // the account's credit instead of the card or PayPal
	AmountMinor int64  `json:"amount_minor"` // 0: all that was not refunded yet
	Note        string `json:"note"`
}

// Refund gives money of a paid invoice back, all of it or a part (ADR-0203): to the card (Stripe), to PayPal, or to the account's credit.
// What was paid from credit goes back to credit, after the card's or PayPal's part. Once all of it went back the invoice counts as refunded.
// It does not touch the account or the subscription: what happens to the service is the admin's decision.
func (s *Service) Refund(ctx context.Context, c auth.Client, p *auth.Principal, id string, in RefundInput) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	in.Note = strings.TrimSpace(in.Note)
	if len(in.Note) > 500 {
		return bad("note", "at most 500 characters")
	}
	var pi, account, cur, method string
	var amount, credit, refunded int64
	var invoiced sql.NullInt64
	err = s.db.R.QueryRowContext(ctx, `SELECT payment_intent, account_id, currency, amount_minor, credit_minor, refunded_minor, method, invoice_no FROM orders WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)).
		Scan(&pi, &account, &cur, &amount, &credit, &refunded, &method, &invoiced)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	left := amount - refunded
	x := in.AmountMinor
	if x == 0 {
		x = left
	}
	switch {
	case !invoiced.Valid || amount == 0:
		return apperr.NewConflict("not_refundable", "nothing was paid for this order")
	case left <= 0:
		return apperr.NewConflict("already_refunded", "this order was refunded already")
	case x < 0 || x > left:
		return bad("amount_minor", "between 1 and "+strconv.FormatInt(left, 10)+", what was not refunded yet")
	case in.ToCredit && account == "":
		return apperr.NewConflict("not_refundable", "this order has no account to hold credit")
	}
	// Outside money goes back first, up to what came from outside and was not given back yet; the rest is credit.
	var outLeft int64
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		done, err := refundedOut(ctx, tx, id)
		outLeft = max(0, amount-credit-done)
		return err
	})
	if err != nil {
		return err
	}
	toOut := min(x, outLeft)
	if in.ToCredit {
		toOut = 0
	}
	if toOut > 0 && pi == "" {
		return apperr.NewConflict("not_refundable", "no Stripe, PayPal or gateway payment is recorded for this order (a free order, a bank transfer, or paid before refunds existed): refund it to credit")
	}
	n := 0 // the refunds of this order so far, for a key that differs per refund and stays the same when this one is retried
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM payments WHERE order_id = ? AND kind = 'refund'`, id).Scan(&n); err != nil {
		return err
	}
	idem := fmt.Sprintf("refund-%s-%d", id, n+1)
	outMethod, ref := "", ""
	if toOut > 0 {
		if rest, ok := strings.CutPrefix(pi, "gw:"); ok {
			gw, gref, _ := strings.Cut(rest, ":")
			outMethod = gw
			if ref, err = s.refundGateway(ctx, gw, id, gref, toOut, cur, idem); err != nil {
				return apperr.NewConflict("refund_failed", err.Error())
			}
		} else if capture, ok := strings.CutPrefix(pi, "paypal:"); ok {
			outMethod = "paypal"
			if ref, err = s.refundPayPal(ctx, capture, toOut, cur, idem); err != nil {
				return apperr.NewConflict("refund_failed", err.Error())
			}
		} else {
			outMethod = "stripe"
			key, _, _, err := s.secrets(ctx)
			if err != nil {
				return err
			}
			if key == "" {
				return apperr.NewConflict("payments_off", "the Stripe key is not saved")
			}
			if ref, err = refund(ctx, s.hc, s.api, key, pi, id, toOut, idem); err != nil {
				return apperr.NewConflict("refund_failed", err.Error())
			}
		}
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		now := store.FormatTime(s.now())
		full := refunded+x >= amount
		// The check on refunded_minor stops a second refund sent at the same moment (same key, so the same refund at Stripe) from counting twice.
		// shortcut: when Stripe's charge.refunded event lands first it records the card part and this one stops with refund_raced, so the
		// credit part of a mixed refund must then be given again by hand; match the event's refund id to ours if that is ever seen.
		r, err := tx.ExecContext(ctx, `UPDATE orders SET refunded_minor = refunded_minor + ?, refunded_at = CASE WHEN ? THEN ? ELSE refunded_at END WHERE id = ? AND refunded_minor = ?`, x, full, now, id, refunded)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("refund_raced", "another refund of this order was recorded at the same time: reload and check")
		}
		if full { // A refunded order earns nothing; a commission already paid out stays the admin's business.
			if _, err := tx.ExecContext(ctx, `DELETE FROM affiliate_commissions WHERE order_id = ? AND status = 'pending'`, id); err != nil {
				return err
			}
		}
		if err := recordPayment(ctx, tx, id, sellerOf(ctx), payOut, outMethod, toOut, cur, ref, in.Note, p.Login.ID, now); err != nil {
			return err
		}
		if back := x - toOut; back > 0 && account != "" {
			if err := recordPayment(ctx, tx, id, sellerOf(ctx), payOut, "credit", back, cur, "", in.Note, p.Login.ID, now); err != nil {
				return err
			}
			if err := s.ledger(ctx, tx, account, back, cur, "Refund", id, p.Login.ID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.refund", id, map[string]any{"payment_intent": pi, "to_credit": in.ToCredit, "method": method, "amount_minor": x, "full": full}))
	})
}

// SetCancelled lets a signed-in customer stop (or take back stopping) the renewing: the service runs to the end of the paid time, then the account is
// suspended at once, with no grace days and no reminders. Paying a renewal later undoes it.
func (s *Service) SetCancelled(ctx context.Context, c auth.Client, p *auth.Principal, cancelled bool) error {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return apperr.ErrForbidden
	}
	ctx = s.byAccount(ctx, p.Login.AccountID)
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE subscriptions SET cancelled = ? WHERE account_id = ?`, cancelled, p.Login.AccountID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("no_subscription", "this account does not renew: nothing to cancel")
		}
		if cancelled {
			if err := s.cancelOpenRenewals(ctx, tx, p.Login.AccountID, p.Login.ID); err != nil {
				return err
			}
		}
		action := "store.cancel_at_end"
		q := `INSERT OR REPLACE INTO subscription_cancellations (account_id, at) VALUES (?, ?)`
		if !cancelled {
			action = "store.resume"
			q = `DELETE FROM subscription_cancellations WHERE account_id = ? AND ? <> ''`
		}
		if _, err := tx.ExecContext(ctx, q, p.Login.AccountID, store.FormatTime(s.now())); err != nil {
			return err
		}
		e := event(c, p, action, p.Login.AccountID, nil)
		e.TargetType = "subscription"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// Summary is the admin's overview of the store.
type Summary struct {
	Revenue              []Money `json:"revenue"`       // came in less refunded, all time, by currency
	RevenueThisMonth     []Money `json:"revenue_month"` // since the first of this month (UTC)
	ActiveSubscriptions  int     `json:"active_subscriptions"`
	SuspendedSubs        int     `json:"suspended_subscriptions"`
	DueSoon              int     `json:"due_soon"` // active subscriptions that end within 7 days and were not cancelled
	NeedsAttention       int     `json:"needs_attention"`
	AwaitingRegistration int     `json:"awaiting_registration"` // paid domain orders
	Disputes             int     `json:"disputes"`              // orders whose payment was disputed and not refunded
}

// Money is an amount with its currency.
type Money struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

// revenue is the money that came in from outside, less what went back there (B2, ADR-0203): the part of an invoice paid from credit came
// in earlier, or never (credit an admin gave), and a refund to credit keeps the money in the store as the customer's credit.
func (s *Service) revenue(ctx context.Context, since string) ([]Money, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT currency, SUM(CASE WHEN kind = 'payment' THEN amount_minor ELSE -amount_minor END) FROM payments
		WHERE seller_id = ? AND created_at >= ? AND NOT (kind = 'refund' AND method = 'credit') GROUP BY currency ORDER BY currency`, sellerOf(ctx), since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Money{}
	for rows.Next() {
		var m Money
		if err := rows.Scan(&m.Currency, &m.AmountMinor); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Summary counts what the admin needs to look at, and what came in.
func (s *Service) Summary(ctx context.Context, p *auth.Principal) (Summary, error) {
	var out Summary
	ctx, err := scope(ctx, p)
	if err != nil {
		return out, err
	}
	sid := sellerOf(ctx)
	now := s.now().UTC()
	if out.Revenue, err = s.revenue(ctx, ""); err != nil {
		return out, err
	}
	if out.RevenueThisMonth, err = s.revenue(ctx, store.FormatTime(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC))); err != nil {
		return out, err
	}
	q := func(dst *int, query string, args ...any) {
		if err == nil {
			err = s.db.R.QueryRowContext(ctx, query, args...).Scan(dst)
		}
	}
	q(&out.ActiveSubscriptions, `SELECT COUNT(*) FROM subscriptions WHERE state = 'active' AND seller_id = ?`, sid)
	q(&out.SuspendedSubs, `SELECT COUNT(*) FROM subscriptions WHERE state = 'suspended' AND seller_id = ?`, sid)
	q(&out.DueSoon, `SELECT COUNT(*) FROM subscriptions WHERE state = 'active' AND cancelled = 0 AND paid_until < ? AND seller_id = ?`, store.FormatTime(now.AddDate(0, 0, 7)), sid)
	q(&out.NeedsAttention, `SELECT COUNT(*) FROM orders WHERE status = ? AND seller_id = ?`, NeedsAttention, sid)
	q(&out.AwaitingRegistration, `SELECT COUNT(*) FROM orders WHERE kind = 'domain' AND status = ? AND seller_id = ?`, Paid, sid)
	q(&out.Disputes, `SELECT COUNT(*) FROM orders WHERE disputed_at IS NOT NULL AND refunded_at IS NULL AND seller_id = ?`, sid)
	return out, err
}

// Page is the words on the public store page. Empty fields leave the page's own text.
type Page struct {
	Title    string `json:"title"`
	Intro    string `json:"intro"`
	TermsURL string `json:"terms_url"`
}

func cleanPage(p Page) (Page, error) {
	p.Title, p.Intro, p.TermsURL = strings.TrimSpace(p.Title), strings.TrimSpace(p.Intro), strings.TrimSpace(p.TermsURL)
	if len(p.Title) > 80 || len(p.Intro) > 600 {
		return p, bad("page", "a title up to 80 and an introduction up to 600 characters")
	}
	if p.TermsURL != "" {
		u, err := url.Parse(p.TermsURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(p.TermsURL) > 300 {
			return p, bad("page", "the address of your terms, such as https://example.com/terms")
		}
	}
	return p, nil
}

// StorePage returns the words for the public page.
func (s *Service) StorePage(ctx context.Context) (Page, error) {
	st, err := s.stored(ctx)
	return st.Page, err
}

// AlertCounts is what the alerts check asks: the orders that need a person, and the accounts the billing run could not suspend.
func (s *Service) AlertCounts(ctx context.Context) (attention, disputes, domains, unsuspended int, err error) {
	q := func(dst *int, query string, args ...any) {
		if err == nil {
			err = s.db.R.QueryRowContext(ctx, query, args...).Scan(dst)
		}
	}
	q(&attention, `SELECT COUNT(*) FROM orders WHERE status = ? AND seller_id = ''`, NeedsAttention) // the admins' store: a reseller sees theirs on their billing page
	q(&disputes, `SELECT COUNT(*) FROM orders WHERE disputed_at IS NOT NULL AND refunded_at IS NULL AND seller_id = ''`)
	q(&domains, `SELECT COUNT(*) FROM orders WHERE kind = 'domain' AND status = ?`, Paid)
	q(&unsuspended, `SELECT COUNT(*) FROM subscriptions WHERE state = 'active' AND suspend_error <> ''`)
	return attention, disputes, domains, unsuspended, err
}

// ClearDispute is the admin saying the dispute is dealt with (won, lost or withdrawn): the flag and its note go.
func (s *Service) ClearDispute(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE orders SET disputed_at = NULL, detail = '' WHERE id = ? AND disputed_at IS NOT NULL AND seller_id = ?`, id, sellerOf(ctx))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("not_disputed", "this order has no dispute flag")
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.dispute_cleared", id, nil))
	})
}
