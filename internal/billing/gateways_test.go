package billing

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

const gwSecret = "a gateway secret of some length"

// ADR-0210: a gateway outside XCP opens the payment page, says the invoice was paid, and sends money back.
func TestCustomGateway(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mu sync.Mutex
	var got []map[string]any
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if verifySignature(gwSecret, body, req.Header.Get(sigHeader), r.s.now()) != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		mu.Lock()
		got = append(got, in)
		mu.Unlock()
		if in["action"] == "refund" {
			_, _ = w.Write([]byte(`{"reference":"RF1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"url":"https://gw.example/pay/` + in["invoice"].(string) + `"}`))
	}))
	t.Cleanup(gw.Close)
	seen := func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}

	save := func(gs ...GatewayInput) error {
		_, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Gateways: &gs})
		return err
	}
	for _, bad := range []GatewayInput{
		{ID: "stripe", Name: "S", URL: gw.URL, Secret: gwSecret},
		{ID: "mygw", Name: "My", URL: "http://pay.example.com/x", Secret: gwSecret},
		{ID: "mygw", Name: "My", URL: gw.URL},
		{ID: "mygw", Name: "My", URL: gw.URL, Secret: "short"},
	} {
		if err := save(bad); err == nil {
			t.Fatalf("saved %+v", bad)
		}
	}
	if err := save(GatewayInput{ID: "mygw", Name: "My Bank", URL: gw.URL, Secret: gwSecret}); err != nil {
		t.Fatal(err)
	}
	if err := save(GatewayInput{ID: "mygw", Name: "My Bank Pay", URL: gw.URL}); err != nil { // the secret is kept
		t.Fatal(err)
	}
	if g, _ := r.s.GetSettings(ctx, r.admin); len(g.Gateways) != 1 || !g.Gateways[0].SecretSet || g.Gateways[0].Name != "My Bank Pay" {
		t.Fatalf("%+v", g.Gateways)
	}

	acc, until := r.monthlyCustomer("gia")
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	r.s.now = func() time.Time { return until.AddDate(0, 0, -1) }
	res, err := r.s.RenewMine(ctx, c, me)
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := r.s.Invoice(ctx, res.ID)
	if len(inv.Gateways) != 1 || inv.Gateways[0].Name != "My Bank Pay" {
		t.Fatalf("%+v %+v", inv.Methods, inv.Gateways)
	}
	pay, err := r.s.Pay(ctx, c, res.ID, PayInput{Method: "mygw"})
	if err != nil || pay.CheckoutURL != "https://gw.example/pay/"+res.ID {
		t.Fatalf("%+v %v", pay, err)
	}
	if got := seen(); len(got) != 1 || got[0]["action"] != "pay" || got[0]["amount_minor"] != float64(inv.DueMinor) || got[0]["callback_url"] != "https://panel.example.com/api/v1/store/gateways/mygw/callback" {
		t.Fatalf("%v", got)
	}

	event := func(id, inv string, amount int64) []byte {
		b, _ := json.Marshal(map[string]any{"event_id": id, "invoice": inv, "status": "paid", "amount_minor": amount, "currency": "usd", "reference": "P-" + id})
		return b
	}
	body := event("e1", res.ID, inv.DueMinor)
	if err := r.s.GatewayCallback(ctx, c, "mygw", body, signGateway("another secret entirely", body, r.s.now())); err == nil {
		t.Fatal("a forged event was taken")
	}
	if err := r.s.GatewayCallback(ctx, c, "nogw", body, signGateway(gwSecret, body, r.s.now())); err == nil {
		t.Fatal("an unknown gateway was taken")
	}
	for range 2 { // the same event twice counts once
		if err := r.s.GatewayCallback(ctx, c, "mygw", body, signGateway(gwSecret, body, r.s.now())); err != nil {
			t.Fatal(err)
		}
	}
	r.waitStatus(res.ID, Active)
	if inv, _ = r.s.Invoice(ctx, res.ID); inv.Method != "mygw" || len(inv.Payments) != 1 || inv.Payments[0].Reference != "P-e1" {
		t.Fatalf("%+v", inv)
	}

	// The refund goes back through the gateway, with its payment id.
	if err := r.s.Refund(ctx, c, r.admin, res.ID, RefundInput{AmountMinor: 100}); err != nil {
		t.Fatal(err)
	}
	if got := seen(); got[len(got)-1]["action"] != "refund" || got[len(got)-1]["reference"] != "P-e1" || got[len(got)-1]["amount_minor"] != float64(100) {
		t.Fatalf("%v", got)
	}
	if inv, _ = r.s.Invoice(ctx, res.ID); len(inv.Payments) != 2 || inv.Payments[1].Method != "mygw" || inv.Payments[1].Reference != "RF1" {
		t.Fatalf("%+v", inv.Payments)
	}

	// Paid, but not what was due: a person must look.
	until2, _ := r.subscription(acc)
	r.s.now = func() time.Time { return until2.AddDate(0, 0, -1) }
	res2, _ := r.s.RenewMine(ctx, c, me)
	body = event("e2", res2.ID, 1)
	if err := r.s.GatewayCallback(ctx, c, "mygw", body, signGateway(gwSecret, body, r.s.now())); err != nil {
		t.Fatal(err)
	}
	if st, detail := r.status(res2.ID); st != NeedsAttention || detail == "" {
		t.Fatalf("%s %s", st, detail)
	}
}
