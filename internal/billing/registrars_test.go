package billing

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestRegistrarPerTLD(t *testing.T) {
	r := newRig(t)
	r.configure()
	r.s.rdap = newRDAP(t)
	ctx, c := context.Background(), auth.Client{}
	srv, calls := fakeNamecheap(t)
	r.s.UseRegistrarAPI(srv.URL)
	var mu sync.Mutex
	var got []map[string]any
	br := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if VerifySignature(gwSecret, body, req.Header.Get(sigHeader), r.s.now()) != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		mu.Lock()
		got = append(got, in)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"auth_code":"EPP-42"}`))
	}))
	t.Cleanup(br.Close)
	site := "https://panel.example.com"
	for _, bad := range [][]TLDRegistrarInput{
		{{Name: "uk", URL: br.URL, TLDs: []string{"uk"}}}, // no secret
		{{Name: "uk", URL: br.URL, TLDs: []string{"uk"}, Secret: gwSecret}, {Name: "uk2", URL: br.URL, TLDs: []string{".UK"}, Secret: gwSecret}}, // a TLD twice
		{{Name: "Bad Name", URL: br.URL, TLDs: []string{"uk"}, Secret: gwSecret}},
		{{Name: "uk", URL: "http://reg.example.com", TLDs: []string{"uk"}, Secret: gwSecret}},
		{{Name: "uk", URL: br.URL, Secret: gwSecret}}, // no TLD
	} {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, TLDRegistrars: &bad}); err == nil {
			t.Fatalf("saved %+v", bad)
		}
	}
	st, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{
		SiteURL:       site,
		Registrar:     &RegistrarInput{Kind: "namecheap", APIUser: "shop", ClientIP: "203.0.113.5", APIKey: "k"},
		TLDRegistrars: &[]TLDRegistrarInput{{Name: "uknic", URL: br.URL, TLDs: []string{".UK", "co.uk"}, Secret: gwSecret}},
	})
	if err != nil || len(st.TLDRegs) != 1 || !st.TLDRegs[0].SecretSet || st.TLDRegs[0].TLDs[0] != "uk" {
		t.Fatalf("%+v %v", st.TLDRegs, err)
	}
	// Saved again without the secret: kept.
	if st, err = r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, TLDRegistrars: &[]TLDRegistrarInput{{Name: "uknic", URL: br.URL, TLDs: []string{"uk", "co.uk"}}}}); err != nil || !st.TLDRegs[0].SecretSet {
		t.Fatal(err)
	}

	// .uk goes to the bridge, .com to Namecheap.
	if _, name, _ := r.s.registrarFor(ctx, "shop.uk"); name != "bridge:uknic" {
		t.Fatal(name)
	}
	if _, name, _ := r.s.registrarFor(ctx, "shop.com"); name != "namecheap" {
		t.Fatal(name)
	}
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: "uk", PriceMinor: 3000, Currency: "usd", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	holder := &Profile{Name: "Ali Example", Address: "2 High St", City: "Leeds", Postcode: "LS1 1AA", Country: "GB", Phone: "+44.1130000000"}
	o, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.uk", Email: "ali@example.com", Buyer: holder})
	if err != nil {
		t.Fatal(err)
	}
	r.payByStripe(o.ID, 3000)
	n := len(calls())
	mu.Lock()
	if len(got) != 1 || got[0]["action"] != "register" || got[0]["domain"] != "free.uk" || n != 0 {
		t.Fatalf("bridge %v, namecheap %d calls", got, n)
	}
	mu.Unlock()
	regs, err := r.s.DomainRegistrations(ctx, r.admin)
	if err != nil || len(regs) != 1 || regs[0].Registrar != "bridge:uknic" {
		t.Fatalf("%+v %v", regs, err)
	}
	// Its transfer code comes from its own bridge.
	me := &auth.Principal{Login: &store.Login{ID: "ADM", Role: store.RoleAdmin}, Session: &store.Session{}}
	if code, err := r.s.DomainAuthCode(ctx, c, me, "free.uk"); err != nil || code != "EPP-42" {
		t.Fatal(code, err)
	}
	// Removed from the settings: its domains are managed by hand again.
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, TLDRegistrars: &[]TLDRegistrarInput{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.DomainAuthCode(ctx, c, me, "free.uk"); !isConflict(err, "by_hand") {
		t.Fatal(err)
	}
}
