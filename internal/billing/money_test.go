package billing

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestCharge(t *testing.T) {
	rules := []TaxRule{{Country: "DE", Name: "MwSt", BP: 1900}, {Country: "*", Name: "VAT", BP: 2000}}
	for _, c := range []struct {
		name string
		tax  Tax
		sl   Seller
		buy  Profile
		want Charge
	}{
		{"no tax", Tax{}, Seller{}, Profile{}, Charge{PriceMinor: 1000, NetMinor: 1000, TotalMinor: 1000}},
		{
			"old single rate, included",
			Tax{},
			Seller{TaxName: "VAT", TaxBP: 2000},
			Profile{},
			Charge{PriceMinor: 1000, NetMinor: 833, TaxMinor: 167, TotalMinor: 1000, TaxName: "VAT", TaxBP: 2000},
		},
		{
			"added on top, by country",
			Tax{Exclusive: true, Rules: rules},
			Seller{},
			Profile{Country: "DE"},
			Charge{PriceMinor: 1000, NetMinor: 1000, TaxMinor: 190, TotalMinor: 1190, TaxName: "MwSt", TaxBP: 1900},
		},
		{
			"added on top, any other country",
			Tax{Exclusive: true, Rules: rules},
			Seller{},
			Profile{Country: "US"},
			Charge{PriceMinor: 1000, NetMinor: 1000, TaxMinor: 200, TotalMinor: 1200, TaxName: "VAT", TaxBP: 2000},
		},
		{
			"only listed countries",
			Tax{Exclusive: true, Rules: rules[:1]},
			Seller{},
			Profile{Country: "US"},
			Charge{PriceMinor: 1000, NetMinor: 1000, TotalMinor: 1000},
		},
		{
			"EU business elsewhere: reverse charge",
			Tax{Exclusive: true, Rules: rules, Country: "FR", ReverseCharge: true},
			Seller{},
			Profile{Country: "DE", TaxID: "DE123", vatOK: true},
			Charge{PriceMinor: 1000, NetMinor: 1000, TotalMinor: 1000, TaxName: "MwSt", ReverseCharge: true},
		},
		{
			"reverse charge on a price with tax in it",
			Tax{Rules: rules, Country: "FR", ReverseCharge: true},
			Seller{},
			Profile{Country: "DE", TaxID: "DE123", vatOK: true},
			Charge{PriceMinor: 1190, NetMinor: 1000, TotalMinor: 1000, TaxName: "MwSt", ReverseCharge: true},
		},
		{
			"a tax ID VIES does not know: tax",
			Tax{Exclusive: true, Rules: rules, Country: "FR", ReverseCharge: true},
			Seller{},
			Profile{Country: "DE", TaxID: "DE999"},
			Charge{PriceMinor: 1000, NetMinor: 1000, TaxMinor: 190, TotalMinor: 1190, TaxName: "MwSt", TaxBP: 1900},
		},
		{
			"same country business: tax",
			Tax{Exclusive: true, Rules: rules, Country: "DE", ReverseCharge: true},
			Seller{},
			Profile{Country: "DE", TaxID: "DE123"},
			Charge{PriceMinor: 1000, NetMinor: 1000, TaxMinor: 190, TotalMinor: 1190, TaxName: "MwSt", TaxBP: 1900},
		},
		{
			"discount before tax",
			Tax{Exclusive: true, Rules: rules},
			Seller{},
			Profile{Country: "DE"},
			Charge{PriceMinor: 1000, DiscountMinor: 200, NetMinor: 800, TaxMinor: 152, TotalMinor: 952, TaxName: "MwSt", TaxBP: 1900},
		},
	} {
		price, discount := int64(1000), c.want.DiscountMinor
		if c.want.PriceMinor != 1000 {
			price = c.want.PriceMinor
		}
		if got := charge(c.tax, c.sl, price, discount, c.buy); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
	if _, err := cleanTax(Tax{Rules: []TaxRule{{Country: "DE", Name: "MwSt", BP: 1900}, {Country: "de", Name: "x", BP: 1}}}); err == nil {
		t.Error("two rules for one country")
	}
	if _, err := cleanTax(Tax{ReverseCharge: true}); err == nil {
		t.Error("reverse charge without the seller's country")
	}
}

func TestCyclesAndProfileOnOrder(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{Currency: "eur", ForSale: true, Cycles: []CyclePrice{{"once", 1}, {"monthly", 2}}}); err == nil {
		t.Fatal("once mixed with a recurring cycle")
	}
	pl, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{Currency: "eur", ForSale: true, Cycles: []CyclePrice{{"yearly", 10000}, {"monthly", 1000}, {"triennially", 25000}}})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Cycle != "yearly" || pl.PriceMinor != 10000 || len(pl.Cycles) != 3 || pl.Cycles[0].Cycle != "monthly" || pl.Cycles[2].Cycle != "triennially" {
		t.Fatalf("plan: %+v", pl)
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Tax: &Tax{Exclusive: true, Rules: []TaxRule{{Country: "DE", Name: "MwSt", BP: 1900}}}}); err != nil {
		t.Fatal(err)
	}
	in := OrderInput{PackageID: "PBIG", Email: "t@example.com", Username: "tri", Domain: "tri.example.com", Password: "a long enough password 1", Cycle: "weekly"}
	if _, err := r.s.Place(ctx, c, in); err == nil {
		t.Fatal("a cycle the package is not sold on")
	}
	in.Cycle, in.Profile = "triennially", &Profile{Name: "Tri Ltd", Country: "de", Address: "Weg 1"}
	o, err := r.s.Place(ctx, c, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.forms[len(r.forms)-1]["line_items[0][price_data][unit_amount]"][0]; got != "29750" {
		t.Fatalf("charged %s, want 25000 + 19%%", got)
	}
	if err := r.hook(completed("evt_t", o.ID, "cs_"+strconv.Itoa(len(r.forms)), 29750, "eur")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	var acc string
	_ = r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, o.ID).Scan(&acc)
	var amount int64
	var cycle, until string
	if err := r.db.R.QueryRow(`SELECT amount_minor, cycle, paid_until FROM subscriptions WHERE account_id = ?`, acc).Scan(&amount, &cycle, &until); err != nil {
		t.Fatal(err)
	}
	u, _ := store.ParseTime(until)
	if amount != 25000 || cycle != "triennially" || u.Before(time.Now().AddDate(3, 0, -2)) {
		t.Fatalf("subscription: %d %s %s", amount, cycle, until)
	}
	pr, err := profileOf(ctx, r.db.R, acc)
	if err != nil || pr.Name != "Tri Ltd" || pr.Country != "DE" {
		t.Fatalf("profile: %+v %v", pr, err)
	}
	rc, err := r.s.Receipt(ctx, o.ID)
	if err != nil || rc.NetMinor != 25000 || rc.TaxMinor != 4750 || rc.TaxName != "MwSt" || rc.Buyer == nil || rc.Buyer.Name != "Tri Ltd" || rc.Cycle != "triennially" {
		t.Fatalf("receipt: %+v %v", rc, err)
	}
	// The customer changes their details; the receipt keeps the old ones.
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	if _, err := r.s.SetMyProfile(ctx, c, me, Profile{Name: "New Name", Country: "Germany"}); err == nil {
		t.Fatal("a country that is not a code")
	}
	if _, err := r.s.SetMyProfile(ctx, c, me, Profile{Name: "New Name", Country: "AT"}); err != nil {
		t.Fatal(err)
	}
	if rc, _ := r.s.Receipt(ctx, o.ID); rc.Buyer.Name != "Tri Ltd" {
		t.Fatal("the receipt changed with the profile")
	}
	if _, err := r.s.AccountProfile(ctx, me, acc); err == nil {
		t.Fatal("a customer used the admin's call")
	}
}

// ADR-0212: a region's rule beats its country's, and a second tax is charged on the net or, compound, on the net and the first tax.
func TestRegionalAndCompoundTax(t *testing.T) {
	rules := []TaxRule{
		{Country: "CA", Name: "GST", BP: 500},
		{Country: "CA", Region: "QC", Name: "GST", BP: 500, Name2: "QST", BP2: 998},
		{Country: "CA", Region: "PE", Name: "GST", BP: 500, Name2: "PST", BP2: 1000, Compound: true},
	}
	ex, in := Tax{Exclusive: true, Rules: rules}, Tax{Rules: rules}
	for _, c := range []struct {
		name string
		tax  Tax
		buy  Profile
		want Charge
	}{
		{"country rule", ex, Profile{Country: "CA", Region: "ON"}, Charge{PriceMinor: 10000, NetMinor: 10000, TaxMinor: 500, TotalMinor: 10500, TaxName: "GST", TaxBP: 500}},
		{
			"region, two taxes on the net", ex,
			Profile{Country: "CA", Region: "qc"},
			Charge{PriceMinor: 10000, NetMinor: 10000, TaxMinor: 500 + 998, TotalMinor: 11498, TaxName: "GST", TaxBP: 500, Tax2Name: "QST", Tax2BP: 998, Tax2Minor: 998},
		},
		{
			"compound: the second on net plus the first", ex,
			Profile{Country: "CA", Region: "PE"},
			Charge{PriceMinor: 10000, NetMinor: 10000, TaxMinor: 500 + 1050, TotalMinor: 11550, TaxName: "GST", TaxBP: 500, Tax2Name: "PST", Tax2BP: 1000, Tax2Minor: 1050},
		},
		{
			"included, compound: the parts add up", in,
			Profile{Country: "CA", Region: "PE"},
			Charge{PriceMinor: 11550, NetMinor: 10000, TaxMinor: 1550, TotalMinor: 11550, TaxName: "GST", TaxBP: 500, Tax2Name: "PST", Tax2BP: 1000, Tax2Minor: 1050},
		},
	} {
		price := int64(10000)
		if !c.tax.Exclusive {
			price = 11550
		}
		if got := charge(c.tax, Seller{}, price, 0, c.buy); got != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
	for _, bad := range []TaxRule{
		{Country: "*", Region: "QC", Name: "GST", BP: 500},
		{Country: "CA", Name: "GST", BP: 500, BP2: 100},
		{Country: "CA", Name: "GST", BP: 500, Compound: true},
	} {
		if _, err := cleanTax(Tax{Rules: []TaxRule{bad}}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if _, err := cleanTax(Tax{Rules: []TaxRule{{Country: "CA", Region: "QC", Name: "GST", BP: 500}, {Country: "CA", Region: "qc", Name: "GST", BP: 500}}}); err == nil {
		t.Error("the same region twice")
	}
}
