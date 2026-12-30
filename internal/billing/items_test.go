package billing

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
)

// account makes the row a real account has; the rig's accounts service only pretends.
func (r *rig) accountRow(id, user string) {
	r.t.Helper()
	now := store.FormatTime(time.Now())
	if _, err := r.db.W.Exec(`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at) VALUES (?, ?, ?, 'PBIG', ?, 'keep@example.com', '', 'active', '', ?, ?)`,
		id, user, 40000+len(user), user+".example", now, now); err != nil {
		r.t.Fatal(err)
	}
}

func TestBillableItems(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, until := r.monthlyCustomer("ida")
	r.accountRow(acc, "ida")
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -2) }
	add := func(what string, minor int64, cur string) Item {
		t.Helper()
		x, err := r.s.AddItem(ctx, c, r.admin, acc, ItemInput{Description: what, AmountMinor: minor, Currency: cur})
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for _, bad := range []ItemInput{{Description: "", AmountMinor: 1, Currency: "usd"}, {Description: "x", Currency: "usd"}, {Description: "x", AmountMinor: -5, Currency: "usd"}, {Description: "x", AmountMinor: 5, Currency: "jpy"}} {
		if _, err := r.s.AddItem(ctx, c, r.admin, acc, bad); err == nil {
			t.Fatalf("added %+v", bad)
		}
	}
	if _, err := r.s.AddItem(ctx, c, me, acc, ItemInput{Description: "x", AmountMinor: 1, Currency: "usd"}); err == nil {
		t.Fatal("a customer billed themselves")
	}

	// The renewal takes what is in its currency; a cancelled invoice gives it back; the next one has it, once.
	add("Design work", 2000, "usd")
	gone := add("A mistake", 100, "usd")
	if err := r.s.DeleteItem(ctx, c, r.admin, gone.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.s.DeleteItem(ctx, c, r.admin, gone.ID); err == nil {
		t.Fatal("taken away twice")
	}
	add("In euros", 300, "eur")
	if b, err := r.s.Billing(ctx, me); err != nil || len(b.Pending) != 2 {
		t.Fatalf("%+v %v", b.Pending, err)
	}
	renew := func() Invoice {
		t.Helper()
		res, err := r.s.RenewMine(ctx, c, me)
		if err != nil {
			t.Fatal(err)
		}
		inv, err := r.s.Invoice(ctx, res.ID)
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	inv := renew()
	if inv.DueMinor != 2500 || len(inv.Lines) != 2 || inv.Lines[1].Description != "Design work" {
		t.Fatalf("%+v", inv)
	}
	if err := r.s.CancelInvoice(ctx, c, r.admin, inv.ID); err != nil {
		t.Fatal(err)
	}
	inv = renew()
	if inv.DueMinor != 2500 {
		t.Fatalf("after a cancelled invoice: %+v", inv)
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, inv.ID, MarkPaidInput{Method: "bank"}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(inv.ID, Active)
	var amount int64 // what the subscription costs did not grow with the extras
	if _ = r.db.R.QueryRow(`SELECT amount_minor FROM subscriptions WHERE account_id = ?`, acc).Scan(&amount); amount != 500 {
		t.Fatalf("the subscription costs %d now", amount)
	}

	// Euros do not fit a dollar renewal: the daily run invoices them once the month is over, and once only.
	run := func() {
		t.Helper()
		if _, err := r.s.renewalsJob(ctx, nil, nopReporter{}); err != nil {
			t.Fatal(err)
		}
	}
	manual := func() (n int, total int64) {
		t.Helper()
		if err := r.db.R.QueryRow(`SELECT COUNT(*), COALESCE(SUM(amount_minor), 0) FROM orders WHERE account_id = ? AND kind = 'manual'`, acc).Scan(&n, &total); err != nil {
			t.Fatal(err)
		}
		return n, total
	}
	run()
	if n, _ := manual(); n != 0 {
		t.Fatal("invoiced in the month it was added")
	}
	next := until.AddDate(0, 0, -2)
	r.s.now = func() time.Time { return time.Date(next.Year(), next.Month()+1, 12, 5, 0, 0, 0, time.UTC) }
	run()
	run()
	if n, total := manual(); n != 1 || total != 300 {
		t.Fatalf("%d invoices of %d", n, total)
	}

	// Now, on the admin's word.
	add("Quick job", 700, "usd")
	if inv, err := r.s.InvoiceItems(ctx, c, r.admin, acc); err != nil || inv.DueMinor != 700 {
		t.Fatalf("%+v %v", inv, err)
	}
	if _, err := r.s.InvoiceItems(ctx, c, r.admin, acc); err == nil {
		t.Fatal("an invoice of nothing")
	}
}

func TestTrafficOverTheLimit(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, until := r.monthlyCustomer("otto")
	r.accountRow(acc, "otto")
	limit := int64(1024)
	r.s.UseLimits(func(context.Context, string, string) (plans.Limits, error) {
		return plans.Limits{BandwidthMB: &limit}, nil
	})
	m0 := time.Date(until.Year(), until.Month(), 1, 0, 0, 0, 0, time.UTC) // a month's first day
	at := func(months, day int) {
		d := m0.AddDate(0, months, day-1)
		r.s.now = func() time.Time { return d.Add(5 * time.Hour) }
	}
	price := func(over int64) error {
		_, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly", OverMinor: &over})
		return err
	}
	at(0, 10)
	if err := price(-1); err == nil {
		t.Fatal("a negative price")
	}
	if err := price(50); err != nil {
		t.Fatal(err)
	}
	use := func(months int, bytes int64) {
		t.Helper()
		if err := store.AddUsage(ctx, r.db.W, acc, store.Usage{Domain: "otto.example", Day: m0.AddDate(0, months, 14).Format(time.DateOnly), Web: bytes}); err != nil {
			t.Fatal(err)
		}
	}
	charged := func() []Item {
		t.Helper()
		if err := r.s.overRun(withSeller(ctx, ""), nopReporter{}); err != nil {
			t.Fatal(err)
		}
		all, err := r.s.Items(ctx, r.admin, acc)
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	// The month the price came in is not charged, whatever was used.
	use(0, 9<<30)
	at(1, 1)
	if got := charged(); len(got) != 0 {
		t.Fatalf("charged for a month without the price: %+v", got)
	}
	// The next one: 1 GB is in the package; 1.5 GB over is two started GB.
	use(1, 2<<30+1<<29)
	at(2, 1)
	got := charged()
	if len(got) != 1 || got[0].AmountMinor != 100 || !strings.Contains(got[0].Description, "2 GB at") {
		t.Fatalf("%+v", got)
	}
	if got = charged(); len(got) != 1 {
		t.Fatalf("charged twice: %+v", got)
	}
	// Taken away stays away.
	if err := r.s.DeleteItem(ctx, c, r.admin, got[0].ID); err != nil {
		t.Fatal(err)
	}
	if got = charged(); len(got) != 1 || got[0].OrderID != "waived" {
		t.Fatalf("%+v", got)
	}
	// Within the limit: nothing. A higher price starts again from the next whole month.
	use(2, 1<<30)
	at(3, 1)
	if got = charged(); len(got) != 1 {
		t.Fatalf("within the limit: %+v", got)
	}
	at(3, 5)
	if err := price(80); err != nil {
		t.Fatal(err)
	}
	use(3, 5<<30)
	at(4, 1)
	if got = charged(); len(got) != 1 {
		t.Fatalf("a price raised in the month: %+v", got)
	}
}
