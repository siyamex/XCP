package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func signWith(secret, body string, r *rig) string {
	ts := strconv.FormatInt(r.s.now().Unix(), 10)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "." + body))
	return "t=" + ts + ",v1=" + hex.EncodeToString(m.Sum(nil))
}

// A reseller's store (ADR-0182): their own packages, keys, orders and invoice numbers, and nothing of the admins'.
func TestResellerStore(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if err := r.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.CreateLogin(ctx, tx, &store.Login{ID: "RES", Username: "shop1", Role: store.RoleReseller, PasswordHash: "x"}); err != nil {
			return err
		}
		return store.SavePackage(ctx, tx, &store.Package{ID: "RPKG", Name: "R1", OwnerID: "RES", FeatureListID: "F", Limits: []byte("{}")}, true)
	}); err != nil {
		t.Fatal(err)
	}
	res := &auth.Principal{Login: &store.Login{ID: "RES", Username: "shop1", Role: store.RoleReseller}, Session: &store.Session{}}
	if _, err := r.s.SetPrice(ctx, c, res, "PBIG", PriceInput{PriceMinor: 1, Currency: "usd", ForSale: true}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a reseller priced an admin package: %v", err)
	}
	if _, err := r.s.SetPrice(ctx, c, res, "RPKG", PriceInput{PriceMinor: 700, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SaveSettings(ctx, c, res, SettingsInput{
		StripeKey: "sk_test_abc", StripeWebhook: "whsec_reseller", SiteURL: "https://shop.example.com",
		Affiliates: &AffiliateConf{PercentBP: 1000},
	}); err != nil {
		t.Fatal(err)
	}
	if st, err := r.s.GetSettings(ctx, res); err != nil || st.SiteURL != "https://shop.example.com" || st.Affiliates.PercentBP != 0 {
		t.Fatalf("reseller settings: %+v %v", st, err)
	}
	if st, _ := r.s.GetSettings(ctx, r.admin); st.SiteURL != "https://panel.example.com" {
		t.Fatalf("the admins' settings changed: %+v", st)
	}

	for _, name := range []string{"root1", "nobody"} {
		if _, err := r.s.Seller(ctx, name); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s is a store: %v", name, err)
		}
	}
	shop, err := r.s.Seller(ctx, "Shop1")
	if err != nil {
		t.Fatal(err)
	}
	if pl, _ := r.s.Catalogue(shop); len(pl) != 1 || pl[0].PackageID != "RPKG" {
		t.Fatalf("reseller catalogue: %+v", pl)
	}
	if pl, _ := r.s.Catalogue(ctx); len(pl) != 2 { // PBIG and PFREE
		t.Fatalf("admin catalogue: %+v", pl)
	}

	in := OrderInput{PackageID: "RPKG", Email: "cust@example.com", Username: "cust1", Domain: "cust1.example.com", Password: "a long enough password 1"}
	withCoupon := in
	withCoupon.Coupon = "SAVE"
	if _, err := r.s.Place(shop, c, withCoupon); err == nil {
		t.Fatal("a reseller store took a coupon")
	}
	if _, err := r.s.Place(ctx, c, in); err == nil {
		t.Fatal("the admins' store sold a reseller's package")
	}
	o, err := r.s.Place(shop, c, in)
	if err != nil {
		t.Fatal(err)
	}
	if f := r.forms[len(r.forms)-1]; f["success_url"][0] != "https://shop.example.com/store?seller=shop1&order="+o.ID+"&paid=1" {
		t.Fatalf("success url: %v", f["success_url"])
	}
	if l, _ := r.s.Orders(ctx, r.admin); len(l) != 0 {
		t.Fatalf("the admin sees a reseller's order: %+v", l)
	}
	if l, _ := r.s.Orders(ctx, res); len(l) != 1 || l[0].ID != o.ID {
		t.Fatalf("reseller orders: %+v", l)
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, o.ID, MarkPaidInput{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the admin marked a reseller's order paid: %v", err)
	}

	// The admins' webhook secret, through the admins' address, cannot pay a reseller's order; the reseller's own can.
	body := completed("evt_r1", o.ID, "cs_"+strconv.Itoa(len(r.forms)), 700, "usd")
	if err := r.hook(body); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.status(o.ID); st != AwaitingPayment {
		t.Fatalf("an admins' event paid a reseller's order: %s", st)
	}
	if err := r.s.Webhook(shop, c, []byte(body), sign(body, r.s.now())); err == nil {
		t.Fatal("the reseller's store took an event signed with the admins' secret")
	}
	if err := r.s.Webhook(shop, c, []byte(body), signWith("whsec_reseller", body, r)); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	r.accts.mu.Lock()
	owner := r.accts.owners[len(r.accts.owners)-1]
	r.accts.mu.Unlock()
	if owner != "RES" {
		t.Fatalf("the account was made by %s", owner)
	}

	// Each store numbers its invoices from 1.
	a := r.order("PBIG", "adm1")
	if err := r.s.MarkPaid(ctx, c, r.admin, a.ID, MarkPaidInput{}); err != nil {
		t.Fatal(err)
	}
	var na, nr int
	if err := r.db.R.QueryRow(`SELECT (SELECT invoice_no FROM orders WHERE id = ?), (SELECT invoice_no FROM orders WHERE id = ?)`, a.ID, o.ID).Scan(&na, &nr); err != nil || na != 1 || nr != 1 {
		t.Fatalf("invoice numbers: admin %d, reseller %d, %v", na, nr, err)
	}
	if inv, err := r.s.Invoice(ctx, o.ID); err != nil || inv.Number != 1 {
		t.Fatalf("invoice: %+v %v", inv, err)
	}

	// The daily run follows each store's own settings: no grace days here, so the unpaid account is suspended by its reseller.
	if _, err := r.s.SaveSettings(ctx, c, res, SettingsInput{SiteURL: "https://shop.example.com", Invoicing: &Invoicing{GraceDays: 0}}); err != nil {
		t.Fatal(err)
	}
	var acc, sid string
	if err := r.db.R.QueryRow(`SELECT account_id, seller_id FROM subscriptions WHERE username = 'cust1'`).Scan(&acc, &sid); err != nil || sid != "RES" {
		t.Fatalf("subscription: %s %v", sid, err)
	}
	if _, err := r.db.W.Exec(`UPDATE subscriptions SET paid_until = ? WHERE account_id = ?`, store.FormatTime(r.s.now().AddDate(0, 0, -1)), acc); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	r.accts.mu.Lock()
	suspended := r.accts.suspended
	r.accts.mu.Unlock()
	if len(suspended) != 1 || suspended[0] != acc {
		t.Fatalf("suspended: %v", suspended)
	}
	if l, _ := r.s.Subscriptions(ctx, r.admin); len(l) != 0 {
		t.Fatalf("the admin sees a reseller's subscription: %+v", l)
	}
}
