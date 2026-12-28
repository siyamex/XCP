package billing

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestBillingContactsAndExport(t *testing.T) {
	r := newRig(t)
	r.configure()
	var mb mailbox
	mb.use(r)
	acc, _ := r.monthlyCustomer("tom")
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetAccountProfile(ctx, c, r.admin, acc, Profile{Name: "Tom", Type: "boss"}); err == nil {
		t.Fatal("an account type that is not one")
	}
	if _, err := r.s.SetAccountProfile(ctx, c, r.admin, acc, Profile{Name: "Tom", InvoiceCC: "not an address"}); err == nil {
		t.Fatal("a copy to something that is not an address")
	}
	p, err := r.s.SetAccountProfile(ctx, c, r.admin, acc, Profile{Name: "Tom", Company: "Tom Ltd", Type: "company", InvoiceCC: "Books@Tom.example; boss@tom.example, books@tom.example"})
	if err != nil || p.InvoiceCC != "books@tom.example, boss@tom.example" {
		t.Fatalf("profile: %+v %v", p, err)
	}
	_, _ = r.db.W.Exec(`UPDATE subscriptions SET email = 'keep@example.com' WHERE account_id = ?`, acc)
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	_ = r.db.R.QueryRow(`SELECT COUNT(*) FROM billing_emails WHERE kind = 'invoice_new' AND to_addr IN ('keep@example.com', 'books@tom.example', 'boss@tom.example')`).Scan(&n)
	if n != 3 {
		t.Fatalf("copies: %d", n)
	}
	if inv.Buyer == nil || inv.Buyer.Company != "Tom Ltd" || inv.Buyer.Type != "company" || inv.Buyer.InvoiceCC != "" {
		t.Fatalf("buyer on the invoice: %+v", inv.Buyer)
	}
	// The data: the admin and the customer may take it; another customer may not.
	data, err := r.s.ExportCustomer(ctx, r.admin, acc)
	if err != nil || len(data.Invoices) != 2 || data.Profile.Name != "Tom" || data.Subscription == nil || len(data.Emails) == 0 {
		t.Fatalf("export: %+v %v", data, err)
	}
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	if _, err := r.s.ExportCustomer(ctx, me, acc); err != nil {
		t.Fatal(err)
	}
	other := &auth.Principal{Login: &store.Login{ID: "V", Role: store.RoleUser, AccountID: "OTHER"}, Session: &store.Session{}}
	if _, err := r.s.ExportCustomer(ctx, other, acc); err == nil {
		t.Fatal("another customer's data")
	}
	// The history has the invoices, the payment and the emails, the newest first.
	tl, err := r.s.Timeline(ctx, r.admin, acc)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for i, h := range tl {
		kinds[h.Kind] = true
		if i > 0 && h.At > tl[i-1].At {
			t.Fatalf("not newest first: %+v", tl)
		}
	}
	if !kinds["invoice"] || !kinds["payment"] || !kinds["email"] {
		t.Fatalf("timeline kinds: %v", kinds)
	}
	if _, err := r.s.Timeline(ctx, me, acc); err == nil {
		t.Fatal("a customer read the timeline")
	}
}

func TestEraseAndRetention(t *testing.T) {
	r := newRig(t)
	r.configure()
	var mb mailbox
	mb.use(r)
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 1000, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	first, err := r.s.Place(ctx, c, OrderInput{
		PackageID: "PBIG", Email: "ann@example.com", Username: "ann", Domain: "ann.example.com", Password: "a long enough password 1",
		Profile: &Profile{Name: "Ann Smith", Address: "1 Road", Country: "DE"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, first.ID, MarkPaidInput{}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(first.ID, Active)
	for n := 0; n == 0; time.Sleep(10 * time.Millisecond) { // the "ready" email is queued just after the order turns active
		_ = r.db.R.QueryRow(`SELECT COUNT(*) FROM billing_emails`).Scan(&n)
	}
	var acc string
	_ = r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, first.ID).Scan(&acc)
	inv := first
	unpaid, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "ann@example.com", Username: "ann2", Domain: "ann2.example.com", Password: "a long enough password 1"}) // never paid
	if err != nil {
		t.Fatal(err)
	}
	now := store.FormatTime(time.Now())
	if _, err := r.db.W.Exec(`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at)
		VALUES (?, 'ann', 30500, 'PBIG', 'ann.example', '', '', 'active', '', ?, ?)`, acc, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.EraseCustomer(ctx, c, r.admin, "ann@example.com"); !isConflict(err, "customer_has_accounts") {
		t.Fatalf("erased a live customer: %v", err)
	}
	if _, err := r.db.W.Exec(`DELETE FROM accounts WHERE id = ?`, acc); err != nil {
		t.Fatal(err)
	}
	got, err := r.s.EraseCustomer(ctx, c, r.admin, "ANN@example.com")
	if err != nil || got.Orders != 1 || got.Invoices != 1 || got.Emails == 0 {
		t.Fatalf("erase: %+v %v", got, err)
	}
	var email, buyer string
	_ = r.db.R.QueryRow(`SELECT email, buyer FROM orders WHERE id = ?`, unpaid.ID).Scan(&email, &buyer)
	if email != "" || buyer != "" {
		t.Fatalf("unpaid order kept %q %q", email, buyer)
	}
	_ = r.db.R.QueryRow(`SELECT email, buyer FROM orders WHERE id = ?`, inv.ID).Scan(&email, &buyer)
	if email != "" || !strings.Contains(buyer, "Ann Smith") {
		t.Fatalf("numbered invoice: %q %q", email, buyer)
	}
	// The trail still refuses a changed buyer, except the one-way anonymising.
	if _, err := r.db.W.Exec(`UPDATE orders SET buyer = '{}' WHERE id = ?`, inv.ID); err == nil {
		t.Fatal("changed the buyer of a numbered invoice")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Privacy: &Privacy{RetentionYears: 2}}); err == nil {
		t.Fatal("two years is shorter than tax law asks")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Privacy: &Privacy{RetentionYears: 7}}); err != nil {
		t.Fatal(err)
	}
	if n, err := r.s.retire(ctx); err != nil || n != 0 {
		t.Fatalf("retired too soon: %d %v", n, err)
	}
	r.s.now = func() time.Time { return time.Now().AddDate(7, 1, 0) }
	if n, err := r.s.retire(ctx); err != nil || n != 1 {
		t.Fatalf("retire: %d %v", n, err)
	}
	var amount int64
	var anon int
	_ = r.db.R.QueryRow(`SELECT buyer, amount_minor, anonymised FROM orders WHERE id = ?`, inv.ID).Scan(&buyer, &amount, &anon)
	if strings.Contains(buyer, "Ann") || !strings.Contains(buyer, `"DE"`) || amount != 1000 || anon != 1 {
		t.Fatalf("after retention: %q %d %d", buyer, amount, anon)
	}
	if _, err := r.db.W.Exec(`UPDATE orders SET anonymised = 0 WHERE id = ?`, inv.ID); err == nil {
		t.Fatal("anonymising was undone")
	}
}
