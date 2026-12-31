package billing

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestSavedCardIsChargedRetriedAndRemoved(t *testing.T) {
	r := newRig(t)
	r.configure()
	m := &mailbox{}
	m.use(r)
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 7, GraceDays: 10, AutoCharge: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "cara")
	if f := r.forms[0]; f["payment_intent_data[setup_future_usage]"][0] != "off_session" || f["customer_creation"][0] != "always" {
		t.Fatalf("checkout does not save the card: %v", f)
	}
	body := fmt.Sprintf(`{"id":"evt_c1","type":"checkout.session.completed","data":{"object":{"id":"cs_1","payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":"pi_1","customer":"cus_1"}}}`, o.ID)
	if err := r.hook(body); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	var acc string
	_ = r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, o.ID).Scan(&acc)
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	var card *SavedCard
	for range 6000 { // saved by the webhook or the provisioning, whichever comes last
		if card, _ = r.s.MyCard(ctx, me); card != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if card == nil || card.Brand != "visa" || card.Last4 != "4242" || card.Exp != "04/2030" {
		t.Fatalf("card: %+v", card)
	}
	if _, err := r.s.MyCard(ctx, r.admin); err == nil {
		t.Fatal("an admin has no card of their own")
	}

	// The renewal invoice is raised a week early and charged on its due date, not before.
	until, _ := r.subscription(acc)
	r.s.now = func() time.Time { return until.AddDate(0, 0, -5) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	open := r.openInvoices(acc)
	if len(open) != 1 || len(r.charges) != 0 {
		t.Fatalf("open %v, charged %d times early", open, len(r.charges))
	}
	if save, cus := r.s.checkoutSaving(ctx, open[0]); !save || cus != "cus_1" {
		t.Fatalf("paying by hand reuses the Stripe customer: %v %q", save, cus)
	}

	// Due: declined, the customer is told, and it is not tried again the same day.
	r.decline = true
	r.s.now = func() time.Time { return until.Add(time.Hour) }
	for range 2 {
		if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.charges) != 1 {
		t.Fatalf("charged %d times", len(r.charges))
	}
	ch := r.charges[0]
	if ch["customer"][0] != "cus_1" || ch["payment_method"][0] != "pm_1" || ch["off_session"][0] != "true" || ch["amount"][0] != "500" || ch["metadata[order_id]"][0] != open[0] {
		t.Fatalf("charge: %v", ch)
	}
	if st, _ := r.status(open[0]); st != AwaitingPayment {
		t.Fatalf("declined invoice is %s", st)
	}
	r.mailed()
	if !strings.Contains(m.subjects(), "did not go through") {
		t.Fatalf("no failed-payment email: %v", m.sent)
	}

	// Three days later it is tried again, and goes through.
	r.decline = false
	r.s.now = func() time.Time { return until.AddDate(0, 0, 3).Add(2 * time.Hour) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	if len(r.charges) != 2 || !strings.HasSuffix(r.idem[len(r.idem)-1], "-2") {
		t.Fatalf("retry: %d %v", len(r.charges), r.idem)
	}
	r.waitStatus(open[0], Active)
	var pi string
	_ = r.db.R.QueryRow(`SELECT payment_intent FROM orders WHERE id = ?`, open[0]).Scan(&pi)
	if pi != "pi_auto2" {
		t.Fatalf("payment kept for refunds: %q", pi)
	}

	// The next invoice: the run's answer was lost, and Stripe's event settles it.
	until2 := until
	for range 6000 {
		if until2, _ = r.subscription(acc); until2.After(until) && r.idle() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.s.now = func() time.Time { return until2.AddDate(0, 0, -5) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	next := r.openInvoices(acc)
	if len(next) != 1 {
		t.Fatalf("next: %v", next)
	}
	ev := fmt.Sprintf(`{"id":"evt_pi9","type":"payment_intent.succeeded","data":{"object":{"id":"pi_9","status":"succeeded","amount":500,"currency":"usd","metadata":{"order_id":%q,"auto":"1"}}}}`, next[0])
	if err := r.hook(ev); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(next[0], Active)

	// Removed: forgotten here and at Stripe.
	if err := r.s.RemoveMyCard(ctx, c, me); err != nil {
		t.Fatal(err)
	}
	if card, _ := r.s.MyCard(ctx, me); card != nil || len(r.detached) != 1 || !strings.Contains(r.detached[0], "pm_1") {
		t.Fatalf("after removal: %+v %v", card, r.detached)
	}
	if err := r.s.RemoveMyCard(ctx, c, me); err == nil {
		t.Fatal("removed twice")
	}
}

func TestNoCardSavedWithoutTheSetting(t *testing.T) {
	r := newRig(t)
	r.configure()
	o := r.order("PBIG", "dan")
	if _, ok := r.forms[0]["payment_intent_data[setup_future_usage]"]; ok {
		t.Fatal("a card saved while the store does not charge saved cards")
	}
	body := fmt.Sprintf(`{"id":"evt_d1","type":"checkout.session.completed","data":{"object":{"id":"cs_1","payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":"pi_1","customer":"cus_1"}}}`, o.ID)
	if err := r.hook(body); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	var n int
	if err := r.db.R.QueryRow(`SELECT COUNT(*) FROM saved_cards`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("saved cards: %d %v", n, err)
	}
}
