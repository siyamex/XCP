package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
)

// ---- manual invoices (ADR-0172) ----

// ManualInvoiceInput is the admin billing an account for anything: a setup fee, work done, a dedicated server.
type ManualInvoiceInput struct {
	AccountID string `json:"account_id"`
	Currency  string `json:"currency"`
	Lines     []Line `json:"lines"`
	DueDays   int    `json:"due_days"` // due this many days from now (0: today)
}

// CreateInvoice raises a manual invoice; tax is worked out from the account's billing details, credit is used first, and the customer is emailed.
func (s *Service) CreateInvoice(ctx context.Context, c auth.Client, p *auth.Principal, in ManualInvoiceInput) (Invoice, error) {
	if err := admin(p); err != nil {
		return Invoice{}, err
	}
	cur := strings.ToLower(strings.TrimSpace(in.Currency))
	switch {
	case !validCurrency(cur):
		return Invoice{}, bad("currency", "a three-letter code with cents, such as usd or eur (currencies without cents, such as jpy, are not sold yet)")
	case in.DueDays < 0 || in.DueDays > 90:
		return Invoice{}, bad("due_days", "due within 0 to 90 days")
	}
	lines, total, err := cleanLines(in.Lines)
	if err != nil {
		return Invoice{}, err
	}
	a, err := s.accts.Get(ctx, p, in.AccountID)
	if err != nil {
		return Invoice{}, err
	}
	if sellerOf(s.byAccount(ctx, a.ID)) != "" {
		return Invoice{}, apperr.NewConflict("not_in_this_store", "this account is a reseller's customer: the reseller bills it")
	}
	id, err := s.manualInvoice(ctx, c, p, a.ID, a.Email, a.Username, cur, lines, total, in.DueDays, "store.invoice", nil)
	if err != nil {
		return Invoice{}, err
	}
	return s.Invoice(ctx, id)
}

// manualInvoice raises an invoice of lines for an account of the store in ctx, uses its credit, and emails it; items are the billable items it is made of.
func (s *Service) manualInvoice(ctx context.Context, c auth.Client, p *auth.Principal, accountID, email, username, cur string, in []Line, total int64, dueDays int, action string, items []Item) (string, error) {
	buyer, err := profileOf(ctx, s.db.R, accountID)
	if err != nil {
		return "", err
	}
	ch, err := s.chargeFor(ctx, total, 0, buyer)
	if err != nil {
		return "", err
	}
	lines, _ := json.Marshal(in)
	id := ids.New()
	due := s.now().AddDate(0, 0, dueDays)
	var left int64
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, kind, account_id, buyer, due_at, lines, seller_id)
			VALUES (?, '', ?, ?, ?, '', ?, ?, ?, ?, 'manual', ?, ?, ?, ?, ?)`, id, truncate(in[0].Description, 120), email, username, ch.TotalMinor, cur, AwaitingPayment,
			store.FormatTime(s.now()), accountID, profileJSON(buyer.onInvoice()), store.FormatTime(due), string(lines), sellerOf(ctx)); err != nil {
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
		return s.audit.RecordTx(ctx, tx, event(c, p, action, id, map[string]any{"account_id": accountID, "amount_minor": ch.TotalMinor}))
	})
	if err != nil {
		return "", err
	}
	if left == 0 {
		if err := s.markPaid(ctx, c, system, id, "", "", 0, "", "credit"); err != nil {
			return "", err
		}
	} else {
		s.notify(ctx, email, "invoice_new", kv("invoice_id", id, "amount", money(left, cur), "due", due.Format("2 January 2006"), "pay_url", s.payURL(ctx, id)), "New invoice", "You have a new invoice of "+money(left, cur)+", due on "+due.Format("2 January 2006")+".\n\nView and pay it at "+s.payURL(ctx, id)+"\n")
	}
	return id, nil
}

// ---- upgrade now ----

// UpgradeInput names the bigger package to move to now.
type UpgradeInput struct {
	PackageID string `json:"package_id"`
}

// prorate is the part of a difference in price that falls in the rest of the current period.
func prorate(diff int64, until time.Time, cycle string, now time.Time) int64 {
	m := cycleMonths[cycle]
	if m == 0 || !until.After(now) {
		return diff
	}
	start := until.AddDate(0, -m, 0)
	period, left := until.Sub(start).Hours(), until.Sub(now).Hours()
	if left > period {
		left = period
	}
	return int64(math.Round(float64(diff) * left / period))
}

// UpgradeMine moves the signed-in customer to a bigger package now: an invoice for the difference over the rest of the paid period, and the move
// when it is paid. A smaller package is chosen for the next renewal instead (SetNextPlan).
func (s *Service) UpgradeMine(ctx context.Context, c auth.Client, p *auth.Principal, in UpgradeInput) (OrderResult, error) {
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	ctx, sub, plan, price, end, err := s.planMove(ctx, p, in.PackageID)
	if err != nil {
		return OrderResult{}, err
	}
	if price <= sub.Amount {
		return OrderResult{}, bad("package_id", "this package costs no more than yours: move to it now with POST /me/billing/downgrade, or at the next renewal")
	}
	pl := []Plan{plan}
	amount := prorate(price-sub.Amount, end, sub.Cycle, s.now())
	buyer, err := profileOf(ctx, s.db.R, sub.AccountID)
	if err != nil {
		return OrderResult{}, err
	}
	ch, err := s.chargeFor(ctx, amount, 0, buyer)
	if err != nil {
		return OrderResult{}, err
	}
	lines, _ := json.Marshal([]Line{{Description: fmt.Sprintf("Upgrade from %s to %s until %s", sub.Name, pl[0].Name, end.Format("2 January 2006")), AmountMinor: amount}})
	id := ids.New()
	var left int64
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM orders WHERE account_id = ? AND kind = 'upgrade' AND status = ?`, sub.AccountID, AwaitingPayment)
		if err != nil {
			return err
		}
		var old []string
		for rows.Next() {
			var o string
			if err := rows.Scan(&o); err != nil {
				rows.Close()
				return err
			}
			old = append(old, o)
		}
		rows.Close()
		for _, o := range old { // one open upgrade at a time: the newest choice wins
			if _, err := s.cancelInvoice(ctx, tx, o, p.Login.ID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, account_id, buyer, due_at, lines, seller_id)
			VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, 'upgrade', ?, ?, ?, ?, ?)`, id, pl[0].PackageID, pl[0].Name, sub.Email, sub.Username, ch.TotalMinor, sub.Currency, AwaitingPayment,
			store.FormatTime(s.now()), sub.Cycle, sub.AccountID, profileJSON(buyer.onInvoice()), store.FormatTime(s.now()), string(lines), sub.Seller); err != nil {
			return err
		}
		if err := setCharge(ctx, tx, id, ch); err != nil {
			return err
		}
		if left, err = s.applyCredit(ctx, tx, id); err != nil {
			return err
		}
		e := event(c, p, "store.upgrade", id, map[string]any{"package_id": pl[0].PackageID, "amount_minor": ch.TotalMinor})
		return s.audit.RecordTx(ctx, tx, e)
	})
	if err != nil {
		return OrderResult{}, err
	}
	if left == 0 {
		method := "credit"
		if ch.TotalMinor == 0 {
			method = "free"
		}
		return OrderResult{ID: id, Status: Paid}, s.markPaid(ctx, c, system, id, "", "", 0, "", method)
	}
	return OrderResult{ID: id, Status: AwaitingPayment}, nil
}

// planMove checks a move of the signed-in customer's renewing account to another package now: for sale, on its cycle and currency.
func (s *Service) planMove(ctx context.Context, p *auth.Principal, pkg string) (context.Context, subRow, Plan, int64, time.Time, error) {
	var none subRow
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return ctx, none, Plan{}, 0, time.Time{}, apperr.ErrForbidden
	}
	sub, err := s.subscriptionWhere(ctx, `account_id = ?`, p.Login.AccountID)
	if errors.Is(err, sql.ErrNoRows) {
		return ctx, none, Plan{}, 0, time.Time{}, apperr.NewConflict("no_subscription", "this account does not renew: ask us to change its package")
	}
	if err != nil {
		return ctx, none, Plan{}, 0, time.Time{}, err
	}
	ctx = withSeller(ctx, sub.Seller)
	var until, state string
	if err := s.db.R.QueryRowContext(ctx, `SELECT paid_until, state FROM subscriptions WHERE account_id = ?`, sub.AccountID).Scan(&until, &state); err != nil {
		return ctx, none, Plan{}, 0, time.Time{}, err
	}
	if state != "active" {
		return ctx, none, Plan{}, 0, time.Time{}, apperr.NewConflict("suspended", "pay the open renewal first")
	}
	pl, err := s.plans(ctx, true, pkg)
	if err != nil {
		return ctx, none, Plan{}, 0, time.Time{}, err
	}
	if len(pl) == 0 || pkg == sub.PackageID {
		return ctx, none, Plan{}, 0, time.Time{}, bad("package_id", "choose another package that is for sale")
	}
	price, ok := priceFor(pl[0], sub.Cycle)
	switch {
	case !ok:
		return ctx, none, Plan{}, 0, time.Time{}, bad("package_id", "this package is not sold on your billing cycle: choose it for the next renewal instead")
	case !strings.EqualFold(pl[0].Currency, sub.Currency):
		return ctx, none, Plan{}, 0, time.Time{}, bad("package_id", "this package is priced in another currency: choose it for the next renewal instead")
	}
	end, err := store.ParseTime(until)
	return ctx, sub, pl[0], price, end, err
}

// Downgraded is a move to a smaller package made now, and the credit given for the rest of the period.
type Downgraded struct {
	PackageID   string `json:"package_id"`
	CreditMinor int64  `json:"credit_minor"`
	Currency    string `json:"currency"`
}

// DowngradeMine moves the signed-in customer to a package that costs no more, now (ADR-0225). The difference in price over the rest of the
// paid period, with its tax, goes to the account's credit and pays the next invoices.
func (s *Service) DowngradeMine(ctx context.Context, c auth.Client, p *auth.Principal, in UpgradeInput) (Downgraded, error) {
	if err := s.limit(c); err != nil {
		return Downgraded{}, err
	}
	ctx, sub, plan, price, end, err := s.planMove(ctx, p, in.PackageID)
	if err != nil {
		return Downgraded{}, err
	}
	if price > sub.Amount {
		return Downgraded{}, bad("package_id", "this package costs more than yours: upgrade to it instead")
	}
	buyer, err := profileOf(ctx, s.db.R, sub.AccountID)
	if err != nil {
		return Downgraded{}, err
	}
	var credit int64
	if diff := prorate(sub.Amount-price, end, sub.Cycle, s.now()); diff > 0 {
		ch, err := s.chargeFor(ctx, diff, 0, buyer)
		if err != nil {
			return Downgraded{}, err
		}
		credit = ch.TotalMinor
	}
	owner, err := s.owner(ctx)
	if err != nil {
		return Downgraded{}, err
	}
	if why := s.movePackage(ctx, owner, sub.AccountID, plan.PackageID); why != "" { // first: the account may not fit the smaller package
		return Downgraded{}, apperr.NewConflict("move_failed", "the account could not be moved to "+plan.Name+": "+why)
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET package_id = ?, package_name = ?, amount_minor = ?, next_package_id = '' WHERE account_id = ?`, plan.PackageID, plan.Name, price, sub.AccountID); err != nil {
			return err
		}
		if credit > 0 {
			reason := fmt.Sprintf("Moved from %s to %s: the rest of the period until %s", sub.Name, plan.Name, end.Format("2 January 2006"))
			if err := s.ledger(ctx, tx, sub.AccountID, credit, sub.Currency, reason, "", p.Login.ID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.downgrade", sub.AccountID, map[string]any{"package_id": plan.PackageID, "credit_minor": credit}))
	})
	if err != nil {
		return Downgraded{}, err
	}
	return Downgraded{PackageID: plan.PackageID, CreditMinor: credit, Currency: strings.ToLower(sub.Currency)}, nil
}

// upgraded moves a paid upgrade's account to its package and puts the subscription on that package's price for the cycle.
func (s *Service) upgraded(ctx context.Context, owner *auth.Principal, orderID, accountID, pkg string, r jobs.Reporter) error {
	if why := s.movePackage(ctx, owner, accountID, pkg); why != "" {
		return jobs.Permanent(s.attentionErr(ctx, orderID, "paid, but the account could not be moved to the new package: "+why))
	}
	var cycle string
	if err := s.db.R.QueryRowContext(ctx, `SELECT cycle FROM subscriptions WHERE account_id = ?`, accountID).Scan(&cycle); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	pl, err := s.plans(ctx, false, pkg)
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if len(pl) == 1 {
			if price, ok := priceFor(pl[0], cycle); ok {
				if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET package_id = ?, package_name = ?, amount_minor = ?,
					next_package_id = CASE WHEN next_package_id = ? THEN '' ELSE next_package_id END WHERE account_id = ?`, pkg, pl[0].Name, price, pkg, accountID); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '' WHERE id = ?`, Active, orderID)
		return err
	})
	if err == nil {
		r.Logf("account %s moved to package %s", accountID, pkg) // after the commit: the job log needs the one write connection
	}
	return err
}

// ---- add-ons ----

// Addon is something sold on top of a package: more disk, mailboxes, databases.
type Addon struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	PriceMinor  int64            `json:"price_minor"`
	Currency    string           `json:"currency"`
	Cycle       string           `json:"cycle"`
	Limits      map[string]int64 `json:"limits"` // what it adds: {"disk_mb": 10240}
	ForSale     bool             `json:"for_sale"`
	// ADR-0230: a product delivered by hand ("manual") or by a module (a signed HTTP bridge); "" adds only its limits.
	Fulfil       string `json:"fulfil"`
	ModuleURL    string `json:"module_url,omitempty"`
	ModuleSecret string `json:"module_secret,omitempty"` // in only; empty keeps the saved one
	SecretSet    bool   `json:"module_secret_set"`
}

func cleanAddon(a Addon) (Addon, error) {
	a.Name, a.Description, a.Currency = strings.TrimSpace(a.Name), strings.TrimSpace(a.Description), strings.ToLower(strings.TrimSpace(a.Currency))
	switch {
	case a.Name == "" || len(a.Name) > 80 || len(a.Description) > 300 || strings.ContainsAny(a.Name+a.Description, "<>"):
		return a, bad("name", "a name up to 80 and a description up to 300 characters, without < or >")
	case a.PriceMinor < 0 || a.PriceMinor > 100_000_000:
		return a, bad("price_minor", "price must be between 0 and 1000000.00")
	case !validCurrency(a.Currency):
		return a, bad("currency", "a three-letter code with cents, such as usd or eur (currencies without cents, such as jpy, are not sold yet)")
	case cycleMonths[a.Cycle] == 0:
		return a, bad("cycle", "monthly, quarterly, semiannually, yearly, biennially or triennially")
	case len(a.Limits) == 0 && a.Fulfil == FulfilLimits: // a product delivered by hand or by a module may add none (ADR-0230)
		return a, bad("limits", "say what it adds, such as disk_mb")
	}
	for k, v := range a.Limits {
		if !plans.AddonLimitKeys(k) || v <= 0 || v > 1<<40 {
			return a, bad("limits", "an add-on raises disk_mb, mailboxes, databases and other numeric limits by a positive number; "+k+" is not one")
		}
	}
	return a, nil
}

func (s *Service) addons(ctx context.Context, onlyForSale bool, id string) ([]Addon, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, name, description, price_minor, currency, cycle, limits, for_sale, fulfil, module_url, module_secret IS NOT NULL FROM store_addons
		WHERE (? = '' OR id = ?) AND (? = 0 OR for_sale = 1) ORDER BY name`, id, id, onlyForSale)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Addon{}
	for rows.Next() {
		var a Addon
		var lim string
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.PriceMinor, &a.Currency, &a.Cycle, &lim, &a.ForSale, &a.Fulfil, &a.ModuleURL, &a.SecretSet); err != nil {
			return nil, err
		}
		if onlyForSale { // buyers do not see where a product's module is
			a.ModuleURL, a.SecretSet = "", false
		}
		_ = json.Unmarshal([]byte(lim), &a.Limits)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Addons lists every add-on, for the admin.
func (s *Service) Addons(ctx context.Context, p *auth.Principal) ([]Addon, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	return s.addons(ctx, false, "")
}

// SaveAddon adds an add-on (no id) or changes one; accounts that have it keep what they bought.
func (s *Service) SaveAddon(ctx context.Context, c auth.Client, p *auth.Principal, in Addon) (Addon, error) {
	if err := admin(p); err != nil {
		return Addon{}, err
	}
	a, err := cleanAddon(in)
	if err != nil {
		return Addon{}, err
	}
	var had []byte
	if a.ID != "" {
		_ = s.db.R.QueryRowContext(ctx, `SELECT module_secret FROM store_addons WHERE id = ?`, a.ID).Scan(&had)
	}
	if err := checkFulfil(&a, len(had) > 0); err != nil {
		return Addon{}, err
	}
	secret := had
	if a.ModuleSecret != "" {
		secret = s.box.Seal([]byte(a.ModuleSecret), []byte(moduleAD))
	}
	if a.Fulfil != FulfilModule {
		secret = nil
	}
	a.ModuleSecret, a.SecretSet = "", secret != nil
	if a.ID == "" {
		a.ID = ids.New()
	}
	if a.Limits == nil {
		a.Limits = map[string]int64{}
	}
	lim, _ := json.Marshal(a.Limits)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO store_addons (id, name, description, price_minor, currency, cycle, limits, for_sale, created_at, fulfil, module_url, module_secret) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET name = excluded.name, description = excluded.description, price_minor = excluded.price_minor, currency = excluded.currency,
			cycle = excluded.cycle, limits = excluded.limits, for_sale = excluded.for_sale, fulfil = excluded.fulfil, module_url = excluded.module_url, module_secret = excluded.module_secret`,
			a.ID, a.Name, a.Description, a.PriceMinor, a.Currency, a.Cycle, string(lim), a.ForSale, store.FormatTime(s.now()), a.Fulfil, a.ModuleURL, secret); err != nil {
			return err
		}
		e := event(c, p, "store.addon", a.ID, map[string]any{"name": a.Name, "price_minor": a.PriceMinor})
		e.TargetType = "addon"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return a, err
}

// DeleteAddon takes an add-on out of the store; accounts that have it keep it until they stop it.
func (s *Service) DeleteAddon(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM store_addons WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		e := event(c, p, "store.addon_delete", id, nil)
		e.TargetType = "addon"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// AccountAddon is an add-on an account has.
type AccountAddon struct {
	ID          string           `json:"id"`
	AddonID     string           `json:"addon_id"`
	Name        string           `json:"name"`
	Limits      map[string]int64 `json:"limits"`
	AmountMinor int64            `json:"amount_minor"`
	Currency    string           `json:"currency"`
	Cycle       string           `json:"cycle"`
	PaidUntil   time.Time        `json:"paid_until"`
	State       string           `json:"state"` // active, cancelled, lapsed
	Cancelled   bool             `json:"cancelled"`
	// ADR-0230: how it is delivered, where that stands (pending, done, failed; "" nothing to deliver) and what the customer was given.
	Fulfil      string `json:"fulfil"`
	FulfilState string `json:"fulfil_state"`
	Detail      string `json:"detail"`
}

func (s *Service) accountAddons(ctx context.Context, accountID string) ([]AccountAddon, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, addon_id, name, limits, amount_minor, currency, cycle, paid_until, state, cancelled, fulfil, fulfil_state, detail FROM account_addons
		WHERE account_id = ? ORDER BY state, created_at`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountAddon{}
	for rows.Next() {
		var a AccountAddon
		var lim, until string
		if err := rows.Scan(&a.ID, &a.AddonID, &a.Name, &lim, &a.AmountMinor, &a.Currency, &a.Cycle, &until, &a.State, &a.Cancelled, &a.Fulfil, &a.FulfilState, &a.Detail); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(lim), &a.Limits)
		if a.PaidUntil, err = store.ParseTime(until); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MyAddons is what the customer can buy and what they have.
type MyAddons struct {
	ForSale []Addon        `json:"for_sale"`
	Mine    []AccountAddon `json:"mine"`
}

// AddonsMine lists the add-ons for sale and the signed-in customer's own.
func (s *Service) AddonsMine(ctx context.Context, p *auth.Principal) (MyAddons, error) {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return MyAddons{}, apperr.ErrForbidden
	}
	if sellerOf(s.byAccount(ctx, p.Login.AccountID)) != "" { // add-ons are the admins' store's
		return MyAddons{ForSale: []Addon{}, Mine: []AccountAddon{}}, nil
	}
	sale, err := s.addons(ctx, true, "")
	if err != nil {
		return MyAddons{}, err
	}
	mine, err := s.accountAddons(ctx, p.Login.AccountID)
	return MyAddons{ForSale: sale, Mine: mine}, err
}

// AccountAddons is the admin's view of an account's add-ons.
func (s *Service) AccountAddons(ctx context.Context, p *auth.Principal, accountID string) ([]AccountAddon, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	return s.accountAddons(ctx, accountID)
}

// BuyAddon is the signed-in customer ordering an add-on: an invoice due now; the add-on works from when it is paid.
func (s *Service) BuyAddon(ctx context.Context, c auth.Client, p *auth.Principal, addonID string) (OrderResult, error) {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return OrderResult{}, apperr.ErrForbidden
	}
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	if err := adminStore(s.byAccount(ctx, p.Login.AccountID)); err != nil {
		return OrderResult{}, err
	}
	l, err := s.addons(ctx, true, addonID)
	if err != nil {
		return OrderResult{}, err
	}
	if len(l) == 0 {
		return OrderResult{}, bad("addon_id", "this add-on is not for sale")
	}
	sub, err := s.subscriptionWhere(ctx, `account_id = ?`, p.Login.AccountID) // renewals are raised from the subscription
	if errors.Is(err, sql.ErrNoRows) {
		return OrderResult{}, apperr.NewConflict("no_subscription", "this account is not billed here: ask us to add it")
	}
	if err != nil {
		return OrderResult{}, err
	}
	return s.raiseAddon(ctx, c, sub.AccountID, sub.Email, sub.Username, l[0], "", false)
}

// raiseAddon makes an add-on invoice: a first purchase (accountAddonID empty) or the renewal of one the account has.
func (s *Service) raiseAddon(ctx context.Context, c auth.Client, accountID, email, username string, a Addon, accountAddonID string, issued bool) (OrderResult, error) {
	buyer, err := profileOf(ctx, s.db.R, accountID)
	if err != nil {
		return OrderResult{}, err
	}
	ch, err := s.chargeFor(ctx, a.PriceMinor, s.groupDiscount(ctx, accountID, a.PriceMinor, 0), buyer) // ADR-0231
	if err != nil {
		return OrderResult{}, err
	}
	what := a.Name + " (" + cycleWords[a.Cycle] + ")"
	if accountAddonID != "" {
		what = a.Name + ", renewal (" + cycleWords[a.Cycle] + ")"
	}
	lines, _ := json.Marshal([]Line{{Description: what, AmountMinor: a.PriceMinor}})
	due := s.now()
	if accountAddonID != "" {
		var until string
		if err := s.db.R.QueryRowContext(ctx, `SELECT paid_until FROM account_addons WHERE id = ?`, accountAddonID).Scan(&until); err == nil {
			if t, err := store.ParseTime(until); err == nil && t.After(due) {
				due = t
			}
		}
	}
	id := ids.New()
	var left int64
	// package_id holds the add-on; domain holds the account's add-on row a renewal is for (empty for a first purchase).
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, account_id, buyer, due_at, lines)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'addon', ?, ?, ?, ?)`, id, a.ID, a.Name, email, username, accountAddonID, ch.TotalMinor, a.Currency, AwaitingPayment,
			store.FormatTime(s.now()), a.Cycle, accountID, profileJSON(buyer.onInvoice()), store.FormatTime(due), string(lines)); err != nil {
			return err
		}
		if err := setCharge(ctx, tx, id, ch); err != nil {
			return err
		}
		if left, err = s.applyCredit(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, "store.addon_order", id, map[string]any{"account_id": accountID, "addon": a.ID}))
	})
	if err != nil {
		return OrderResult{}, err
	}
	if left == 0 {
		method := "credit"
		if ch.TotalMinor == 0 {
			method = "free"
		}
		return OrderResult{ID: id, Status: Paid}, s.markPaid(ctx, c, system, id, "", "", 0, "", method)
	}
	if issued {
		s.notify(ctx, email, "addon_invoice", kv("invoice_id", id, "addon", a.Name, "amount", money(left, a.Currency), "due", due.Format("2 January 2006"), "pay_url", s.payURL(ctx, id)), "New invoice: "+a.Name, "Your invoice for the next period of "+a.Name+" is ready: "+money(left, a.Currency)+", due on "+due.Format("2 January 2006")+
			".\n\nView and pay it at "+s.payURL(ctx, id)+"\n")
	}
	return OrderResult{ID: id, Status: AwaitingPayment}, nil
}

// addonPaid starts an add-on on the account or extends it, and applies the account so its limits change.
func (s *Service) addonPaid(ctx context.Context, orderID, accountID, addonID, accountAddonID, cycle string, r jobs.Reporter) error {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if accountAddonID != "" {
			var until string
			if err := tx.QueryRowContext(ctx, `SELECT paid_until FROM account_addons WHERE id = ?`, accountAddonID).Scan(&until); err != nil {
				return err
			}
			from := s.now()
			if t, err := store.ParseTime(until); err == nil && t.After(from) {
				from = t
			}
			if _, err := tx.ExecContext(ctx, `UPDATE account_addons SET paid_until = ?, state = 'active', cancelled = 0 WHERE id = ?`, store.FormatTime(addCycle(from, cycle)), accountAddonID); err != nil {
				return err
			}
			if err := s.startFulfil(ctx, tx, accountAddonID, "renew"); err != nil {
				return err
			}
		} else {
			var name, lim, cur string
			var price int64
			if err := tx.QueryRowContext(ctx, `SELECT package_name, currency, COALESCE(price_minor, amount_minor) FROM orders WHERE id = ?`, orderID).Scan(&name, &cur, &price); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT limits FROM store_addons WHERE id = ?`, addonID).Scan(&lim); errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("the add-on %s is gone from the store", addonID)
			} else if err != nil {
				return err
			}
			row := ids.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO account_addons (id, account_id, addon_id, name, limits, amount_minor, currency, cycle, paid_until, state, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?)`, row, accountID, addonID, name, lim, price, cur, cycle, store.FormatTime(addCycle(s.now(), cycle)), store.FormatTime(s.now())); err != nil {
				return err
			}
			if err := s.startFulfil(ctx, tx, row, "create"); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '' WHERE id = ?`, Active, orderID)
		return err
	})
	if err != nil {
		return jobs.Permanent(s.attentionErr(ctx, orderID, "paid, but the add-on could not be added: "+err.Error()))
	}
	r.Logf("add-on %s on account %s", addonID, accountID)
	return s.accts.ApplyNow(ctx, accountID)
}

// CancelMyAddon stops an add-on at the end of its paid time (the customer's own); an open renewal invoice for it is cancelled.
func (s *Service) CancelMyAddon(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return apperr.ErrForbidden
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE account_addons SET cancelled = 1 WHERE id = ? AND account_id = ? AND state = 'active'`, id, p.Login.AccountID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM orders WHERE kind = 'addon' AND domain = ? AND status = ?`, id, AwaitingPayment)
		if err != nil {
			return err
		}
		var open []string
		for rows.Next() {
			var o string
			if err := rows.Scan(&o); err != nil {
				rows.Close()
				return err
			}
			open = append(open, o)
		}
		rows.Close()
		for _, o := range open {
			if _, err := s.cancelInvoice(ctx, tx, o, p.Login.ID); err != nil {
				return err
			}
		}
		e := event(c, p, "store.addon_cancel", id, nil)
		e.TargetType = "addon"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// addonRun is the daily part for add-ons: renewal invoices, then ending the ones that were stopped or not paid.
func (s *Service) addonRun(ctx context.Context, inv Invoicing) (int, error) {
	days := max(inv.DaysBefore, 0)
	rows, err := s.db.R.QueryContext(ctx, `SELECT aa.id, aa.account_id, aa.addon_id, aa.name, aa.amount_minor, aa.currency, aa.cycle, s.email, s.username
		FROM account_addons aa JOIN subscriptions s ON s.account_id = aa.account_id
		WHERE aa.state = 'active' AND aa.cancelled = 0 AND aa.paid_until < ?
		AND NOT EXISTS (SELECT 1 FROM orders o WHERE o.kind = 'addon' AND o.domain = aa.id AND o.status IN (?, ?))`,
		store.FormatTime(s.now().AddDate(0, 0, days)), AwaitingPayment, Paid)
	if err != nil {
		return 0, err
	}
	type due struct {
		row, account, email, user string
		a                         Addon
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.row, &d.account, &d.a.ID, &d.a.Name, &d.a.PriceMinor, &d.a.Currency, &d.a.Cycle, &d.email, &d.user); err != nil {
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
		if _, err := s.raiseAddon(ctx, auth.Client{RequestID: "invoices"}, d.account, d.email, d.user, d.a, d.row, true); err != nil {
			return 0, err
		}
	}
	// Stopped ones end with their paid time; unpaid ones after the grace days. Their accounts lose the extra limits.
	ended, err := s.db.R.QueryContext(ctx, `SELECT id, account_id, cancelled FROM account_addons WHERE state = 'active' AND
		((cancelled = 1 AND paid_until < ?) OR (cancelled = 0 AND paid_until < ?))`, store.FormatTime(s.now()), store.FormatTime(s.now().AddDate(0, 0, -inv.GraceDays)))
	if err != nil {
		return 0, err
	}
	type end struct {
		id, account string
		cancelled   bool
	}
	var gone []end
	for ended.Next() {
		var e end
		if err := ended.Scan(&e.id, &e.account, &e.cancelled); err != nil {
			ended.Close()
			return 0, err
		}
		gone = append(gone, e)
	}
	ended.Close()
	for _, e := range gone {
		state := "lapsed"
		if e.cancelled {
			state = "cancelled"
		}
		if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE account_addons SET state = ? WHERE id = ?`, state, e.id); err != nil {
				return err
			}
			if err := s.startFulfil(ctx, tx, e.id, "terminate"); err != nil {
				return err
			}
			rows, err := tx.QueryContext(ctx, `SELECT id FROM orders WHERE kind = 'addon' AND domain = ? AND status = ?`, e.id, AwaitingPayment)
			if err != nil {
				return err
			}
			var open []string
			for rows.Next() {
				var o string
				_ = rows.Scan(&o)
				open = append(open, o)
			}
			rows.Close()
			for _, o := range open {
				if _, err := s.cancelInvoice(ctx, tx, o, "system"); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return 0, err
		}
		if err := s.accts.ApplyNow(ctx, e.account); err != nil {
			s.log.Warn("store: applying an account after its add-on ended", "account", e.account, "error", err)
		}
	}
	return len(list), nil
}
