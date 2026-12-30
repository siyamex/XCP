package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// monthlyCustomer sells PBIG monthly at 500 and returns the paid account's id and the end of its paid time.
func (r *rig) monthlyCustomer(user string) (string, time.Time) {
	r.t.Helper()
	ctx := context.Background()
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		r.t.Fatal(err)
	}
	o := r.order("PBIG", user)
	if err := r.hook(completed("evt_"+user, o.ID, "cs_"+fmt.Sprint(len(r.forms)), 500, "usd")); err != nil {
		r.t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	var acc string
	_ = r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, o.ID).Scan(&acc)
	until, _ := r.subscription(acc)
	return acc, until
}

type mailbox struct {
	mu   sync.Mutex
	sent []string
	r    *rig
}

func (m *mailbox) use(r *rig) {
	m.r = r
	r.s.UseMail(func(_ context.Context, to, subject, body string) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.sent = append(m.sent, to+"|"+subject+"|"+body)
		return nil
	})
}

func (m *mailbox) subjects() string {
	m.r.mailed()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, s := range m.sent {
		out = append(out, strings.Split(s, "|")[1])
	}
	return strings.Join(out, ";")
}

func (r *rig) openInvoices(acc string) []string {
	r.t.Helper()
	rows, err := r.db.R.Query(`SELECT id FROM orders WHERE account_id = ? AND kind = 'renewal' AND status = ?`, acc, AwaitingPayment)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

func TestInvoicesBeforeTheEndRemindersAndCredit(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mb mailbox
	mb.use(r)
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 10, GraceDays: 3, TerminateDays: 3}}); err == nil {
		t.Fatal("removal 3 days after suspension was accepted")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 10, GraceDays: 3, Bank: "IBAN DE00 1234"}}); err != nil {
		t.Fatal(err)
	}
	acc, until := r.monthlyCustomer("ivy")
	// Credit from the admin is used first.
	if _, err := r.s.AddCredit(ctx, c, r.admin, acc, CreditInput{AmountMinor: -1, Currency: "usd", Reason: "x"}); err == nil {
		t.Fatal("credit below zero")
	}
	if _, err := r.s.AddCredit(ctx, c, r.admin, acc, CreditInput{AmountMinor: 300, Currency: "usd"}); err == nil {
		t.Fatal("credit without a reason")
	}
	if _, err := r.s.AddCredit(ctx, c, r.admin, acc, CreditInput{AmountMinor: 300, Currency: "usd", Reason: "sorry for the outage"}); err != nil {
		t.Fatal(err)
	}
	// Too early: nothing. Ten days before: one invoice, written about, due when the paid time ends.
	r.s.now = func() time.Time { return until.AddDate(0, 0, -11) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil || len(r.openInvoices(acc)) != 0 {
		t.Fatalf("early: %v %v", err, r.openInvoices(acc))
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -9) }
	for range 2 {
		if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
			t.Fatal(err)
		}
	}
	open := r.openInvoices(acc)
	if len(open) != 1 || !strings.Contains(mb.subjects(), "New invoice") {
		t.Fatalf("invoices %v, mails %s", open, mb.subjects())
	}
	inv, err := r.s.Invoice(ctx, open[0])
	if err != nil || inv.DueAt == nil || !inv.DueAt.Equal(until) || inv.CreditMinor != 300 || inv.DueMinor != 200 ||
		strings.Join(inv.Methods, ",") != "stripe,bank" || inv.BankInstructions != "IBAN DE00 1234" || len(inv.Lines) != 1 {
		t.Fatalf("invoice: %+v %v", inv, err)
	}
	// The customer renewing gets the same invoice, at the rest of the price.
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	res, err := r.s.RenewMine(ctx, c, me)
	if err != nil || res.ID != open[0] || r.forms[len(r.forms)-1]["line_items[0][price_data][unit_amount]"][0] != "200" {
		t.Fatalf("%+v %v", res, err)
	}
	mine, err := r.s.Billing(ctx, me)
	if err != nil || len(mine.Invoices) != 1 || len(mine.Credit) != 0 {
		t.Fatalf("billing: %+v %v", mine, err)
	}
	events := make(chan string, 10)
	r.s.UseEvents(func(_ context.Context, sid, ev string, d map[string]any) {
		events <- fmt.Sprintf("%q %s %v %v %v", sid, ev, d["order_id"] == open[0], d["days_late"], d["kind"])
	})
	// On the due date and three days late: one reminder each, never twice.
	r.s.now = func() time.Time { return until.Add(time.Hour) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	r.s.now = func() time.Time { return until.AddDate(0, 0, 3).Add(time.Hour) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	if got := mb.subjects(); strings.Count(got, "Invoice due today") != 1 || strings.Count(got, "Invoice overdue") != 1 {
		t.Fatalf("mails: %s", got)
	}
	// Paid by card for the rest.
	if err := r.hook(completed("evt_ivy2", open[0], "cs_"+fmt.Sprint(len(r.forms)), 200, "usd")); err != nil {
		t.Fatal(err)
	}
	_ = r.hook(completed("evt_ivy2", open[0], "cs_"+fmt.Sprint(len(r.forms)), 200, "usd")) // replayed: no second event
	r.s.UseEvents(nil)
	var got []string
	for len(events) > 0 {
		got = append(got, <-events)
	}
	if strings.Join(got, "|") != `"" invoice.overdue true 3 <nil>|"" order.paid true <nil> renewal` {
		t.Fatalf("webhook events: %q", got)
	}
	r.waitStatus(open[0], Active)
	if inv, _ := r.s.Invoice(ctx, open[0]); inv.Method != "stripe" || inv.Number == 0 || inv.CreditMinor != 300 {
		t.Fatalf("paid invoice: %+v", inv)
	}
	// Refunded to credit: the whole amount comes back as credit.
	if err := r.s.Refund(ctx, c, r.admin, open[0], RefundInput{ToCredit: true}); err != nil {
		t.Fatal(err)
	}
	if inv, _ := r.s.Invoice(ctx, open[0]); len(inv.Payments) != 2 || inv.Payments[0].CreditNo != 0 || inv.Payments[1].CreditNo != 1 {
		t.Fatalf("credit note: %+v", inv.Payments)
	}
	cr, _ := r.s.AccountCredit(ctx, r.admin, acc)
	if len(cr.Balance) != 1 || cr.Balance[0].AmountMinor != 500 {
		t.Fatalf("credit: %+v", cr)
	}
	// The next invoice is paid from credit alone.
	until2, _ := r.subscription(acc)
	r.s.now = func() time.Time { return until2.AddDate(0, 0, -5) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	var id, method string
	if err := r.db.R.QueryRow(`SELECT id, method FROM orders WHERE account_id = ? AND kind = 'renewal' ORDER BY created_at DESC LIMIT 1`, acc).Scan(&id, &method); err != nil || method != "credit" {
		t.Fatalf("%s %s %v", id, method, err)
	}
	r.waitStatus(id, Active)
	if cr, _ := r.s.AccountCredit(ctx, r.admin, acc); len(cr.Balance) != 0 {
		t.Fatalf("credit left: %+v", cr)
	}
}

func TestCancellingGivesCreditBackAndLapsedAccountsGo(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mb mailbox
	mb.use(r)
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 7, GraceDays: 2, TerminateDays: 10}}); err != nil {
		t.Fatal(err)
	}
	acc, until := r.monthlyCustomer("jo")
	if _, err := r.s.AddCredit(ctx, c, r.admin, acc, CreditInput{AmountMinor: 100, Currency: "usd", Reason: "promo"}); err != nil {
		t.Fatal(err)
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -3) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	if len(r.openInvoices(acc)) != 1 {
		t.Fatal("no invoice")
	}
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	if err := r.s.SetCancelled(ctx, c, me, true); err != nil {
		t.Fatal(err)
	}
	if cr, _ := r.s.AccountCredit(ctx, r.admin, acc); len(r.openInvoices(acc)) != 0 || len(cr.Balance) != 1 || cr.Balance[0].AmountMinor != 100 {
		t.Fatalf("after cancel: open %v credit %+v", r.openInvoices(acc), cr)
	}
	// Taking the cancel back raises the invoice again; not paying gets the account suspended, then removed.
	if err := r.s.SetCancelled(ctx, c, me, false); err != nil {
		t.Fatal(err)
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, 3) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	if len(r.accts.suspended) != 1 || len(r.openInvoices(acc)) != 1 {
		t.Fatalf("suspended %v open %v", r.accts.suspended, r.openInvoices(acc))
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, 11) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	if len(r.accts.terminated) != 0 {
		t.Fatal("removed too early")
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, 13) }
	_, _ = r.s.renewalsJob(ctx, nil, quiet{})
	var n int
	_ = r.db.R.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE account_id = ?`, acc).Scan(&n)
	if len(r.accts.terminated) != 1 || n != 0 || len(r.openInvoices(acc)) != 0 || !strings.Contains(mb.subjects(), "Your hosting was removed") {
		t.Fatalf("terminated %v subs %d open %v mails %s", r.accts.terminated, n, r.openInvoices(acc), mb.subjects())
	}
	// Someone else's invoice cannot be paid from your credit.
	other := &auth.Principal{Login: &store.Login{ID: "U2", Role: store.RoleUser, AccountID: "ACCX"}, Session: &store.Session{}}
	var id string
	_ = r.db.R.QueryRow(`SELECT id FROM orders WHERE account_id = ? LIMIT 1`, acc).Scan(&id)
	if _, err := r.s.UseMyCredit(ctx, c, other, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

// paypalFake is PayPal's API: a token, orders, captures and refunds.
type paypalFake struct {
	mu       sync.Mutex
	srv      *httptest.Server
	captured int
	value    string // what a capture reports
	refunds  []string
	idem     []string
	approved bool // what a GET of an order says: APPROVED, or still waiting for the buyer
}

func newPayPalFake(t *testing.T) *paypalFake {
	f := &paypalFake{value: ""}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.idem = append(f.idem, r.Header.Get("PayPal-Request-Id"))
		switch {
		case r.URL.Path == "/v1/oauth2/token":
			if u, p, _ := r.BasicAuth(); u != "cid" || p != "csecret" {
				http.Error(w, `{"name":"AUTH"}`, http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"access_token":"tok"}`)
		case r.Header.Get("Authorization") != "Bearer tok":
			http.Error(w, `{}`, http.StatusUnauthorized)
		case r.URL.Path == "/v2/checkout/orders":
			var in struct {
				PurchaseUnits []struct {
					ReferenceID string `json:"reference_id"`
					Amount      struct{ Value string }
				} `json:"purchase_units"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if f.value == "" {
				f.value = in.PurchaseUnits[0].Amount.Value
			}
			fmt.Fprintf(w, `{"id":"PP-%s","status":"PAYER_ACTION_REQUIRED","links":[{"rel":"payer-action","href":"https://paypal.example/approve"}]}`, in.PurchaseUnits[0].ReferenceID)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v2/checkout/orders/"):
			st := "PAYER_ACTION_REQUIRED"
			if f.approved {
				st = "APPROVED"
			}
			fmt.Fprintf(w, `{"status":%q}`, st)
		case strings.HasSuffix(r.URL.Path, "/capture"):
			f.captured++
			ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v2/checkout/orders/PP-"), "/capture")
			fmt.Fprintf(w, `{"status":"COMPLETED","purchase_units":[{"reference_id":%q,"payments":{"captures":[{"id":"CAP1","status":"COMPLETED","amount":{"currency_code":"USD","value":%q}}]}}]}`, ref, f.value)
		case strings.HasPrefix(r.URL.Path, "/v2/payments/captures/"):
			f.refunds = append(f.refunds, r.URL.Path)
			fmt.Fprint(w, `{"status":"COMPLETED"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestPayPal(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	pp := newPayPalFake(t)
	r.s.UsePayPalAPI(pp.srv.URL)
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", PayPal: &PayPalInput{ClientID: "cid"}}); err == nil {
		t.Fatal("PayPal without a secret")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", PayPal: &PayPalInput{ClientID: "cid", Secret: "csecret", Sandbox: true}}); err != nil {
		t.Fatal(err)
	}
	if g, _ := r.s.GetSettings(ctx, r.admin); g.PayPal.ClientID != "cid" || !g.PayPal.SecretSet || !g.PayPal.Sandbox {
		t.Fatalf("%+v", g.PayPal)
	}
	acc, until := r.monthlyCustomer("pia")
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -1) }
	res, err := r.s.RenewMine(ctx, c, me) // Stripe is set up too: the renew button goes to Stripe
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Pay(ctx, c, res.ID, PayInput{Method: "bank"}); err == nil {
		t.Fatal("bank transfer is not set up")
	}
	got, err := r.s.Pay(ctx, c, res.ID, PayInput{Method: "paypal"})
	if err != nil || got.CheckoutURL != "https://paypal.example/approve" {
		t.Fatalf("%+v %v", got, err)
	}
	st, err := r.s.CapturePayPal(ctx, c, res.ID)
	if err != nil || st != Paid {
		t.Fatalf("%s %v", st, err)
	}
	r.waitStatus(res.ID, Active)
	if st, _ := r.s.CapturePayPal(ctx, c, res.ID); st != Active || pp.captured != 1 {
		t.Fatalf("captured twice: %s %d", st, pp.captured)
	}
	if inv, _ := r.s.Invoice(ctx, res.ID); inv.Method != "paypal" {
		t.Fatalf("%+v", inv)
	}
	if err := r.s.Refund(ctx, c, r.admin, res.ID, RefundInput{}); err != nil || len(pp.refunds) != 1 || pp.refunds[0] != "/v2/payments/captures/CAP1/refund" {
		t.Fatalf("%v %v", err, pp.refunds)
	}
	// A capture for another amount is for a person to look at.
	until2, _ := r.subscription(acc)
	r.s.now = func() time.Time { return until2.AddDate(0, 0, -1) }
	res2, _ := r.s.RenewMine(ctx, c, me)
	pp.value = "1.00"
	if _, err := r.s.Pay(ctx, c, res2.ID, PayInput{Method: "paypal"}); err != nil {
		t.Fatal(err)
	}
	if st, err := r.s.CapturePayPal(ctx, c, res2.ID); err != nil || st != NeedsAttention {
		t.Fatalf("%s %v", st, err)
	}
	var cf *apperr.Conflict
	if _, err := r.s.CapturePayPal(ctx, c, "nope"); !errors.Is(err, store.ErrNotFound) && !errors.As(err, &cf) {
		t.Fatal(err)
	}
}

// B7: a buyer who approved at PayPal and closed the tab still pays: the sweep captures the approved order, once.
func TestPayPalSweep(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	pp := newPayPalFake(t)
	r.s.UsePayPalAPI(pp.srv.URL)
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", PayPal: &PayPalInput{ClientID: "cid", Secret: "csecret"}}); err != nil {
		t.Fatal(err)
	}
	acc, until := r.monthlyCustomer("pat")
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -1) }
	res, err := r.s.RenewMine(ctx, c, me)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Pay(ctx, c, res.ID, PayInput{Method: "paypal"}); err != nil {
		t.Fatal(err)
	}
	sweep := func() map[string]int {
		out, err := r.s.paypalSweepJob(ctx, nil, quiet{})
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]int)
	}
	if got := sweep(); got["checked"] != 1 || got["captured"] != 0 || pp.captured != 0 {
		t.Fatalf("not approved yet, but: %v, %d captures", got, pp.captured)
	}
	pp.mu.Lock()
	pp.approved = true
	pp.mu.Unlock()
	if got := sweep(); got["captured"] != 1 {
		t.Fatalf("%v", got)
	}
	r.waitStatus(res.ID, Active)
	if got := sweep(); got["checked"] != 0 || pp.captured != 1 {
		t.Fatalf("swept again: %v, %d captures", got, pp.captured)
	}
}

func TestPayPalValues(t *testing.T) {
	for _, c := range []struct {
		minor int64
		cur   string
		want  string
	}{{1250, "eur", "12.50"}, {5, "usd", "0.05"}, {125000, "huf", "1250"}} {
		if got := paypalValue(c.minor, c.cur); got != c.want {
			t.Errorf("%d %s: %s", c.minor, c.cur, got)
		}
		if back, ok := parsePayPalValue(c.want, c.cur); !ok || back != c.minor {
			t.Errorf("parse %s: %d", c.want, back)
		}
	}
	if _, ok := parsePayPalValue("12.5", "eur"); ok {
		t.Error("one decimal")
	}
	if paypalPayable(12550, "huf") || !paypalPayable(12500, "huf") || !paypalPayable(12550, "eur") {
		t.Error("PayPal offered for forints with cents, or refused a whole amount")
	}
	for _, c := range []string{"jpy", "krw", "kwd", "US", "usdd"} {
		if validCurrency(c) {
			t.Errorf("%s was taken as a currency the store can sell in", c)
		}
	}
}

// B4: the daily run and the customer's "Renew now" at the same moment make one renewal invoice, not two.
func TestOneRenewalInvoiceAtATime(t *testing.T) {
	r := newRig(t)
	r.configure()
	acc, _ := r.monthlyCustomer("tom")
	ctx := context.Background()
	sub, err := r.s.subscriptionWhere(ctx, `account_id = ?`, acc)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			id, err := r.s.raiseRenewal(ctx, auth.Client{}, sub, i%2 == 0)
			if err != nil {
				t.Error(err)
			}
			ids[i] = id
		})
	}
	wg.Wait()
	var n int
	if err := r.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE account_id = ? AND kind = 'renewal'`, acc).Scan(&n); err != nil || n != 1 {
		t.Fatalf("renewal invoices: %d %v", n, err)
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("different invoices: %v", ids)
		}
	}
}
