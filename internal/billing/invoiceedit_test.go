package billing

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestAddCycleMonthEnd(t *testing.T) {
	d := func(y int, m time.Month, day int) time.Time { return time.Date(y, m, day, 10, 30, 0, 0, time.UTC) }
	for _, c := range []struct {
		from  time.Time
		cycle string
		want  time.Time
	}{
		{d(2027, 1, 31), "monthly", d(2027, 2, 28)},
		{d(2028, 1, 31), "monthly", d(2028, 2, 29)},
		{d(2027, 8, 31), "quarterly", d(2027, 11, 30)},
		{d(2027, 3, 15), "monthly", d(2027, 4, 15)},
		{d(2028, 2, 29), "yearly", d(2029, 2, 28)},
		{d(2027, 12, 31), "monthly", d(2028, 1, 31)},
		{d(2027, 10, 31), "semiannually", d(2028, 4, 30)},
	} {
		if got := addCycle(c.from, c.cycle); !got.Equal(c.want) {
			t.Errorf("%s + %s = %s, want %s", c.from.Format(time.DateOnly), c.cycle, got.Format(time.DateOnly), c.want.Format(time.DateOnly))
		}
	}
}

func TestEditInvoiceAndPartPayments(t *testing.T) {
	r := newRig(t)
	r.configure()
	acc, _ := r.monthlyCustomer("tom")
	ctx, c := context.Background(), auth.Client{}
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 2000}}})
	if err != nil {
		t.Fatal(err)
	}
	lines := []Line{{Description: "Migration", AmountMinor: 1500}, {Description: "Two hours of work", AmountMinor: 1000}}
	ed, err := r.s.EditInvoice(ctx, c, r.admin, inv.ID, EditInvoiceInput{Lines: &lines})
	if err != nil || ed.AmountMinor != 2500 || len(ed.Lines) != 2 || ed.DueMinor != 2500 || ed.Package != "Migration" {
		t.Fatalf("edit: %+v %v", ed, err)
	}
	due := time.Now().AddDate(0, 0, 14).UTC().Truncate(time.Second)
	_, _ = r.db.W.Exec(`UPDATE orders SET reminded = 'due' WHERE id = ?`, inv.ID)
	if ed, err = r.s.EditInvoice(ctx, c, r.admin, inv.ID, EditInvoiceInput{DueAt: &due}); err != nil || ed.DueAt == nil || !ed.DueAt.Equal(due) {
		t.Fatalf("due: %+v %v", ed, err)
	}
	var reminded string
	_ = r.db.R.QueryRow(`SELECT reminded FROM orders WHERE id = ?`, inv.ID).Scan(&reminded)
	if reminded != "" {
		t.Fatalf("reminders not started again: %q", reminded)
	}
	// Part of it paid by bank: still open for the rest.
	if err := r.s.MarkPaid(ctx, c, r.admin, inv.ID, MarkPaidInput{Method: "bank", Reference: "T1", AmountMinor: 1000}); err != nil {
		t.Fatal(err)
	}
	if ed, err = r.s.Invoice(ctx, inv.ID); err != nil || ed.Status != AwaitingPayment || ed.PartMinor != 1000 || ed.DueMinor != 1500 || len(ed.Payments) != 1 {
		t.Fatalf("after a part: %+v %v", ed, err)
	}
	small := []Line{{Description: "Less", AmountMinor: 500}}
	if _, err := r.s.EditInvoice(ctx, c, r.admin, inv.ID, EditInvoiceInput{Lines: &small}); err == nil {
		t.Fatal("edited below what was paid")
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, inv.ID, MarkPaidInput{AmountMinor: 1501}); err == nil {
		t.Fatal("more than is due")
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, inv.ID, MarkPaidInput{Method: "cash"}); err != nil {
		t.Fatal(err)
	}
	if ed, err = r.s.Invoice(ctx, inv.ID); err != nil || ed.Status == AwaitingPayment || len(ed.Payments) != 2 || ed.Payments[1].AmountMinor != 1500 {
		t.Fatalf("settled: %+v %v", ed, err)
	}
	if _, err := r.s.EditInvoice(ctx, c, r.admin, inv.ID, EditInvoiceInput{Lines: &lines}); err == nil {
		t.Fatal("edited a paid invoice")
	}
	// A part paid, then the invoice withdrawn: the part is kept as credit.
	inv2, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Restore", AmountMinor: 900}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, inv2.ID, MarkPaidInput{AmountMinor: 300}); err != nil {
		t.Fatal(err)
	}
	if err := r.s.CancelInvoice(ctx, c, r.admin, inv2.ID); err != nil {
		t.Fatal(err)
	}
	if cr, err := r.s.credit(ctx, acc); err != nil || len(cr.Balance) != 1 || cr.Balance[0].AmountMinor != 300 {
		t.Fatalf("credit: %+v %v", cr, err)
	}
	// A new order has no account yet: paid in full only, and its lines are the package's.
	o := r.order("PBIG", "newbie")
	if err := r.s.MarkPaid(ctx, c, r.admin, o.ID, MarkPaidInput{AmountMinor: 100}); err == nil {
		t.Fatal("part payment of an order without an account")
	}
	if _, err := r.s.EditInvoice(ctx, c, r.admin, o.ID, EditInvoiceInput{Lines: &lines}); !isConflict(err, "not_editable") {
		t.Fatalf("lines of a new order: %v", err)
	}
	// Customers cannot edit.
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	if _, err := r.s.EditInvoice(ctx, c, me, inv2.ID, EditInvoiceInput{DueAt: &due}); err == nil {
		t.Fatal("a customer edited an invoice")
	}
}

func TestLateFeeAndRenewalLines(t *testing.T) {
	r := newRig(t)
	r.configure()
	acc, until := r.monthlyCustomer("ann")
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 7, GraceDays: 10, LateFeeBP: 1000, LateFeeDays: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{LateFeeBP: 6000}}); err == nil {
		t.Fatal("a 60% late fee")
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -5) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	open := r.openInvoices(acc)
	if len(open) != 1 {
		t.Fatalf("open: %v", open)
	}
	inv, err := r.s.Invoice(ctx, open[0])
	want := until.Format("2 Jan 2006") + " to " + addCycle(until, "monthly").Format("2 Jan 2006")
	if err != nil || len(inv.Lines) != 1 || !strings.HasSuffix(inv.Lines[0].Description, want) {
		t.Fatalf("renewal line: %+v %v", inv.Lines, err)
	}
	// One day late: no fee. Three days late: 10%, once.
	r.s.now = func() time.Time { return until.AddDate(0, 0, 1) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	if inv, _ = r.s.Invoice(ctx, open[0]); inv.AmountMinor != 500 {
		t.Fatalf("fee too early: %d", inv.AmountMinor)
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, 3) }
	for range 2 {
		if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
			t.Fatal(err)
		}
	}
	if inv, _ = r.s.Invoice(ctx, open[0]); inv.AmountMinor != 550 || len(inv.Lines) != 2 || inv.Lines[1].Description != "Late payment fee" {
		t.Fatalf("fee: %d %+v", inv.AmountMinor, inv.Lines)
	}
	// Paid with the fee; the next period renews at the plain price.
	if err := r.s.MarkPaid(ctx, c, r.admin, open[0], MarkPaidInput{}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(open[0], Active)
	var amount int64
	if err := r.db.R.QueryRow(`SELECT amount_minor FROM subscriptions WHERE account_id = ?`, acc).Scan(&amount); err != nil || amount != 500 {
		t.Fatalf("renews at %d %v", amount, err)
	}
}
