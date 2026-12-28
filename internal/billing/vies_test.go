package billing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
)

func TestVATNumberCheck(t *testing.T) {
	r := newRig(t)
	var calls atomic.Int32
	vies := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		var in struct{ CountryCode, VatNumber string }
		_ = json.NewDecoder(req.Body).Decode(&in)
		switch in.CountryCode + in.VatNumber {
		case "DE123456789", "EL094014201":
			_, _ = w.Write([]byte(`{"valid":true}`))
		case "DE555":
			_, _ = w.Write([]byte(`{"valid":false,"userError":"MS_UNAVAILABLE"}`))
		default:
			_, _ = w.Write([]byte(`{"valid":false,"userError":"INVALID"}`))
		}
	}))
	defer vies.Close()
	r.s.UseVIESAPI(vies.URL)
	ctx := context.Background()
	if !r.s.vatValid(ctx, "DE", "DE123456789") || !r.s.vatValid(ctx, "DE", "123456789") || calls.Load() != 1 {
		t.Fatalf("a valid number, then from the cache: calls %d", calls.Load())
	}
	if !r.s.vatValid(ctx, "GR", "EL094014201") {
		t.Fatal("Greece is EL at VIES")
	}
	for range 2 {
		if r.s.vatValid(ctx, "DE", "DE000") {
			t.Fatal("an invalid number passed")
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("an invalid number: not valid, and kept for an hour: calls %d", calls.Load())
	}
	for range 2 {
		if r.s.vatValid(ctx, "DE", "DE555") {
			t.Fatal("VIES down, yet valid")
		}
	}
	if calls.Load() != 5 {
		t.Fatalf("VIES down: not valid, and asked again: calls %d", calls.Load())
	}

	// The store gives the reverse charge only to a number VIES knows.
	tax := Tax{Exclusive: true, Country: "FR", ReverseCharge: true, Rules: []TaxRule{{Country: "*", Name: "VAT", BP: 2000}}}
	if _, err := r.s.SaveSettings(ctx, auth.Client{}, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Tax: &tax}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"DE123456789": true, "DE000": false} {
		ch, err := r.s.chargeFor(ctx, 1000, 0, Profile{Country: "DE", TaxID: id})
		if err != nil || ch.ReverseCharge != want || (want && ch.TotalMinor != 1000) || (!want && ch.TotalMinor != 1200) {
			t.Errorf("%s: %+v %v", id, ch, err)
		}
	}
}
