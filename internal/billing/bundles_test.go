package billing

import (
	"context"
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
)

// A bundle is a package on a cycle with add-ons and a hidden coupon, priced and ordered as one (ADR-0238).
func TestBundles(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	ad, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "Extra disk", PriceMinor: 200, Currency: "usd", Cycle: "monthly", Limits: map[string]int64{"disk_mb": 1024}, ForSale: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SaveCoupon(ctx, c, r.admin, Coupon{Code: "PACK", Kind: "percent", Value: 2000}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Bundle{
		{Name: "", PackageID: "PBIG", Cycle: "monthly"},
		{Name: "x", PackageID: "PHIDDEN", Cycle: "monthly"},
		{Name: "x", PackageID: "PBIG", Cycle: "yearly"},
		{Name: "x", PackageID: "PBIG", Cycle: "monthly", AddonIDs: []string{"nope"}},
		{Name: "x", PackageID: "PBIG", Cycle: "monthly", Coupon: "NOPE"},
	} {
		if _, err := r.s.SaveBundle(ctx, c, r.admin, bad); err == nil {
			t.Errorf("%+v was saved", bad)
		}
	}
	if _, err := r.s.SaveBundle(ctx, c, customer("x"), Bundle{Name: "x", PackageID: "PBIG", Cycle: "monthly"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer made a bundle: %v", err)
	}
	b, err := r.s.SaveBundle(ctx, c, r.admin, Bundle{Name: "Starter pack", Blurb: "Hosting and more disk", PackageID: "PBIG", Cycle: "monthly", AddonIDs: []string{ad.ID, ad.ID}, Coupon: "pack"})
	if err != nil || len(b.AddonIDs) != 1 || b.Coupon != "PACK" {
		t.Fatalf("%+v %v", b, err)
	}
	sb, err := r.s.StoreBundles(ctx)
	if err != nil || len(sb) != 1 || sb[0].PriceMinor != 700 || sb[0].DiscountMinor != 100 || sb[0].Package != "PBIG" || len(sb[0].Addons) != 1 {
		t.Fatalf("on the store: %+v %v", sb, err)
	}
	q, err := r.s.Quote(ctx, c, QuoteInput{Bundle: b.ID, PackageID: "PFREE"})
	if err != nil || q.TotalMinor != 600 {
		t.Fatalf("quote: %+v %v", q, err)
	}
	res, err := r.s.Place(ctx, c, OrderInput{Bundle: b.ID, PackageID: "PFREE", Email: "bea@example.com", Username: "bea", Domain: "bea.example.com", Password: "a long enough password 1"})
	if err != nil {
		t.Fatal(err)
	}
	var pkg, coupon, addons string
	var amount int64
	_ = r.db.R.QueryRow(`SELECT package_id, coupon, addons, amount_minor FROM orders WHERE id = ?`, res.ID).Scan(&pkg, &coupon, &addons, &amount)
	if pkg != "PBIG" || coupon != "PACK" || addons != `["`+ad.ID+`"]` || amount != 600 {
		t.Errorf("the order: %s %s %s %d", pkg, coupon, addons, amount)
	}
	if _, err := r.s.Quote(ctx, c, QuoteInput{Bundle: "nope"}); err == nil {
		t.Error("an unknown bundle was priced")
	}
	// A bundle whose package is no longer sold leaves the store.
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: false}); err != nil {
		t.Fatal(err)
	}
	if sb, _ = r.s.StoreBundles(ctx); len(sb) != 0 {
		t.Errorf("an unsold bundle is shown: %+v", sb)
	}
	if err := r.s.DeleteBundle(ctx, c, r.admin, b.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := r.s.Bundles(ctx, r.admin); len(l) != 0 {
		t.Errorf("after removing: %+v", l)
	}
}
