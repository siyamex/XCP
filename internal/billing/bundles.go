package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

const maxBundles = 20

// Bundle is an offer of the admins' store: a package on a cycle with add-ons, and a coupon for the deal price (ADR-0238).
type Bundle struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Blurb     string   `json:"blurb"`
	PackageID string   `json:"package_id"`
	Cycle     string   `json:"cycle"`
	AddonIDs  []string `json:"addon_ids"`
	Coupon    string   `json:"coupon"`
}

// StoreBundle is a bundle as buyers see it: what is in it and what it costs, without its coupon.
type StoreBundle struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Blurb         string   `json:"blurb"`
	PackageID     string   `json:"package_id"`
	Package       string   `json:"package"`
	Cycle         string   `json:"cycle"`
	Addons        []string `json:"addons"` // their names
	Currency      string   `json:"currency"`
	PriceMinor    int64    `json:"price_minor"`    // the parts at list price, for the first period
	DiscountMinor int64    `json:"discount_minor"` // what the bundle takes off
}

func (s *Service) bundles(ctx context.Context, id string) ([]Bundle, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, name, blurb, package_id, cycle, addon_ids, coupon FROM store_bundles WHERE ? = '' OR id = ? ORDER BY created_at`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bundle{}
	for rows.Next() {
		var b Bundle
		var addons string
		if err := rows.Scan(&b.ID, &b.Name, &b.Blurb, &b.PackageID, &b.Cycle, &addons, &b.Coupon); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(addons), &b.AddonIDs)
		out = append(out, b)
	}
	return out, rows.Err()
}

// Bundles lists the bundles, for admins.
func (s *Service) Bundles(ctx context.Context, p *auth.Principal) ([]Bundle, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	return s.bundles(withSeller(ctx, ""), "")
}

// SaveBundle adds a bundle (no id) or changes one. Its package, cycle, add-ons and coupon must be on sale now.
func (s *Service) SaveBundle(ctx context.Context, c auth.Client, p *auth.Principal, in Bundle) (Bundle, error) {
	if err := admin(p); err != nil {
		return Bundle{}, err
	}
	ctx = withSeller(ctx, "")
	in.Name, in.Blurb, in.Coupon = strings.TrimSpace(in.Name), strings.TrimSpace(in.Blurb), couponCode(in.Coupon)
	if in.Name == "" || !plainText(in.Name, 60) {
		return Bundle{}, bad("name", "a name of up to 60 characters")
	}
	if !plainText(in.Blurb, 300) {
		return Bundle{}, bad("blurb", "up to 300 characters of plain text")
	}
	if len(in.AddonIDs) > 5 {
		return Bundle{}, bad("addon_ids", "at most 5 add-ons, as an order")
	}
	slices.Sort(in.AddonIDs)
	in.AddonIDs = slices.Compact(in.AddonIDs)
	if in.AddonIDs == nil {
		in.AddonIDs = []string{}
	}
	if _, err := s.bundlePrice(ctx, in); err != nil {
		return Bundle{}, err
	}
	addons, _ := json.Marshal(in.AddonIDs)
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if in.ID == "" {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM store_bundles`).Scan(&n); err != nil {
				return err
			}
			if n >= maxBundles {
				return apperr.NewConflict("limit_reached", "at most 20 bundles")
			}
			in.ID = ids.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO store_bundles (id, name, blurb, package_id, cycle, addon_ids, coupon, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				in.ID, in.Name, in.Blurb, in.PackageID, in.Cycle, string(addons), in.Coupon, store.FormatTime(s.now())); err != nil {
				return err
			}
		} else if err := execOne(ctx, tx, `UPDATE store_bundles SET name = ?, blurb = ?, package_id = ?, cycle = ?, addon_ids = ?, coupon = ? WHERE id = ?`,
			in.Name, in.Blurb, in.PackageID, in.Cycle, string(addons), in.Coupon, in.ID); err != nil {
			return err
		}
		e := event(c, p, "store.bundle", in.ID, map[string]any{"name": in.Name, "package_id": in.PackageID, "cycle": in.Cycle})
		e.TargetType = "bundle"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return in, err
}

// DeleteBundle removes a bundle; orders placed with it are not changed.
func (s *Service) DeleteBundle(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := execOne(ctx, tx, `DELETE FROM store_bundles WHERE id = ?`, id); err != nil {
			return err
		}
		e := event(c, p, "store.bundle_delete", id, nil)
		e.TargetType = "bundle"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// bundlePrice prices a bundle as the order form would, which also checks every part is on sale.
func (s *Service) bundlePrice(ctx context.Context, b Bundle) (StoreBundle, error) {
	pl, err := s.plans(ctx, true, b.PackageID)
	if err != nil {
		return StoreBundle{}, err
	}
	if len(pl) == 0 {
		return StoreBundle{}, bad("package_id", "a package for sale")
	}
	price, ok := priceFor(pl[0], b.Cycle)
	if !ok || b.Cycle == "" {
		return StoreBundle{}, bad("cycle", "a cycle the package is sold on")
	}
	pr, err := s.pricing(ctx, pl[0], price, b.Cycle, "", b.Coupon, b.AddonIDs, Profile{})
	if err != nil {
		return StoreBundle{}, err
	}
	out := StoreBundle{
		ID: b.ID, Name: b.Name, Blurb: b.Blurb, PackageID: b.PackageID, Package: pl[0].Name, Cycle: b.Cycle, Addons: []string{},
		Currency: pl[0].Currency, PriceMinor: pr.Charge.PriceMinor, DiscountMinor: pr.Charge.DiscountMinor,
	}
	for _, a := range pr.Addons {
		out.Addons = append(out.Addons, a.Name)
	}
	return out, nil
}

// StoreBundles are the bundles buyers may order now; one whose parts are no longer on sale is left out.
func (s *Service) StoreBundles(ctx context.Context) ([]StoreBundle, error) {
	out := []StoreBundle{}
	if sellerOf(ctx) != "" {
		return out, nil
	}
	l, err := s.bundles(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, b := range l {
		if sb, err := s.bundlePrice(ctx, b); err == nil {
			out = append(out, sb)
		}
	}
	return out, nil
}

// applyBundle puts a bundle's package, cycle, add-ons and coupon into an order or a price preview.
func (s *Service) applyBundle(ctx context.Context, id string, pkg, cycle, coupon *string, addons *[]string) error {
	if id == "" {
		return nil
	}
	if sellerOf(ctx) != "" {
		return bad("bundle", "this store has no bundles")
	}
	l, err := s.bundles(ctx, id)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return bad("bundle", "no such bundle")
	}
	b := l[0]
	*pkg, *cycle, *coupon, *addons = b.PackageID, b.Cycle, b.Coupon, b.AddonIDs
	return nil
}
