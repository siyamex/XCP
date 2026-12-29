package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Coupon takes money off an order, and with Recurring off every renewal too (ADR-0172).
type Coupon struct {
	Code      string     `json:"code"`
	Kind      string     `json:"kind"`     // percent or fixed
	Value     int64      `json:"value"`    // basis points (1000 = 10%) or minor units
	Currency  string     `json:"currency"` // fixed only
	Recurring bool       `json:"recurring"`
	Packages  []string   `json:"packages"` // empty: every package
	Cycles    []string   `json:"cycles"`   // empty: every cycle
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	MaxUses   int        `json:"max_uses"` // 0: no limit
	Uses      int        `json:"uses"`
}

func cleanCoupon(c Coupon) (Coupon, error) {
	c.Code = strings.ToUpper(strings.TrimSpace(c.Code))
	c.Currency = strings.ToLower(strings.TrimSpace(c.Currency))
	switch {
	case len(c.Code) < 3 || len(c.Code) > 32 || strings.Trim(c.Code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "":
		return c, bad("code", "3 to 32 letters, digits, - or _")
	case c.Kind != "percent" && c.Kind != "fixed":
		return c, bad("kind", "percent or fixed")
	case c.Kind == "percent" && (c.Value <= 0 || c.Value > 10000):
		return c, bad("value", "a percentage from 0.01 to 100")
	case c.Kind == "fixed" && (c.Value <= 0 || c.Value > 100_000_000):
		return c, bad("value", "an amount up to 1000000.00")
	case c.Kind == "fixed" && !validCurrency(c.Currency):
		return c, bad("currency", "a fixed amount needs its currency")
	case c.MaxUses < 0 || len(c.Packages) > 200:
		return c, bad("coupon", "check the limits")
	}
	if c.Kind == "percent" {
		c.Currency = ""
	}
	for _, cy := range c.Cycles {
		if !validCycle(cy) {
			return c, bad("cycles", "unknown cycle "+cy)
		}
	}
	if c.Packages == nil {
		c.Packages = []string{}
	}
	if c.Cycles == nil {
		c.Cycles = []string{}
	}
	return c, nil
}

func listJSON(l []string) string {
	if len(l) == 0 {
		return ""
	}
	b, _ := json.Marshal(l)
	return string(b)
}

const couponColumns = `code, kind, value, currency, recurring, packages, cycles, COALESCE(expires_at, ''), max_uses, uses`

func scanCoupon(sc interface{ Scan(...any) error }) (Coupon, error) {
	var c Coupon
	var pk, cy, exp string
	if err := sc.Scan(&c.Code, &c.Kind, &c.Value, &c.Currency, &c.Recurring, &pk, &cy, &exp, &c.MaxUses, &c.Uses); err != nil {
		return c, err
	}
	c.Packages, c.Cycles = []string{}, []string{}
	if pk != "" {
		_ = json.Unmarshal([]byte(pk), &c.Packages)
	}
	if cy != "" {
		_ = json.Unmarshal([]byte(cy), &c.Cycles)
	}
	if exp != "" {
		t, err := store.ParseTime(exp)
		if err != nil {
			return c, err
		}
		c.ExpiresAt = &t
	}
	return c, nil
}

// Coupons lists every coupon.
func (s *Service) Coupons(ctx context.Context, p *auth.Principal) ([]Coupon, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+couponColumns+` FROM coupons ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Coupon{}
	for rows.Next() {
		c, err := scanCoupon(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SaveCoupon adds a coupon or changes one; its use count stays.
func (s *Service) SaveCoupon(ctx context.Context, c auth.Client, p *auth.Principal, in Coupon) (Coupon, error) {
	if err := admin(p); err != nil {
		return Coupon{}, err
	}
	cp, err := cleanCoupon(in)
	if err != nil {
		return Coupon{}, err
	}
	var exp any
	if cp.ExpiresAt != nil {
		exp = store.FormatTime(*cp.ExpiresAt)
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO coupons (code, kind, value, currency, recurring, packages, cycles, expires_at, max_uses, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(code) DO UPDATE SET kind = excluded.kind, value = excluded.value, currency = excluded.currency, recurring = excluded.recurring,
			packages = excluded.packages, cycles = excluded.cycles, expires_at = excluded.expires_at, max_uses = excluded.max_uses`,
			cp.Code, cp.Kind, cp.Value, cp.Currency, cp.Recurring, listJSON(cp.Packages), listJSON(cp.Cycles), exp, cp.MaxUses, store.FormatTime(s.now())); err != nil {
			return err
		}
		e := event(c, p, "store.coupon", cp.Code, map[string]any{"kind": cp.Kind, "value": cp.Value, "recurring": cp.Recurring})
		e.TargetType = "coupon"
		return s.audit.RecordTx(ctx, tx, e)
	})
	if err != nil {
		return Coupon{}, err
	}
	return s.coupon(ctx, cp.Code)
}

// DeleteCoupon removes a coupon; subscriptions that renew with it stop getting its discount.
func (s *Service) DeleteCoupon(ctx context.Context, c auth.Client, p *auth.Principal, code string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM coupons WHERE code = ?`, strings.ToUpper(code))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		e := event(c, p, "store.coupon_delete", strings.ToUpper(code), nil)
		e.TargetType = "coupon"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

func (s *Service) coupon(ctx context.Context, code string) (Coupon, error) {
	c, err := scanCoupon(s.db.R.QueryRowContext(ctx, `SELECT `+couponColumns+` FROM coupons WHERE code = ?`, strings.ToUpper(strings.TrimSpace(code))))
	if errors.Is(err, sql.ErrNoRows) {
		return c, store.ErrNotFound
	}
	return c, err
}

// discountFor is what a coupon takes off a price: for a new order (fresh) all its conditions count, for a renewal only that it still exists.
func (s *Service) discountFor(ctx context.Context, code, packageID, cycle, currency string, price int64, fresh bool) (int64, error) {
	if code == "" {
		return 0, nil
	}
	if sellerOf(ctx) != "" { // coupons are the admins' own offer
		if fresh {
			return 0, bad("coupon", "this store takes no coupons")
		}
		return 0, nil
	}
	c, err := s.coupon(ctx, code)
	if errors.Is(err, store.ErrNotFound) {
		if fresh {
			return 0, bad("coupon", "this coupon does not exist")
		}
		return 0, nil // deleted since: no more discount
	}
	if err != nil {
		return 0, err
	}
	if fresh {
		switch {
		case c.ExpiresAt != nil && s.now().After(*c.ExpiresAt):
			return 0, bad("coupon", "this coupon has expired")
		case c.MaxUses > 0 && c.Uses >= c.MaxUses:
			return 0, bad("coupon", "this coupon has been used up")
		case len(c.Packages) > 0 && !slices.Contains(c.Packages, packageID):
			return 0, bad("coupon", "this coupon is not for this package")
		case len(c.Cycles) > 0 && !slices.Contains(c.Cycles, cycle):
			return 0, bad("coupon", "this coupon is not for this billing cycle")
		}
	} else if !c.Recurring {
		return 0, nil
	}
	if c.Kind == "percent" {
		return (price*c.Value + 5000) / 10000, nil
	}
	if !strings.EqualFold(c.Currency, currency) {
		if fresh {
			return 0, bad("coupon", "this coupon is for prices in "+strings.ToUpper(c.Currency))
		}
		return 0, nil
	}
	return min(c.Value, price), nil
}

// renewalDiscount is what a subscription's recurring coupon takes off a renewal.
func (s *Service) renewalDiscount(ctx context.Context, sub subRow) (int64, error) {
	return s.discountFor(ctx, sub.Coupon, sub.PackageID, sub.Cycle, sub.Currency, sub.Amount, false)
}

// QuoteInput is what the order form asks a price for.
type QuoteInput struct {
	PackageID string   `json:"package_id"`
	Cycle     string   `json:"cycle"`
	Coupon    string   `json:"coupon"`
	Profile   *Profile `json:"profile"`
	Addons    []string `json:"addons,omitempty"`   // add-ons chosen with the package (ADR-0215)
	Currency  string   `json:"currency,omitempty"` // ADR-0228
	// ADR-0229: the price of the domain bought with the hosting, without the availability check of the order.
	Domain       string `json:"domain,omitempty"`
	DomainAction string `json:"domain_action,omitempty"`
	DomainYears  int    `json:"domain_years,omitempty"`
	Bundle       string `json:"bundle,omitempty"` // ADR-0238
}

// Quote is the price the order form shows before ordering: list price, discount, tax and total.
func (s *Service) Quote(ctx context.Context, c auth.Client, in QuoteInput) (Charge, error) {
	if in.Coupon != "" { // only coupon checks count, so codes cannot be guessed quickly; prices alone are public anyway
		if err := s.limit(c); err != nil {
			return Charge{}, err
		}
	}
	if err := s.applyBundle(ctx, in.Bundle, &in.PackageID, &in.Cycle, &in.Coupon, &in.Addons); err != nil {
		return Charge{}, err
	}
	pl, err := s.plans(ctx, true, in.PackageID)
	if err != nil {
		return Charge{}, err
	}
	if len(pl) == 0 {
		return Charge{}, bad("package_id", "this package is not for sale")
	}
	if pl[0], err = s.inCurrency(ctx, pl[0], in.Currency); err != nil {
		return Charge{}, err
	}
	if in.Cycle == "" {
		in.Cycle = pl[0].Cycle
	}
	price, ok := priceFor(pl[0], in.Cycle)
	if !ok {
		return Charge{}, bad("cycle", "this package is not sold on that cycle")
	}
	var buyer Profile
	if in.Profile != nil {
		if buyer, err = cleanProfile(*in.Profile); err != nil {
			return Charge{}, err
		}
	}
	pr, err := s.pricing(ctx, pl[0], price, in.Cycle, "", in.Coupon, in.Addons, buyer)
	if err != nil || in.DomainAction == "" {
		return pr.Charge, err
	}
	_, tld, err := registrable(in.Domain)
	if err != nil {
		return Charge{}, err
	}
	dp, ok, err := s.domainPrice(ctx, tld)
	if err != nil {
		return Charge{}, err
	}
	if !ok {
		return Charge{}, bad("domain", "."+tld+" is not sold here")
	}
	years := in.DomainYears
	if years < 1 || in.DomainAction == "transfer" {
		years = 1
	}
	amount, err := s.domainAmountIn(ctx, dp, min(years, 10), pl[0].Currency)
	if err != nil {
		return Charge{}, err
	}
	return s.chargeFor(ctx, pr.Charge.PriceMinor+amount, pr.Charge.DiscountMinor, buyer)
}
