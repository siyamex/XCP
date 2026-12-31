package billing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func customer(acc string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: "U-" + acc, Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
}

// payByStripe opens Stripe for an unpaid invoice and sends the webhook for it.
func (r *rig) payByStripe(id string, amount int) {
	r.t.Helper()
	if _, err := r.s.Pay(context.Background(), auth.Client{}, id, PayInput{Method: "stripe"}); err != nil {
		r.t.Fatal(err)
	}
	if err := r.hook(completed("evt_"+id, id, "cs_"+fmt.Sprint(len(r.forms)), amount, "usd")); err != nil {
		r.t.Fatal(err)
	}
	for range 6000 {
		if st, _ := r.status(id); st == Active && r.idle() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	var e string
	_ = r.db.R.QueryRow(`SELECT group_concat(status || ':' || COALESCE(error, ''), ' / ') FROM jobs`).Scan(&e)
	r.t.Fatalf("invoice %s not active; jobs: %s", id, e)
}

func TestCouponsAndQuote(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	for _, bad := range []Coupon{
		{Code: "X", Kind: "percent", Value: 20000},
		{Code: "X", Kind: "fixed", Value: 100},
		{Code: "", Kind: "percent", Value: 1000},
	} {
		if _, err := r.s.SaveCoupon(ctx, c, r.admin, bad); err == nil {
			t.Fatalf("coupon %+v was accepted", bad)
		}
	}
	if _, err := r.s.SaveCoupon(ctx, c, customer("A"), Coupon{Code: "TEN", Kind: "percent", Value: 1000}); err == nil {
		t.Fatal("a customer made a coupon")
	}
	if _, err := r.s.SaveCoupon(ctx, c, r.admin, Coupon{Code: "ten", Kind: "percent", Value: 1000, MaxUses: 1}); err != nil {
		t.Fatal(err)
	}
	q, err := r.s.Quote(ctx, c, QuoteInput{PackageID: "PBIG", Coupon: "Ten"})
	if err != nil || q.PriceMinor != 500 || q.DiscountMinor != 50 || q.TotalMinor != 450 {
		t.Fatalf("quote: %+v %v", q, err)
	}
	if _, err := r.s.Quote(ctx, c, QuoteInput{PackageID: "PBIG", Coupon: "NOPE"}); err == nil {
		t.Fatal("an unknown coupon was quoted")
	}
	res, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "cy@example.com", Username: "cy", Domain: "cy.example.com", Password: "a long enough password 1", Coupon: "ten"})
	if err != nil {
		t.Fatal(err)
	}
	if f := r.forms[len(r.forms)-1]; f["line_items[0][price_data][unit_amount]"][0] != "450" {
		t.Fatalf("Stripe was asked for %v", f["line_items[0][price_data][unit_amount]"])
	}
	if err := r.hook(completed("evt_cy", res.ID, "cs_"+fmt.Sprint(len(r.forms)), 450, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	l, _ := r.s.Coupons(ctx, r.admin)
	if len(l) != 1 || l[0].Uses != 1 {
		t.Fatalf("coupons after use: %+v", l)
	}
	if _, err := r.s.Quote(ctx, c, QuoteInput{PackageID: "PBIG", Coupon: "TEN"}); err == nil {
		t.Fatal("a used-up coupon was quoted")
	}
	if err := r.s.DeleteCoupon(ctx, c, r.admin, "TEN"); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeNowIsProrated(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, until := r.monthlyCustomer("uma")
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PHIDDEN", PriceInput{PriceMinor: 1100, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	me := customer(acc)
	if _, err := r.s.UpgradeMine(ctx, c, me, UpgradeInput{PackageID: "PFREE"}); err == nil {
		t.Fatal("a cheaper package was taken as an upgrade")
	}
	now := until.AddDate(0, -1, 0).Add(until.Sub(until.AddDate(0, -1, 0)) / 2) // half way through the month
	r.s.now = func() time.Time { return now }
	first, err := r.s.UpgradeMine(ctx, c, me, UpgradeInput{PackageID: "PHIDDEN"})
	if err != nil || first.Status != AwaitingPayment {
		t.Fatalf("upgrade: %+v %v", first, err)
	}
	res, err := r.s.UpgradeMine(ctx, c, me, UpgradeInput{PackageID: "PHIDDEN"}) // a second try replaces the first
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := r.status(first.ID); st != Cancelled {
		t.Fatalf("the first upgrade invoice is %s", st)
	}
	inv, err := r.s.Invoice(ctx, res.ID)
	if err != nil || inv.AmountMinor != 300 || inv.Kind != "upgrade" || len(inv.Lines) != 1 {
		t.Fatalf("upgrade invoice (half of 600 more): %+v %v", inv, err)
	}
	r.payByStripe(res.ID, 300)
	r.accts.mu.Lock()
	last := r.accts.updated[len(r.accts.updated)-1]
	r.accts.mu.Unlock()
	var pkg string
	var amount int64
	_ = r.db.R.QueryRow(`SELECT package_id, amount_minor FROM subscriptions WHERE account_id = ?`, acc).Scan(&pkg, &amount)
	if last.PackageID != "PHIDDEN" || pkg != "PHIDDEN" || amount != 1100 {
		t.Fatalf("after the upgrade: moved to %s, subscription %s at %d", last.PackageID, pkg, amount)
	}
	if until2, _ := r.subscription(acc); !until2.Equal(until) {
		t.Fatalf("an upgrade changed the paid time: %v, was %v", until2, until)
	}
}

// Cancelling withdraws an unpaid upgrade too: the customer was told no more payments are asked.
func TestCancelWithdrawsAnOpenUpgrade(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, _ := r.monthlyCustomer("uma")
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PHIDDEN", PriceInput{PriceMinor: 1100, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	me := customer(acc)
	up, err := r.s.UpgradeMine(ctx, c, me, UpgradeInput{PackageID: "PHIDDEN"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.SetCancelled(ctx, c, me, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.status(up.ID); st != Cancelled {
		t.Fatalf("the upgrade invoice is %s after cancelling", st)
	}
}

func TestDowngradeNowGivesCredit(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, until := r.monthlyCustomer("vic")
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PHIDDEN", PriceInput{PriceMinor: 100, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	me := customer(acc)
	if _, err := r.s.UpgradeMine(ctx, c, me, UpgradeInput{PackageID: "PHIDDEN"}); err == nil {
		t.Fatal("a cheaper package was taken as an upgrade")
	}
	now := until.AddDate(0, -1, 0).Add(until.Sub(until.AddDate(0, -1, 0)) / 2) // half way through the month
	r.s.now = func() time.Time { return now }
	got, err := r.s.DowngradeMine(ctx, c, me, UpgradeInput{PackageID: "PHIDDEN"})
	if err != nil || got.CreditMinor != 200 || got.Currency != "usd" {
		t.Fatalf("downgrade (half of 400 less): %+v %v", got, err)
	}
	r.accts.mu.Lock()
	last := r.accts.updated[len(r.accts.updated)-1]
	r.accts.mu.Unlock()
	var pkg string
	var amount int64
	_ = r.db.R.QueryRow(`SELECT package_id, amount_minor FROM subscriptions WHERE account_id = ?`, acc).Scan(&pkg, &amount)
	if last.PackageID != "PHIDDEN" || pkg != "PHIDDEN" || amount != 100 {
		t.Fatalf("after the downgrade: moved to %s, subscription %s at %d", last.PackageID, pkg, amount)
	}
	cr, err := r.s.credit(ctx, acc)
	if err != nil || len(cr.Balance) != 1 || cr.Balance[0].AmountMinor != 200 {
		t.Fatalf("credit: %+v %v", cr, err)
	}
	if until2, _ := r.subscription(acc); !until2.Equal(until) {
		t.Fatal("a downgrade changed the paid time")
	}
	if _, err := r.s.DowngradeMine(ctx, c, me, UpgradeInput{PackageID: "PBIG"}); err == nil {
		t.Fatal("a dearer package was taken as a downgrade")
	}
}

func TestProrate(t *testing.T) {
	until := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		now  time.Time
		want int64
	}{
		{time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), 280},  // a whole period left
		{time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC), 140}, // half
		{time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), 280},  // past the end: the whole difference
		{time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 280},  // paid ahead: never more than one period
	} {
		if got := prorate(280, until, "monthly", tc.now); got != tc.want {
			t.Errorf("prorate at %v = %d, want %d", tc.now, got, tc.want)
		}
	}
}

func TestAddonsRaiseRenewLapseAndStop(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 7, GraceDays: 3}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "Shell", PriceMinor: 100, Currency: "usd", Cycle: "monthly", Limits: map[string]int64{"shell": 1}}); err == nil {
		t.Fatal("an add-on raising a yes/no limit was accepted")
	}
	ad, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "10 GB disk", PriceMinor: 200, Currency: "USD", Cycle: "monthly", Limits: map[string]int64{"disk_mb": 10240}, ForSale: true})
	if err != nil {
		t.Fatal(err)
	}
	keep, _ := r.monthlyCustomer("kim")
	drop, _ := r.monthlyCustomer("dan")
	if _, err := r.s.BuyAddon(ctx, c, customer("NOSUB"), ad.ID); err == nil {
		t.Fatal("an account not billed here bought an add-on")
	}
	var rows []string
	for _, acc := range []string{keep, drop} {
		res, err := r.s.BuyAddon(ctx, c, customer(acc), ad.ID)
		if err != nil || res.Status != AwaitingPayment {
			t.Fatalf("buy: %+v %v", res, err)
		}
		r.payByStripe(res.ID, 200)
		mine, _ := r.s.AddonsMine(ctx, customer(acc))
		if len(mine.ForSale) != 1 || len(mine.Mine) != 1 || mine.Mine[0].State != "active" || mine.Mine[0].Limits["disk_mb"] != 10240 {
			t.Fatalf("my add-ons: %+v", mine)
		}
		rows = append(rows, mine.Mine[0].ID)
	}
	r.accts.mu.Lock()
	applied := slices.Clone(r.accts.applied)
	r.accts.mu.Unlock()
	if !slices.Contains(applied, keep) || !slices.Contains(applied, drop) {
		t.Fatalf("accounts not applied after the add-on: %v", applied)
	}
	// dan stops theirs; kim's renews and is not paid.
	if err := r.s.CancelMyAddon(ctx, c, customer(keep), rows[1]); err == nil {
		t.Fatal("a customer stopped someone else's add-on")
	}
	if err := r.s.CancelMyAddon(ctx, c, customer(drop), rows[1]); err != nil {
		t.Fatal(err)
	}
	l, _ := r.s.AccountAddons(ctx, r.admin, keep)
	end := l[0].PaidUntil
	r.s.now = func() time.Time { return end.AddDate(0, 0, -3) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	var open, stopped int
	_ = r.db.R.QueryRow(`SELECT count(*) FROM orders WHERE kind = 'addon' AND domain = ? AND status = ?`, rows[0], AwaitingPayment).Scan(&open)
	_ = r.db.R.QueryRow(`SELECT count(*) FROM orders WHERE kind = 'addon' AND domain = ?`, rows[1]).Scan(&stopped)
	if open != 1 || stopped != 0 {
		t.Fatalf("renewal invoices: %d for the kept add-on (want 1), %d for the stopped one (want 0)", open, stopped)
	}
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil { // not twice
		t.Fatal(err)
	}
	_ = r.db.R.QueryRow(`SELECT count(*) FROM orders WHERE kind = 'addon' AND domain = ? AND status = ?`, rows[0], AwaitingPayment).Scan(&open)
	if open != 1 {
		t.Fatalf("%d open renewal invoices after a second run", open)
	}
	r.s.now = func() time.Time { return end.AddDate(0, 0, 4) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"lapsed", "cancelled"} {
		var st string
		_ = r.db.R.QueryRow(`SELECT state FROM account_addons WHERE id = ?`, rows[i]).Scan(&st)
		if st != want {
			t.Fatalf("add-on %d is %s, want %s", i, st, want)
		}
	}
	_ = r.db.R.QueryRow(`SELECT count(*) FROM orders WHERE kind = 'addon' AND domain = ? AND status = ?`, rows[0], AwaitingPayment).Scan(&open)
	if open != 0 {
		t.Fatal("the lapsed add-on's invoice is still open")
	}
}

func TestManualInvoice(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mb mailbox
	mb.use(r)
	acc, _ := r.monthlyCustomer("mo")
	for _, bad := range []ManualInvoiceInput{
		{AccountID: acc, Currency: "usd"},
		{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Refund", AmountMinor: -100}}},
		{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "<b>x</b>", AmountMinor: 100}}},
		{AccountID: acc, Currency: "usd", DueDays: 91, Lines: []Line{{Description: "x", AmountMinor: 100}}},
	} {
		if _, err := r.s.CreateInvoice(ctx, c, r.admin, bad); err == nil {
			t.Fatalf("invoice %+v was accepted", bad)
		}
	}
	in := ManualInvoiceInput{AccountID: acc, Currency: "usd", DueDays: 7, Lines: []Line{{Description: "Migration", AmountMinor: 1000}, {Description: "Loyalty", AmountMinor: -200}}}
	if _, err := r.s.CreateInvoice(ctx, c, customer(acc), in); err == nil {
		t.Fatal("a customer billed themselves")
	}
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, in)
	if err != nil || inv.Status != AwaitingPayment || inv.DueMinor != 800 || len(inv.Lines) != 2 || inv.Kind != "manual" {
		t.Fatalf("manual invoice: %+v %v", inv, err)
	}
	if want := 7 * 24 * time.Hour; inv.DueAt == nil || inv.DueAt.Sub(inv.Created) < want-time.Minute {
		t.Fatalf("due %v, made %v", inv.DueAt, inv.Created)
	}
	r.payByStripe(inv.ID, 800)
	// With enough credit it is paid at once.
	if _, err := r.s.AddCredit(ctx, c, r.admin, acc, CreditInput{AmountMinor: 500, Currency: "usd", Reason: "goodwill"}); err != nil {
		t.Fatal(err)
	}
	inv2, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Restore", AmountMinor: 500}}})
	if err != nil {
		t.Fatal(err)
	}
	r.waitStatus(inv2.ID, Active)
	if s := mb.subjects(); strings.Count(s, "New invoice") != 1 {
		t.Fatalf("mails: %s", s)
	}
}
