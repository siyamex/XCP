package billing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
)

// A customer orders in a currency the store offers: the price is converted and the order is kept in it; the ECB's rates replace the
// saved ones once a day (ADR-0228).
func TestOrderInAnotherCurrency(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Currencies: &Currencies{Base: "usd", Rates: []CurrencyRate{{Code: "usd", RateMicro: 1}}}}); err == nil {
		t.Error("the base listed again was taken")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Currencies: &Currencies{Base: "usd", Rates: []CurrencyRate{{Code: "EUR", RateMicro: 925_000}}, Sync: true}}); err != nil {
		t.Fatal(err)
	}
	q, err := r.s.Quote(ctx, c, QuoteInput{PackageID: "PBIG", Currency: "eur"})
	if err != nil || q.TotalMinor != 463 { // 5.00 USD at 0.925 is 4.625, rounded up
		t.Errorf("the quote in euros: %+v %v", q, err)
	}
	if _, err := r.s.Quote(ctx, c, QuoteInput{PackageID: "PBIG", Currency: "gbp"}); err == nil {
		t.Error("a currency not offered was quoted")
	}
	res, err := r.s.Place(ctx, c, OrderInput{PackageID: "PBIG", Email: "eu@example.com", Username: "euro", Domain: "euro.example.com", Password: "a long enough password 1", Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	var amount, recurring int64
	var cur string
	if err := r.db.R.QueryRow(`SELECT amount_minor, recurring_minor, currency FROM orders WHERE id = ?`, res.ID).Scan(&amount, &recurring, &cur); err != nil || amount != 463 || recurring != 463 || cur != "eur" {
		t.Errorf("the order: %d %d %q %v", amount, recurring, cur, err)
	}

	ecb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<?xml version="1.0"?><gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref">
<Cube><Cube time="2026-12-28"><Cube currency="USD" rate="1.25"/><Cube currency="GBP" rate="0.85"/></Cube></Cube></gesmes:Envelope>`))
	}))
	defer ecb.Close()
	r.s.UseRatesAPI(ecb.URL)
	if err := r.s.syncRates(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := r.s.GetSettings(ctx, r.admin)
	if err != nil || len(st.Currencies.Rates) != 1 || st.Currencies.Rates[0].RateMicro != 800_000 || st.Currencies.SyncedAt == nil {
		t.Errorf("synced rates: %+v %v", st.Currencies, err) // 1 USD = 1/1.25 EUR
	}
}

func TestConvertRounds(t *testing.T) {
	for _, c := range []struct{ amount, from, to, want int64 }{
		{500, 1_000_000, 925_000, 463}, {100, 1_000_000, 1_000_000, 100}, {1000, 800_000, 1_000_000, 1250}, {1, 1_000_000, 1_400_000, 1},
	} {
		if got := convert(c.amount, c.from, c.to); got != c.want {
			t.Errorf("convert(%d, %d, %d) = %d, want %d", c.amount, c.from, c.to, got, c.want)
		}
	}
}
