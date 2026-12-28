package billing

import (
	"context"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
)

func ptrTo[T any](v T) *T { return &v }

// ADR-0215: setup fees, add-ons at order, questions, terms, hidden packages, stock, once per customer.
func TestCatalogueCheckout(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{IP: "198.51.100.7"}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Page: &Page{TermsURL: "https://example.com/terms"}}); err != nil {
		t.Fatal(err)
	}
	_, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{
		PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly",
		Category: ptrTo("Shared hosting"), SetupMinor: ptrTo(int64(1000)), Hidden: ptrTo(true), Stock: ptrTo(2), OncePerCustomer: ptrTo(true),
		Fields: &[]Field{{ID: "site", Label: "What is the site for?", Required: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "once", TrialDays: ptrTo(7)}); err == nil {
		t.Fatal("a trial on a one-off price was saved")
	}
	cat, _ := r.s.Catalogue(ctx)
	for _, p := range cat {
		if p.PackageID == "PBIG" {
			t.Fatal("a hidden package is listed")
		}
	}
	if p, err := r.s.CataloguePlan(ctx, "PBIG"); err != nil || p.Category != "Shared hosting" || p.SetupMinor != 1000 || len(p.Fields) != 1 {
		t.Fatalf("by its link: %+v %v", p, err)
	}
	disk, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "Extra disk", PriceMinor: 200, Currency: "usd", Cycle: "monthly", Limits: map[string]int64{"disk_mb": 1024}, ForSale: true})
	if err != nil {
		t.Fatal(err)
	}
	in := OrderInput{PackageID: "PBIG", Email: "kim@example.com", Username: "kim", Domain: "kim.example.com", Password: "a long enough password 1", Addons: []string{disk.ID}}
	if _, err := r.s.Place(ctx, c, in); err == nil {
		t.Fatal("ordered without answering or accepting the terms")
	}
	in.Answers, in.AcceptTerms = map[string]string{"site": "a bakery"}, true
	res, err := r.s.Place(ctx, c, in)
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := r.s.Invoice(ctx, res.ID)
	if inv.AmountMinor != 1700 || len(inv.Lines) != 3 || inv.Lines[1].Description != "Setup fee" {
		t.Fatalf("%d %+v", inv.AmountMinor, inv.Lines)
	}
	if _, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "KIM@example.com", Username: "kim2", Domain: "kim2.example.com", Password: "a long enough password 1", Answers: in.Answers, AcceptTerms: true}); !isConflict(err, "once_per_customer") {
		t.Fatalf("a second order: %v", err)
	}
	if err := r.hook(completed("evt_k", res.ID, "cs_1", 1700, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	acc := ""
	_ = r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, res.ID).Scan(&acc)
	var subAmount int64
	var addons, stock int
	_ = r.db.R.QueryRow(`SELECT amount_minor FROM subscriptions WHERE account_id = ?`, acc).Scan(&subAmount)
	_ = r.db.R.QueryRow(`SELECT COUNT(*) FROM account_addons WHERE account_id = ? AND state = 'active'`, acc).Scan(&addons)
	_ = r.db.R.QueryRow(`SELECT stock FROM store_prices WHERE package_id = 'PBIG'`).Scan(&stock)
	if subAmount != 500 || addons != 1 || stock != 1 {
		t.Fatalf("renewal %d, add-ons %d, stock %d", subAmount, addons, stock)
	}
	if os, _ := r.s.Orders(ctx, r.admin); len(os[0].Answers) != 1 || os[0].Answers[0].Answer != "a bakery" {
		t.Fatalf("%+v", os[0])
	}
	var terms string
	_ = r.db.R.QueryRow(`SELECT terms_url FROM orders WHERE id = ?`, res.ID).Scan(&terms)
	if terms != "https://example.com/terms" {
		t.Fatalf("terms %q", terms)
	}
	// Sold out.
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly", Stock: ptrTo(0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "lee@example.com", Username: "lee", Domain: "lee.example.com", Password: "a long enough password 1", Answers: in.Answers, AcceptTerms: true}); !isConflict(err, "sold_out") {
		t.Fatalf("sold out: %v", err)
	}
}

// ADR-0215: a free trial sets the account up at once and invoices when it ends; a flagged order waits for approval.
func TestTrialAndApproval(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{IP: "203.0.113.9"}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly", TrialDays: ptrTo(14)}); err != nil {
		t.Fatal(err)
	}
	res := r.order("PBIG", "tia")
	r.waitStatus(res.ID, Active)
	var until string
	var amount int64
	_ = r.db.R.QueryRow(`SELECT s.paid_until, s.amount_minor FROM subscriptions s JOIN orders o ON o.account_id = s.account_id WHERE o.id = ?`, res.ID).Scan(&until, &amount)
	if u, _ := time.Parse(time.RFC3339, until); amount != 500 || u.Sub(r.s.now()) > 15*24*time.Hour || u.Sub(r.s.now()) < 13*24*time.Hour {
		t.Fatalf("trial until %s at %d", until, amount)
	}
	if _, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "tia@example.com", Username: "tia2", Domain: "tia2.example.com", Password: "a long enough password 1"}); !isConflict(err, "once_per_customer") {
		t.Fatalf("a second trial: %v", err)
	}

	// Blocked buyers are refused; every order reviewed waits until approved.
	fraud := FraudConf{ReviewAll: true, Block: []string{"@spam.example", "192.0.2.0/24"}}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Fraud: &fraud}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly", TrialDays: ptrTo(0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "x@spam.example", Username: "spam1", Domain: "spam1.example.com", Password: "a long enough password 1"}); !isConflict(err, "order_refused") {
		t.Fatalf("blocked domain: %v", err)
	}
	if _, err := r.s.Place(ctx, auth.Client{IP: "192.0.2.44"}, OrderInput{PackageID: "PBIG", Email: "ok@example.org", Username: "spam2", Domain: "spam2.example.com", Password: "a long enough password 1"}); !isConflict(err, "order_refused") {
		t.Fatalf("blocked network: %v", err)
	}
	o := r.order("PBIG", "rev")
	if err := r.hook(completed("evt_r", o.ID, "cs_2", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, NeedsAttention)
	if _, detail := r.status(o.ID); detail == "" || len(r.accts.made) != 1 {
		t.Fatalf("not held: %s %v", detail, r.accts.made)
	}
	if err := r.s.Retry(ctx, c, r.admin, o.ID); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
}

func isConflict(err error, code string) bool {
	if c, ok := err.(*apperr.Conflict); ok {
		return c.Code == code
	}
	return false
}
