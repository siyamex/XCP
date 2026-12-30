package billing

import (
	"context"
	"database/sql"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/store"
)

// Currencies are the other currencies a customer may order in, with how many of each one unit of the base buys (ADR-0228).
type Currencies struct {
	Base     string         `json:"base"`  // the currency the prices are set in, such as usd
	Rates    []CurrencyRate `json:"rates"` // up to 20
	Sync     bool           `json:"sync"`  // rates follow the European Central Bank's daily reference rates
	SyncedAt *time.Time     `json:"synced_at,omitempty"`
}

// CurrencyRate is one currency: RateMicro is millionths of it per unit of the base (1.08 is 1080000).
type CurrencyRate struct {
	Code      string `json:"code"`
	RateMicro int64  `json:"rate_micro"`
}

const (
	maxCurrencies = 20
	maxRateMicro  = 1_000_000_000_000 // a million units per unit of the base
	ecbRates      = "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml"
)

func cleanCurrencies(in Currencies, old *Currencies) (*Currencies, error) {
	out := Currencies{Base: strings.ToLower(strings.TrimSpace(in.Base)), Sync: in.Sync, Rates: []CurrencyRate{}}
	if old != nil {
		out.SyncedAt = old.SyncedAt
	}
	if len(in.Rates) == 0 {
		return nil, nil // one currency: nothing to choose
	}
	if !validCurrency(out.Base) {
		return nil, bad("currencies.base", "a three-letter code with cents, such as usd")
	}
	if len(in.Rates) > maxCurrencies {
		return nil, bad("currencies.rates", fmt.Sprintf("at most %d currencies", maxCurrencies))
	}
	seen := map[string]bool{out.Base: true}
	for i, r := range in.Rates {
		code := strings.ToLower(strings.TrimSpace(r.Code))
		f := fmt.Sprintf("currencies.rates[%d]", i)
		if !validCurrency(code) || seen[code] {
			return nil, bad(f+".code", "a three-letter code with cents, other than the base and not twice")
		}
		if r.RateMicro <= 0 || r.RateMicro > maxRateMicro {
			return nil, bad(f+".rate_micro", "a rate above 0")
		}
		seen[code] = true
		out.Rates = append(out.Rates, CurrencyRate{Code: code, RateMicro: r.RateMicro})
	}
	return &out, nil
}

// rateOf is millionths of a currency per unit of the base; ok is false for one not offered.
func (c *Currencies) rateOf(code string) (int64, bool) {
	if c == nil {
		return 0, false
	}
	if code == c.Base {
		return 1_000_000, true
	}
	for _, r := range c.Rates {
		if r.Code == code {
			return r.RateMicro, true
		}
	}
	return 0, false
}

// convert turns an amount in cents at rate from into cents at rate to, rounded half up.
func convert(amount, from, to int64) int64 {
	n := new(big.Int).Mul(big.NewInt(amount), big.NewInt(to))
	n.Mul(n, big.NewInt(2)).Add(n, big.NewInt(from))
	n.Quo(n, new(big.Int).Mul(big.NewInt(from), big.NewInt(2)))
	return n.Int64()
}

// inCurrency is a plan priced in the currency the customer chose; "" or the plan's own leaves it as it is. Add-ons stay in the base
// currency, so an order in another currency takes none (orderAddons refuses them by currency).
func (s *Service) inCurrency(ctx context.Context, plan Plan, cur string) (Plan, error) {
	cur = strings.ToLower(strings.TrimSpace(cur))
	if cur == "" || cur == plan.Currency {
		return plan, nil
	}
	st, err := s.stored(withSeller(ctx, ""))
	if err != nil {
		return plan, err
	}
	to, ok1 := st.Currencies.rateOf(cur)
	from, ok2 := st.Currencies.rateOf(plan.Currency)
	if sellerOf(ctx) != "" || !ok1 || !ok2 {
		return plan, bad("currency", "this store does not sell in that currency")
	}
	plan.PriceMinor, plan.SetupMinor, plan.OverMinor, plan.Currency = convert(plan.PriceMinor, from, to), convert(plan.SetupMinor, from, to), convert(plan.OverMinor, from, to), cur
	cycles := make([]CyclePrice, len(plan.Cycles))
	for i, c := range plan.Cycles {
		c.PriceMinor = convert(c.PriceMinor, from, to)
		cycles[i] = c
	}
	plan.Cycles = cycles
	return plan, nil
}

// StoreCurrencies are the currencies the public store offers, for its chooser; nil when there is one.
func (s *Service) StoreCurrencies(ctx context.Context) (*Currencies, error) {
	if sellerOf(ctx) != "" {
		return nil, nil
	}
	st, err := s.stored(ctx)
	return st.Currencies, err
}

// syncRates updates the admins' store's rates from the ECB once a day when it is asked to; a rate the ECB does not have stays.
func (s *Service) syncRates(ctx context.Context) error {
	ctx = withSeller(ctx, "")
	st, err := s.stored(ctx)
	if err != nil || st.Currencies == nil || !st.Currencies.Sync {
		return err
	}
	ecb, err := s.fetchECB(ctx)
	if err != nil {
		return err
	}
	ecb["eur"] = 1
	base, ok := ecb[st.Currencies.Base]
	if !ok {
		return fmt.Errorf("the ECB has no rate for %s", st.Currencies.Base)
	}
	for i, r := range st.Currencies.Rates {
		if v, ok := ecb[r.Code]; ok {
			st.Currencies.Rates[i].RateMicro = int64(math.Round(v / base * 1e6))
		}
	}
	now := s.now().UTC()
	st.Currencies.SyncedAt = &now
	return s.db.Tx(ctx, func(tx *sql.Tx) error { return store.PutSetting(ctx, tx, storeKey(ctx), st) })
}

// fetchECB reads the ECB's reference rates: units of each currency per euro.
func (s *Service) fetchECB(ctx context.Context) (map[string]float64, error) {
	addr := ecbRates
	if s.ratesAPI != "" {
		addr = s.ratesAPI
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ECB rates: %s", resp.Status)
	}
	var doc struct {
		Cubes []struct {
			Currency string  `xml:"currency,attr"`
			Rate     float64 `xml:"rate,attr"`
		} `xml:"Cube>Cube>Cube"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("ECB rates: %w", err)
	}
	out := map[string]float64{}
	for _, c := range doc.Cubes {
		if c.Rate > 0 {
			out[strings.ToLower(c.Currency)] = c.Rate
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("ECB rates: none in the answer")
	}
	return out, nil
}
