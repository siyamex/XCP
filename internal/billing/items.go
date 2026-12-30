package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
)

// Billable items (ADR-0255): work done, extras and traffic over the limit wait on an account and go on its next invoice. A monthly
// customer's renewal takes them; for the others the daily run makes an invoice once the month they were added in is over.

// Item is one thing to bill.
type Item struct {
	ID          string    `json:"id"`
	AccountID   string    `json:"account_id"`
	Description string    `json:"description"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	OrderID     string    `json:"order_id"` // the invoice it went on; empty: waiting
	Created     time.Time `json:"created_at"`
}

// ItemInput adds one.
type ItemInput struct {
	Description string `json:"description"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

// maxItemsPerInvoice leaves room for the renewal's own line among an invoice's 50; the rest go on the next one.
const maxItemsPerInvoice = 40

// UseLimits gives the store what an account may use, for charges over it.
func (s *Service) UseLimits(f func(ctx context.Context, packageID, accountID string) (plans.Limits, error)) {
	s.limits = f
}

// ownAccount checks that the caller's store bills this account.
func (s *Service) ownAccount(ctx context.Context, p *auth.Principal, accountID string) (context.Context, string, string, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return ctx, "", "", err
	}
	a, err := s.accts.Get(ctx, p, accountID)
	if err != nil {
		return ctx, "", "", err
	}
	if sellerOf(s.byAccount(ctx, a.ID)) != sellerOf(ctx) {
		return ctx, "", "", apperr.NewConflict("not_in_this_store", "this account is a reseller's customer: the reseller bills it")
	}
	return ctx, a.Email, a.Username, nil
}

// Items lists an account's items: the waiting ones, then the newest billed.
func (s *Service) Items(ctx context.Context, p *auth.Principal, accountID string) ([]Item, error) {
	ctx, _, _, err := s.ownAccount(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	return s.items(ctx, accountID, false, "")
}

func (s *Service) items(ctx context.Context, accountID string, waiting bool, cur string) ([]Item, error) {
	limit := 200
	if waiting {
		limit = maxItemsPerInvoice
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, account_id, description, amount_minor, currency, order_id, created_at FROM billable_items
		WHERE account_id = ?1 AND seller_id = ?2 AND (?3 = 0 OR order_id = '') AND (?4 = '' OR currency = ?4)
		ORDER BY order_id <> '', CASE WHEN order_id = '' THEN created_at END, created_at DESC LIMIT ?5`, accountID, sellerOf(ctx), waiting, cur, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var x Item
		var at string
		if err := rows.Scan(&x.ID, &x.AccountID, &x.Description, &x.AmountMinor, &x.Currency, &x.OrderID, &at); err != nil {
			return nil, err
		}
		if x.Created, err = store.ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AddItem puts something on the account's next invoice.
func (s *Service) AddItem(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in ItemInput) (Item, error) {
	ctx, _, _, err := s.ownAccount(ctx, p, accountID)
	if err != nil {
		return Item{}, err
	}
	cur := strings.ToLower(strings.TrimSpace(in.Currency))
	if !validCurrency(cur) {
		return Item{}, bad("currency", "a three-letter code with cents, such as usd or eur (currencies without cents, such as jpy, are not sold yet)")
	}
	lines, _, err := cleanLines([]Line{{Description: in.Description, AmountMinor: in.AmountMinor}})
	if err != nil {
		return Item{}, err
	}
	x := Item{ID: ids.New(), AccountID: accountID, Description: lines[0].Description, AmountMinor: lines[0].AmountMinor, Currency: cur, Created: s.now()}
	return x, s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := insertItem(ctx, tx, sellerOf(ctx), x, ""); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.item_add", x.ID, map[string]any{"account_id": accountID, "amount_minor": x.AmountMinor, "currency": cur}))
	})
}

func insertItem(ctx context.Context, tx *sql.Tx, seller string, x Item, period string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO billable_items (id, seller_id, account_id, description, amount_minor, currency, period, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, x.ID, seller, x.AccountID, x.Description, x.AmountMinor, x.Currency, period, store.FormatTime(x.Created))
	return err
}

// DeleteItem takes a waiting item away; one on an invoice is changed there. A traffic charge taken away stays away: its row is kept, billed to nothing.
func (s *Service) DeleteItem(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE billable_items SET order_id = 'waived' WHERE id = ? AND seller_id = ? AND order_id = ''`, id, sellerOf(ctx))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.item_delete", id, nil))
	})
}

// InvoiceItems makes an invoice of an account's waiting items now.
func (s *Service) InvoiceItems(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) (Invoice, error) {
	ctx, email, username, err := s.ownAccount(ctx, p, accountID)
	if err != nil {
		return Invoice{}, err
	}
	items, err := s.items(ctx, accountID, true, "")
	if err != nil {
		return Invoice{}, err
	}
	if len(items) == 0 {
		return Invoice{}, apperr.NewConflict("nothing_to_bill", "nothing is waiting to be billed")
	}
	id, err := s.billItems(ctx, c, p, accountID, email, username, items)
	if err != nil {
		return Invoice{}, err
	}
	return s.Invoice(ctx, id)
}

// billItems makes one invoice of the items in the first one's currency.
func (s *Service) billItems(ctx context.Context, c auth.Client, p *auth.Principal, accountID, email, username string, items []Item) (string, error) {
	var take []Item
	for _, x := range items {
		if x.Currency == items[0].Currency {
			take = append(take, x)
		}
	}
	lines, total := itemLines(take)
	return s.manualInvoice(ctx, c, p, accountID, email, username, items[0].Currency, lines, total, 7, "store.invoice", take)
}

func itemLines(items []Item) ([]Line, int64) {
	var lines []Line
	var total int64
	for _, x := range items {
		lines, total = append(lines, Line{Description: x.Description, AmountMinor: x.AmountMinor}), total+x.AmountMinor
	}
	return lines, total
}

// claimItems puts items on an invoice, once: another invoice made at the same moment has them already.
func claimItems(ctx context.Context, tx *sql.Tx, orderID string, items []Item) error {
	for _, x := range items {
		r, err := tx.ExecContext(ctx, `UPDATE billable_items SET order_id = ? WHERE id = ? AND order_id = ''`, orderID, x.ID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("items_changed", "the things to bill changed at the same moment: try again")
		}
	}
	return nil
}

// itemRun invoices what was added in an earlier month and no monthly renewal will take.
func (s *Service) itemRun(ctx context.Context, r jobs.Reporter) (int, error) {
	now := s.now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err := s.db.R.QueryContext(ctx, `SELECT DISTINCT i.account_id, a.email, a.username FROM billable_items i JOIN accounts a ON a.id = i.account_id
		WHERE i.seller_id = ? AND i.order_id = '' AND i.created_at < ? AND NOT EXISTS (
			SELECT 1 FROM subscriptions s WHERE s.account_id = i.account_id AND s.state = 'active' AND s.cancelled = 0 AND s.cycle = 'monthly' AND s.currency = i.currency)`,
		sellerOf(ctx), store.FormatTime(month))
	if err != nil {
		return 0, err
	}
	var list [][3]string
	for rows.Next() {
		var x [3]string
		if err := rows.Scan(&x[0], &x[1], &x[2]); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, x := range list {
		items, err := s.items(ctx, x[0], true, "")
		if err != nil {
			return n, err
		}
		if len(items) == 0 {
			continue
		}
		if _, err := s.billItems(ctx, auth.Client{RequestID: "invoices"}, system, x[0], x[1], x[2], items); err != nil {
			r.Logf("account %s: billing its items: %v", x[2], err) // tried again tomorrow
			continue
		}
		n++
	}
	return n, nil
}

// overRun charges last month's traffic over the limit, once per account, in the first ten days of a month.
func (s *Service) overRun(ctx context.Context, r jobs.Reporter) error {
	now := s.now().UTC()
	if s.limits == nil || now.Day() > 10 {
		return nil
	}
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	first := end.AddDate(0, -1, 0)
	period := first.Format("2006-01")
	rows, err := s.db.R.QueryContext(ctx, `SELECT s.account_id, s.package_id, s.currency, p.over_minor, p.currency FROM subscriptions s JOIN store_prices p ON p.package_id = s.package_id
		WHERE s.seller_id = ? AND p.over_minor > 0 AND p.over_since <= ? AND NOT EXISTS (SELECT 1 FROM billable_items i WHERE i.account_id = s.account_id AND i.period = ?)`,
		sellerOf(ctx), store.FormatTime(first), period)
	if err != nil {
		return err
	}
	type sub struct {
		account, pkg, cur, priceCur string
		over                        int64
	}
	var list []sub
	for rows.Next() {
		var x sub
		if err := rows.Scan(&x.account, &x.pkg, &x.cur, &x.over, &x.priceCur); err != nil {
			rows.Close()
			return err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var errs []error
	for _, x := range list {
		lim, err := s.limits(ctx, x.pkg, x.account)
		if err != nil || lim.BandwidthMB == nil || *lim.BandwidthMB <= 0 { // no limit: nothing is over it
			errs = append(errs, err)
			continue
		}
		us, err := store.AccountUsage(ctx, s.db.R, x.account, first.Format(time.DateOnly), end.AddDate(0, 0, -1).Format(time.DateOnly))
		if err != nil {
			return err
		}
		over := -*lim.BandwidthMB << 20
		for _, u := range us {
			over += u.Web + u.Mail + u.FTP
		}
		if over <= 0 {
			continue
		}
		plan, err := s.inCurrency(ctx, Plan{PriceMinor: x.over, Currency: x.priceCur}, x.cur)
		if err != nil {
			r.Logf("account %s: its traffic over the limit is not charged: %v", x.account, err)
			continue
		}
		gb := (over + 1<<30 - 1) >> 30
		amount := min(gb*plan.PriceMinor, 100_000_000)
		if amount == 0 {
			continue
		}
		if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			// Dated in the month it was used, so a customer who does not renew this month is invoiced now, not a month later.
			return insertItem(ctx, tx, sellerOf(ctx), Item{
				ID: ids.New(), AccountID: x.account, AmountMinor: amount, Currency: x.cur, Created: end.Add(-time.Second),
				Description: fmt.Sprintf("Traffic over the limit in %s: %d GB at %s", first.Format("January 2006"), gb, money(plan.PriceMinor, x.cur)),
			}, period)
		}); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}
