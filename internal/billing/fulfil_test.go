package billing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
)

// A product delivered by a module is set up when paid and the customer sees what it gave; one delivered by hand waits for staff (ADR-0230).
func TestProductsDeliveredByModuleAndByHand(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mu sync.Mutex
	var calls []string
	mod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(req.Body).Decode(&in)
		mu.Lock()
		calls = append(calls, in["action"].(string)+" "+req.Header.Get("X-XCP-Signature"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"detail":"LICENCE-123"}`))
	}))
	defer mod.Close()
	if _, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "Licence", PriceMinor: 300, Currency: "usd", Cycle: "monthly", ForSale: true, Fulfil: FulfilModule, ModuleURL: mod.URL}); err == nil {
		t.Error("a module without a secret was taken")
	}
	lic, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "Licence", PriceMinor: 300, Currency: "usd", Cycle: "monthly", ForSale: true, Fulfil: FulfilModule, ModuleURL: mod.URL, ModuleSecret: "a module secret 1234"})
	if err != nil || !lic.SecretSet || lic.ModuleSecret != "" {
		t.Fatalf("%+v %v", lic, err)
	}
	if again, err := r.s.SaveAddon(ctx, c, r.admin, lic); err != nil || !again.SecretSet { // saved without the secret: it is kept
		t.Fatalf("%+v %v", again, err)
	}
	ssl, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "SSL setup", PriceMinor: 100, Currency: "usd", Cycle: "yearly", ForSale: true, Fulfil: FulfilManual})
	if err != nil {
		t.Fatal(err)
	}
	if sale, _ := r.s.StoreAddons(ctx); len(sale) != 2 || sale[0].ModuleURL != "" && sale[1].ModuleURL != "" {
		t.Errorf("the module address is shown to buyers: %+v", sale)
	}
	acc, _ := r.monthlyCustomer("lena")
	for _, a := range []Addon{lic, ssl} {
		res, err := r.s.BuyAddon(ctx, c, customer(acc), a.ID)
		if err != nil {
			t.Fatal(err)
		}
		r.payByStripe(res.ID, int(a.PriceMinor))
	}
	var mine MyAddons
	for range 6000 {
		if mine, _ = r.s.AddonsMine(ctx, customer(acc)); len(mine.Mine) == 2 && (mine.Mine[0].Detail != "" || mine.Mine[1].Detail != "") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := map[string]AccountAddon{}
	for _, m := range mine.Mine {
		got[m.Name] = m
	}
	if l := got["Licence"]; l.FulfilState != "done" || l.Detail != "LICENCE-123" {
		t.Errorf("the module product: %+v", l)
	}
	mu.Lock()
	if len(calls) != 1 || calls[0][:7] != "create " || len(calls[0]) < 20 {
		t.Errorf("module calls: %v", calls)
	}
	mu.Unlock()
	if s := got["SSL setup"]; s.FulfilState != "pending" {
		t.Errorf("the manual product: %+v", s)
	}
	ds, err := r.s.Deliveries(ctx, r.admin)
	if err != nil || len(ds) != 1 || ds[0].Product != "SSL setup" || ds[0].Username != "lena" {
		t.Fatalf("deliveries: %+v %v", ds, err)
	}
	if err := r.s.Deliver(ctx, c, customer(acc), ds[0].ID, DeliverInput{}); err == nil {
		t.Error("a customer delivered it")
	}
	if err := r.s.Deliver(ctx, c, r.admin, ds[0].ID, DeliverInput{Detail: "Installed on lena.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Deliver(ctx, c, r.admin, ds[0].ID, DeliverInput{}); err == nil {
		t.Error("delivered twice")
	}
	if ds, _ := r.s.Deliveries(ctx, r.admin); len(ds) != 0 {
		t.Errorf("still to deliver: %+v", ds)
	}
}
