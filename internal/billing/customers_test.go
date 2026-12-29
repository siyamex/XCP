package billing

import (
	"context"
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Groups take their discount off renewals; a customer's own price, a new cycle, own fields, saved addresses and possible duplicates (ADR-0231).
func TestCustomerRecords(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	acc, _ := r.monthlyCustomer("gina")
	other, _ := r.monthlyCustomer("gino")
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{Currency: "usd", ForSale: true, Cycles: []CyclePrice{{Cycle: "monthly", PriceMinor: 500}, {Cycle: "yearly", PriceMinor: 5000}}}); err != nil {
		t.Fatal(err)
	}
	renewal := func(acc string) int64 {
		t.Helper()
		sub, err := r.s.subscriptionWhere(ctx, `account_id = ?`, acc)
		if err != nil {
			t.Fatal(err)
		}
		id, err := r.s.raiseRenewal(ctx, c, sub, false)
		if err != nil {
			t.Fatal(err)
		}
		var amount int64
		if err := r.db.R.QueryRow(`SELECT amount_minor FROM orders WHERE id = ?`, id).Scan(&amount); err != nil {
			t.Fatal(err)
		}
		if _, err := r.db.W.Exec(`DELETE FROM orders WHERE id = ?`, id); err != nil { // so the next one is raised afresh
			t.Fatal(err)
		}
		return amount
	}
	// a group with 10% off
	if _, err := r.s.SaveCustomerGroup(ctx, c, r.admin, CustomerGroup{Name: "Too much", DiscountBP: 10001}); err == nil {
		t.Error("more than 100% off was taken")
	}
	g, err := r.s.SaveCustomerGroup(ctx, c, r.admin, CustomerGroup{Name: "Charities", DiscountBP: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetCustomerMeta(ctx, c, r.admin, acc, CustomerMetaInput{GroupID: ptr("nope")}); err == nil {
		t.Error("an unknown group was taken")
	}
	if _, err := r.s.SetCustomerMeta(ctx, c, r.admin, acc, CustomerMetaInput{GroupID: &g.ID}); err != nil {
		t.Fatal(err)
	}
	if got := renewal(acc); got != 450 {
		t.Errorf("a renewal in the group: %d", got)
	}
	if got := renewal(other); got != 500 {
		t.Errorf("a renewal outside it: %d", got)
	}
	if gs, _ := r.s.CustomerGroups(ctx, r.admin); len(gs) != 1 || gs[0].Members != 1 {
		t.Errorf("groups: %+v", gs)
	}
	// the customer's own price, with the group's 10% still off
	if err := r.s.SetSubscriptionPrice(ctx, c, r.admin, acc, 300); err != nil {
		t.Fatal(err)
	}
	if got := renewal(acc); got != 270 {
		t.Errorf("own price in the group: %d", got)
	}
	// the next renewal on a yearly cycle
	if err := r.s.SetNextPlan(ctx, c, customer(other), "", "quarterly"); err == nil {
		t.Error("a cycle the package is not sold on was taken")
	}
	if err := r.s.SetNextPlan(ctx, c, customer(other), "", "yearly"); err != nil {
		t.Fatal(err)
	}
	if got := renewal(other); got != 5000 {
		t.Errorf("a yearly renewal: %d", got)
	}
	// own fields
	if _, err := r.s.SetCustomerMeta(ctx, c, r.admin, acc, CustomerMetaInput{Fields: &map[string]string{"vip": "yes"}}); err == nil {
		t.Error("a field not in the settings was taken")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", CustomerFields: &[]CustomField{{ID: "account_manager", Label: "Account manager"}}}); err != nil {
		t.Fatal(err)
	}
	m, err := r.s.SetCustomerMeta(ctx, c, r.admin, acc, CustomerMetaInput{Fields: &map[string]string{"account_manager": "Ola"}})
	if err != nil || m.Fields["account_manager"] != "Ola" || m.GroupID != g.ID {
		t.Fatalf("%+v %v", m, err)
	}
	// addresses, the customer's own
	if _, err := r.s.SetMyAddresses(ctx, c, customer(acc), []Address{{Label: "Office"}}); err == nil {
		t.Error("an address without a street was taken")
	}
	if l, err := r.s.SetMyAddresses(ctx, c, customer(acc), []Address{{Label: "Office", Address: "1 Main St", Country: "de"}}); err != nil || l[0].Country != "DE" {
		t.Fatalf("%+v %v", l, err)
	}
	if m, _ := r.s.CustomerMetaOf(ctx, r.admin, acc); len(m.Addresses) != 1 || m.Fields["account_manager"] != "Ola" {
		t.Errorf("staff see: %+v", m)
	}
	// both orders came from the same buyer address? they have different emails; give them the same tax ID
	for _, a := range []string{acc, other} {
		if _, err := r.s.SetAccountProfile(ctx, c, r.admin, a, Profile{Name: "Gina Doe", TaxID: "DE123456789"}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := r.s.Duplicates(ctx, r.admin)
	if err != nil || len(d) != 1 || d[0].Reason != "tax_id" || len(d[0].Accounts) != 2 {
		t.Errorf("duplicates: %+v %v", d, err)
	}
	if err := r.s.DeleteCustomerGroup(ctx, c, r.admin, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.s.DeleteCustomerGroup(ctx, c, r.admin, g.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a group removed twice: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }
