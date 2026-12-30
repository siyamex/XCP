package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// providerFake answers as Mollie and Razorpay do in their docs; pages end as the test says.
type providerFake struct {
	mu      sync.Mutex
	pages   map[string]map[string]any // ref -> the state asked for
	refunds []map[string]any
	down    bool
}

func (f *providerFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user, pass, _ := r.BasicAuth(); r.Header.Get("Authorization") != "Bearer test_0123456789abcdef" && (user != "rzp_test_1" || pass != "secret-of-razor") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	var in map[string]any
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &in)
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet:
		reply(f.pages[parts[2]])
	case len(parts) == 4: // …/refunds, …/refund
		in["idem"] = r.Header.Get("Idempotency-Key") + r.Header.Get("X-Refund-Idempotency")
		f.refunds = append(f.refunds, in)
		reply(map[string]any{"id": "re_1", "status": "pending"})
	case parts[1] == "payments":
		ref := fmt.Sprintf("tr_%d", len(f.pages)+1)
		f.pages[ref] = map[string]any{"status": "open", "amount": in["amount"]}
		reply(map[string]any{"id": ref, "_links": map[string]any{"checkout": map[string]any{"href": "https://pay.example/" + ref}}})
	default:
		ref := fmt.Sprintf("plink_%d", len(f.pages)+1)
		f.pages[ref] = map[string]any{"status": "created", "amount_paid": 0, "currency": in["currency"], "payments": nil, "asked": in["amount"], "reference_id": in["reference_id"]}
		reply(map[string]any{"id": ref, "short_url": "https://rzp.example/" + ref})
	}
}

func (f *providerFake) end(ref string, set map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range set {
		f.pages[ref][k] = v
	}
}

func TestBuiltinGateways(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	f := &providerFake{pages: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	r.s.gatewayBase = srv.URL
	save := func(gs ...GatewayInput) error {
		_, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Gateways: &gs})
		return err
	}
	mollie, razor := GatewayInput{ID: "mollie", Kind: "mollie", Name: "Mollie", Secret: "test_0123456789abcdef"}, GatewayInput{ID: "razorpay", Kind: "razorpay", Name: "Razorpay", Secret: "rzp_test_1:secret-of-razor"}
	for _, bad := range []GatewayInput{
		{ID: "x1", Kind: "other", Name: "X", Secret: "test_0123456789abcdef"},
		{ID: "x1", Kind: "mollie", Name: "X"},
		{ID: "x1", Kind: "razorpay", Name: "X", Secret: "a-secret-without-the-key-id"},
	} {
		if err := save(bad); err == nil {
			t.Fatalf("saved %+v", bad)
		}
	}
	if err := save(mollie, razor); err != nil {
		t.Fatal(err)
	}
	// A key is one provider's: the same name for another one does not keep it.
	if err := save(GatewayInput{ID: "mollie", Kind: "razorpay", Name: "X"}); err == nil {
		t.Fatal("the key moved to another provider")
	}

	acc, until := r.monthlyCustomer("mia")
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	invoice := func() Invoice {
		t.Helper()
		until, _ = r.subscription(acc)
		r.s.now = func() time.Time { return until.AddDate(0, 0, -1) }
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
	pay := func(id, method, want string) {
		t.Helper()
		if p, err := r.s.Pay(ctx, c, id, PayInput{Method: method}); err != nil || p.CheckoutURL != want {
			t.Fatalf("%+v %v, want %s", p, err, want)
		}
	}
	check := func(id, want string) {
		t.Helper()
		if st, err := r.s.CheckGateways(ctx, c, id); err != nil || st != want {
			t.Fatalf("%s %v, want %s", st, err, want)
		}
	}

	// Mollie: open, then paid; the buyer's return settles it, once.
	inv := invoice()
	pay(inv.ID, "mollie", "https://pay.example/tr_1")
	check(inv.ID, AwaitingPayment)
	f.end("tr_1", map[string]any{"status": "paid"})
	f.down = true
	if _, err := r.s.CheckGateways(ctx, c, inv.ID); err == nil {
		t.Fatal("an answer without the provider")
	}
	f.down = false
	if _, err := r.s.CheckGateways(ctx, c, inv.ID); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(inv.ID, Active)
	if v, _ := r.s.Invoice(ctx, inv.ID); v.Method != "mollie" || len(v.Payments) != 1 || v.Payments[0].Reference != "tr_1" || v.Payments[0].AmountMinor != inv.DueMinor {
		t.Fatalf("%+v", v)
	}
	if err := r.s.Refund(ctx, c, r.admin, inv.ID, RefundInput{AmountMinor: 105}); err != nil {
		t.Fatal(err)
	}
	if got := f.refunds[0]; got["amount"].(map[string]any)["value"] != "1.05" || got["amount"].(map[string]any)["currency"] != "USD" || got["idem"] == "" {
		t.Fatalf("%v", got)
	}

	// Razorpay: the first page ends unpaid, the buyer pays the second and never comes back: the sweep finds it.
	inv = invoice()
	pay(inv.ID, "razorpay", "https://rzp.example/plink_2")
	f.end("plink_2", map[string]any{"status": "expired"})
	pay(inv.ID, "razorpay", "https://rzp.example/plink_3")
	if n := len(f.pages["plink_3"]["reference_id"].(string)); n > 40 {
		t.Fatalf("a reference of %d characters", n)
	}
	f.end("plink_3", map[string]any{"status": "paid", "amount_paid": inv.DueMinor, "payments": []any{map[string]any{"payment_id": "pay_9"}}})
	if _, err := r.s.paypalSweepJob(ctx, &jobs.Job{}, nopReporter{}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(inv.ID, Active)
	if v, _ := r.s.Invoice(ctx, inv.ID); v.Method != "razorpay" || len(v.Payments) != 1 || v.Payments[0].Reference != "pay_9" {
		t.Fatalf("%+v", v)
	}
	if err := r.s.Refund(ctx, c, r.admin, inv.ID, RefundInput{AmountMinor: 100}); err != nil || f.refunds[1]["amount"] != float64(100) || f.refunds[1]["receipt"] == "" {
		t.Fatalf("%v %v", err, f.refunds)
	}

	// Paid, but less than was due: a person must look.
	inv = invoice()
	pay(inv.ID, "mollie", "https://pay.example/tr_4")
	f.end("tr_4", map[string]any{"status": "paid", "amount": map[string]any{"currency": "USD", "value": "0.01"}})
	check(inv.ID, Paid) // all a visitor learns
	if st, detail := r.status(inv.ID); st != NeedsAttention || !strings.Contains(detail, "Gateway mollie") {
		t.Fatalf("%s %s", st, detail)
	}

	// A built-in gateway is never told by a signed message, not even with its key.
	body := []byte(`{"event_id":"e","invoice":"` + inv.ID + `","status":"paid","amount_minor":1,"currency":"usd","reference":"x"}`)
	if err := r.s.GatewayCallback(ctx, c, "mollie", body, signGateway(mollie.Secret, body, r.s.now())); err == nil {
		t.Fatal("a signed message was taken")
	}
}
