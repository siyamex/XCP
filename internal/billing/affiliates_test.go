package billing

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestAffiliates(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	site := "https://panel.example.com"
	aff := &auth.Principal{Login: &store.Login{ID: "LA", Role: store.RoleUser, AccountID: "acc-aff"}, Session: &store.Session{}}
	var cf *apperr.Conflict
	if _, err := r.s.JoinAffiliates(ctx, c, aff); !errors.As(err, &cf) || cf.Code != "no_program" {
		t.Fatalf("joined with no program: %v", err)
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Affiliates: &AffiliateConf{PercentBP: 6000}}); err == nil {
		t.Fatal("60% accepted")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Affiliates: &AffiliateConf{PercentBP: 1000}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.JoinAffiliates(ctx, c, r.admin); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal("an admin joined")
	}
	me, err := r.s.JoinAffiliates(ctx, c, aff)
	if err != nil || len(me.Code) != 8 || me.Link != site+"/store?ref="+me.Code || !me.Program || me.PercentBP != 1000 {
		t.Fatalf("%+v %v", me, err)
	}
	if again, _ := r.s.JoinAffiliates(ctx, c, aff); again.Code != me.Code {
		t.Fatal("joining again changed the code")
	}

	// An order through the link earns 10% of its amount before tax, once paid.
	res, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "ref@example.com", Username: "refd", Domain: "refd.example.com", Password: "a long enough password 1", Ref: " " + me.Code + " "})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_ref1", res.ID, "cs_"+fmt.Sprint(len(r.forms)), 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	if me, _ = r.s.MyAffiliate(ctx, aff); me.Referrals != 1 || len(me.Pending) != 1 || me.Pending[0] != (Amount{Currency: "usd", Minor: 50}) || len(me.Commissions) != 1 {
		t.Fatalf("%+v", me)
	}
	// A stale or unknown code still orders, without a commission.
	plain, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "x@example.com", Username: "xx", Domain: "xx.example.com", Password: "a long enough password 1", Ref: "nosuchcode"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_ref2", plain.ID, "cs_"+fmt.Sprint(len(r.forms)), 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(plain.ID, Active)

	// The referred account's later invoice earns nothing with "first payment only", and does with "every payment".
	var acc string
	if err := r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, res.ID).Scan(&acc); err != nil || acc == "" {
		t.Fatal(acc, err)
	}
	invoice := func() string {
		t.Helper()
		inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 2000}}})
		if err != nil {
			t.Fatal(err)
		}
		r.payByStripe(inv.ID, 2000)
		return inv.ID
	}
	invoice()
	if me, _ = r.s.MyAffiliate(ctx, aff); len(me.Commissions) != 1 {
		t.Fatalf("a later payment earned with first-payment-only: %+v", me.Commissions)
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Affiliates: &AffiliateConf{PercentBP: 1000, Recurring: true}}); err != nil {
		t.Fatal(err)
	}
	invoice()
	if me, _ = r.s.MyAffiliate(ctx, aff); me.Pending[0].Minor != 250 {
		t.Fatalf("%+v", me.Pending)
	}

	// A refunded order earns nothing.
	if err := r.s.Refund(ctx, c, r.admin, res.ID, RefundInput{ToCredit: true}); err != nil {
		t.Fatal(err)
	}
	if me, _ = r.s.MyAffiliate(ctx, aff); me.Pending[0].Minor != 200 {
		t.Fatalf("after a refund: %+v", me.Pending)
	}

	// The admin sees what is owed and marks it paid out.
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "x"}, Session: &store.Session{}}
	if _, err := r.s.Affiliates(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	list, err := r.s.Affiliates(ctx, r.admin)
	if err != nil || len(list) != 1 || list[0].AccountID != "acc-aff" || list[0].Referrals != 1 || list[0].Pending[0].Minor != 200 {
		t.Fatalf("%+v %v", list, err)
	}
	paid, err := r.s.PayOutAffiliate(ctx, c, r.admin, "acc-aff")
	if err != nil || len(paid) != 1 || paid[0].Minor != 200 {
		t.Fatalf("%+v %v", paid, err)
	}
	if _, err := r.s.PayOutAffiliate(ctx, c, r.admin, "acc-aff"); !errors.As(err, &cf) || cf.Code != "nothing_owed" {
		t.Fatalf("paid out twice: %v", err)
	}
	if me, _ = r.s.MyAffiliate(ctx, aff); len(me.Pending) != 0 || me.PaidOut[0].Minor != 200 {
		t.Fatalf("%+v", me)
	}
}
