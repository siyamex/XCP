package billing

import (
	"context"
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
)

// A domain bought with hosting is a line of the hosting order's invoice; paying it pays the domain order too, which then belongs to the
// new account (ADR-0229).
func TestDomainWithHosting(t *testing.T) {
	r := newRig(t)
	r.configure()
	r.s.rdap = newRDAP(t)
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: "com", PriceMinor: 1200, Currency: "usd", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	in := OrderInput{PackageID: "PBIG", Email: "bun@example.com", Username: "bundle", Domain: "bundle.com", Password: "a long enough password 1", DomainAction: "register"}
	if q, err := r.s.Quote(ctx, c, QuoteInput{PackageID: "PBIG", Domain: "bundle.com", DomainAction: "register"}); err != nil || q.TotalMinor != 1700 {
		t.Errorf("the quote with a domain: %+v %v", q, err)
	}
	var cf *apperr.Conflict
	taken := in
	taken.Username, taken.Domain = "taken", "taken.com"
	if _, err := r.s.Place(ctx, c, taken); !errors.As(err, &cf) || cf.Code != "domain_unavailable" {
		t.Errorf("a taken domain: %v", err)
	}
	bad := in
	bad.DomainAction = "steal"
	if _, err := r.s.Place(ctx, c, bad); err == nil {
		t.Error("an unknown domain action was taken")
	}
	res, err := r.s.Place(ctx, c, in)
	if err != nil || r.forms[len(r.forms)-1]["line_items[0][price_data][unit_amount]"][0] != "1700" {
		t.Fatalf("%+v %v", res, err)
	}
	var kid, kidStatus string
	if err := r.db.R.QueryRow(`SELECT id, status FROM orders WHERE parent_id = ? AND kind = 'domain' AND domain = 'bundle.com'`, res.ID).Scan(&kid, &kidStatus); err != nil || kidStatus != AwaitingPayment {
		t.Fatalf("the domain order: %q %v", kidStatus, err)
	}
	if err := r.hook(completed("evt_b1", res.ID, "cs_1", 1700, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	r.waitStatus(kid, Paid) // no registrar: it waits for the admin to register it by hand
	var acc string
	if err := r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, kid).Scan(&acc); err != nil || acc == "" {
		t.Errorf("the domain order is not the new account's: %q %v", acc, err)
	}
	if err := r.s.MarkRegistered(ctx, c, r.admin, kid); err != nil {
		t.Fatal(err)
	}
	var regAcc string
	if err := r.db.R.QueryRow(`SELECT account_id FROM domain_registrations WHERE domain = 'bundle.com'`).Scan(&regAcc); err != nil || regAcc != acc {
		t.Errorf("the registration: %q %v", regAcc, err)
	}
}
