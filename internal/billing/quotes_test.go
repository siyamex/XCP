package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Staff quote; the customer declines one, accepts another (an invoice), and cannot take an expired or withdrawn one (ADR-0235).
func TestQuotes(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, _ := r.monthlyCustomer("quinn")
	me := customer(acc)
	offer := func(title string, days int) Quote {
		t.Helper()
		q, err := r.s.OfferQuote(ctx, c, r.admin, QuoteOfferInput{AccountID: acc, Title: title, Currency: "usd", ValidDays: days, Lines: []Line{{Description: "Migration", AmountMinor: 3000}, {Description: "Discount", AmountMinor: -500}}})
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	if _, err := r.s.OfferQuote(ctx, c, r.admin, QuoteOfferInput{AccountID: acc, Title: "x", Currency: "usd", ValidDays: 0, Lines: []Line{{Description: "a", AmountMinor: 1}}}); err == nil {
		t.Error("a quote valid for no days was taken")
	}
	if _, err := r.s.OfferQuote(ctx, c, me, QuoteOfferInput{AccountID: acc, Title: "x", Currency: "usd", ValidDays: 5, Lines: []Line{{Description: "a", AmountMinor: 1}}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer quoting: %v", err)
	}
	a := offer("Site move", 14)
	if a.TotalMinor != 2500 || a.Status != "sent" {
		t.Fatalf("%+v", a)
	}
	b := offer("Second", 14)
	w := offer("Withdrawn", 14)
	old := offer("Old", 1)
	if err := r.s.WithdrawQuote(ctx, c, r.admin, w.ID); err != nil {
		t.Fatal(err)
	}
	if mine, _ := r.s.MyQuotes(ctx, me); len(mine) != 3 {
		t.Errorf("the customer sees %d quotes, not the withdrawn one", len(mine))
	}
	if _, err := r.s.DecideQuote(ctx, c, me, w.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("accepting a withdrawn quote: %v", err)
	}
	if _, err := r.s.DecideQuote(ctx, c, customer("someone-else"), a.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another customer's quote: %v", err)
	}
	d, err := r.s.DecideQuote(ctx, c, me, b.ID, false)
	if err != nil || d.Status != "declined" || d.InvoiceID != "" {
		t.Fatalf("decline: %+v %v", d, err)
	}
	got, err := r.s.DecideQuote(ctx, c, me, a.ID, true)
	if err != nil || got.Status != "accepted" || got.InvoiceID == "" {
		t.Fatalf("accept: %+v %v", got, err)
	}
	inv, err := r.s.Invoice(ctx, got.InvoiceID)
	if err != nil || inv.Status != AwaitingPayment || len(inv.Lines) != 2 {
		t.Fatalf("the invoice: %+v %v", inv, err)
	}
	if _, err := r.s.DecideQuote(ctx, c, me, a.ID, true); err == nil {
		t.Error("a quote was accepted twice")
	}
	r.s.now = func() time.Time { return old.ValidUntil.Add(time.Minute) }
	if _, err := r.s.DecideQuote(ctx, c, me, old.ID, true); err == nil {
		t.Error("an expired quote was accepted")
	}
	l, _ := r.s.Quotes(ctx, r.admin)
	states := map[string]string{}
	for _, x := range l {
		states[x.Title] = x.Status
	}
	if len(l) != 4 || states["Old"] != "expired" || states["Withdrawn"] != "withdrawn" || states["Site move"] != "accepted" {
		t.Errorf("staff list: %v", states)
	}
}
