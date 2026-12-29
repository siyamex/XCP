package billing

import (
	"context"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
)

// Staff move an unpaid hosting order to another package, cycle or price; it is paid at the new amount (ADR-0236).
func TestModifyOrder(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{Currency: "usd", ForSale: true, Cycles: []CyclePrice{{Cycle: "monthly", PriceMinor: 500}, {Cycle: "yearly", PriceMinor: 5000}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PHIDDEN", PriceInput{PriceMinor: 100, Currency: "usd", Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "mona")
	edit := func(in EditInvoiceInput) (Invoice, error) { return r.s.EditInvoice(ctx, c, r.admin, o.ID, in) }
	if _, err := edit(EditInvoiceInput{Cycle: "quarterly"}); err == nil {
		t.Error("a cycle the package is not sold on was taken")
	}
	if _, err := edit(EditInvoiceInput{PackageID: "PNONE"}); err == nil {
		t.Error("an unknown package was taken")
	}
	bad := int64(-1)
	if _, err := edit(EditInvoiceInput{PriceMinor: &bad}); err == nil {
		t.Error("a price below zero was taken")
	}
	inv, err := edit(EditInvoiceInput{Cycle: "yearly"})
	if err != nil || inv.AmountMinor != 5000 {
		t.Fatalf("yearly: %+v %v", inv, err)
	}
	inv, err = edit(EditInvoiceInput{PackageID: "PHIDDEN", Cycle: "monthly"})
	if err != nil || inv.AmountMinor != 100 {
		t.Fatalf("another package: %+v %v", inv, err)
	}
	own := int64(250)
	if inv, err = edit(EditInvoiceInput{PriceMinor: &own}); err != nil || inv.AmountMinor != 250 {
		t.Fatalf("own price: %+v %v", inv, err)
	}
	if _, err := r.s.EditInvoice(ctx, c, customer("x"), o.ID, EditInvoiceInput{PriceMinor: &own}); err == nil {
		t.Error("a customer changed an order")
	}
	r.payByStripe(o.ID, 250)
	r.waitStatus(o.ID, Active)
	var pkg, cycle string
	var rec int64
	_ = r.db.R.QueryRow(`SELECT package_id, cycle, recurring_minor FROM orders WHERE id = ?`, o.ID).Scan(&pkg, &cycle, &rec)
	if pkg != "PHIDDEN" || cycle != "monthly" || rec != 250 {
		t.Errorf("the paid order: %s %s %d", pkg, cycle, rec)
	}
	if _, err := r.s.EditInvoice(ctx, c, r.admin, o.ID, EditInvoiceInput{PriceMinor: &own}); err == nil {
		t.Error("a paid order was changed")
	}
	m, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: "ACC1", Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.EditInvoice(ctx, c, r.admin, m.ID, EditInvoiceInput{PackageID: "PBIG"}); err == nil {
		t.Error("a manual invoice was given a package")
	}
}
