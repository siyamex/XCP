package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ---- billing cycles (ADR-0170) ----

// cycleMonths is how long each recurring cycle lasts; "once" is not in it.
var cycleMonths = map[string]int{"monthly": 1, "quarterly": 3, "semiannually": 6, "yearly": 12, "biennially": 24, "triennially": 36}

// cycleOrder is the order cycles are shown in.
var cycleOrder = []string{"once", "monthly", "quarterly", "semiannually", "yearly", "biennially", "triennially"}

// cycleWords is how a sentence names a period: "renews every 3 months".
var cycleWords = map[string]string{
	"monthly": "month", "quarterly": "3 months", "semiannually": "6 months", "yearly": "year", "biennially": "2 years", "triennially": "3 years",
}

func validCycle(c string) bool { return c == "once" || cycleMonths[c] > 0 }

// addCycle is t one period later. The day is kept, or is the month's last when the month is shorter: 31 January and a month
// is 28 (or 29) February, not 3 March as time.AddDate would make it.
func addCycle(t time.Time, cycle string) time.Time {
	m := cycleMonths[cycle]
	if m == 0 {
		m = 1
	}
	first := time.Date(t.Year(), t.Month(), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location()).AddDate(0, m, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), last)-1)
}

// CyclePrice is the price of one billing cycle of a package.
type CyclePrice struct {
	Cycle      string `json:"cycle"`
	PriceMinor int64  `json:"price_minor"`
}

// cycles returns the cycles a package is sold on, in display order.
func (s *Service) cycles(ctx context.Context, packageID string) ([]CyclePrice, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT cycle, price_minor FROM store_cycles WHERE package_id = ?`, packageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CyclePrice{}
	for rows.Next() {
		var c CyclePrice
		if err := rows.Scan(&c.Cycle, &c.PriceMinor); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b CyclePrice) int {
		return slices.Index(cycleOrder, a.Cycle) - slices.Index(cycleOrder, b.Cycle)
	})
	return out, rows.Err()
}

// cleanCycles checks the cycles an admin sets: known names, each once, a sane price, and "once" alone.
func cleanCycles(in []CyclePrice) ([]CyclePrice, error) {
	seen := map[string]bool{}
	for _, c := range in {
		switch {
		case !validCycle(c.Cycle):
			return nil, bad("cycles", "a cycle is once, monthly, quarterly, semiannually, yearly, biennially or triennially")
		case seen[c.Cycle]:
			return nil, bad("cycles", "each cycle once")
		case c.PriceMinor < 0 || c.PriceMinor > 100_000_000:
			return nil, bad("cycles", "price must be between 0 and 1000000.00")
		}
		seen[c.Cycle] = true
	}
	if seen["once"] && len(in) > 1 {
		return nil, bad("cycles", "a package paid once has no other cycles")
	}
	if len(in) == 0 {
		return nil, bad("cycles", "at least one cycle")
	}
	return in, nil
}

// noCents are currencies without two decimals (Stripe's zero- and three-decimal lists). The store keeps every amount in cents, so it does
// not sell in them: a price of 500.00 would reach Stripe as 50000 yen.
var noCents = map[string]bool{
	"bif": true, "clp": true, "djf": true, "gnf": true, "jpy": true, "kmf": true, "krw": true, "mga": true, "pyg": true, "rwf": true, "ugx": true,
	"vnd": true, "vuv": true, "xaf": true, "xof": true, "xpf": true, "bhd": true, "jod": true, "kwd": true, "omr": true, "tnd": true,
}

// validCurrency is a lower-case three-letter code with cents.
func validCurrency(c string) bool {
	return len(c) == 3 && strings.Trim(c, "abcdefghijklmnopqrstuvwxyz") == "" && !noCents[c]
}

// priceFor is the price of a cycle of a plan; ok is false when the plan is not sold on that cycle.
func priceFor(p Plan, cycle string) (int64, bool) {
	for _, c := range p.Cycles {
		if c.Cycle == cycle {
			return c.PriceMinor, true
		}
	}
	return 0, false
}

// ---- billing details ----

// Profile is who the customer is, for invoices and tax.
type Profile struct {
	Name     string `json:"name"`
	Company  string `json:"company"`
	Address  string `json:"address"`
	City     string `json:"city"`
	Region   string `json:"region"`
	Postcode string `json:"postcode"`
	Country  string `json:"country"` // ISO 3166-1 alpha-2, upper case
	TaxID    string `json:"tax_id"`  // a VAT or GST number, for businesses
	Phone    string `json:"phone"`
	// ADR-0217: an individual or a company (empty: not said), and up to 5 more addresses that get a copy of the billing emails.
	Type      string `json:"type,omitempty"`
	InvoiceCC string `json:"invoice_cc,omitempty"`
	vatOK     bool   // VIES knows TaxID: only then is a reverse charge given (set by chargeFor, never from input)
}

func cleanProfile(p Profile) (Profile, error) {
	t := strings.TrimSpace
	p = Profile{
		Name: t(p.Name), Company: t(p.Company), Address: t(p.Address), City: t(p.City), Region: t(p.Region), Postcode: t(p.Postcode),
		Country: strings.ToUpper(t(p.Country)), TaxID: strings.ToUpper(strings.ReplaceAll(t(p.TaxID), " ", "")), Phone: t(p.Phone),
		Type: t(p.Type), InvoiceCC: p.InvoiceCC,
	}
	cc, err := cleanCC(p.InvoiceCC)
	if err != nil {
		return p, err
	}
	p.InvoiceCC = cc
	switch {
	case p.Type != "" && p.Type != "individual" && p.Type != "company":
		return p, bad("type", "individual or company")
	case len(p.Name) > 120 || len(p.Company) > 120 || len(p.City) > 80 || len(p.Region) > 80 || len(p.Postcode) > 20 || len(p.Phone) > 40 || len(p.TaxID) > 30:
		return p, bad("profile", "a field is too long")
	case len(p.Address) > 300:
		return p, bad("profile", "the address is up to 300 characters")
	case p.Country != "" && (len(p.Country) != 2 || strings.Trim(p.Country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != ""):
		return p, bad("country", "a two-letter country code such as DE or US")
	case strings.ContainsAny(p.Name+p.Company+p.Address+p.City+p.Region+p.Postcode+p.Phone+p.TaxID, "\x00<>"):
		return p, bad("profile", "the details may not contain < or >")
	}
	return p, nil
}

func profileJSON(p Profile) string {
	if p == (Profile{}) {
		return ""
	}
	b, _ := json.Marshal(p)
	return string(b)
}

// profileOf returns an account's billing details; an account without any gets an empty profile.
func profileOf(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID string,
) (Profile, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT details FROM billing_profiles WHERE account_id = ?`, accountID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, nil
	}
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	return p, json.Unmarshal([]byte(raw), &p)
}

func putProfile(ctx context.Context, tx *sql.Tx, accountID string, p Profile, at time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO billing_profiles (account_id, details, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(account_id) DO UPDATE SET details = excluded.details, updated_at = excluded.updated_at`, accountID, profileJSON(p), store.FormatTime(at))
	return err
}

// MyProfile returns the signed-in customer's billing details.
func (s *Service) MyProfile(ctx context.Context, p *auth.Principal) (Profile, error) {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return Profile{}, apperr.ErrForbidden
	}
	return profileOf(ctx, s.db.R, p.Login.AccountID)
}

// SetMyProfile changes the signed-in customer's billing details; invoices already made keep the details they were made with.
func (s *Service) SetMyProfile(ctx context.Context, c auth.Client, p *auth.Principal, in Profile) (Profile, error) {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return Profile{}, apperr.ErrForbidden
	}
	return s.saveProfile(ctx, c, p, p.Login.AccountID, in)
}

// AccountProfile returns an account's billing details, for the admin.
func (s *Service) AccountProfile(ctx context.Context, p *auth.Principal, accountID string) (Profile, error) {
	if err := admin(p); err != nil {
		return Profile{}, err
	}
	return profileOf(ctx, s.db.R, accountID)
}

// SetAccountProfile is the admin changing an account's billing details.
func (s *Service) SetAccountProfile(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Profile) (Profile, error) {
	if err := admin(p); err != nil {
		return Profile{}, err
	}
	return s.saveProfile(ctx, c, p, accountID, in)
}

func (s *Service) saveProfile(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Profile) (Profile, error) {
	pr, err := cleanProfile(in)
	if err != nil {
		return Profile{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := putProfile(ctx, tx, accountID, pr, s.now()); err != nil {
			return err
		}
		e := event(c, p, "store.profile", accountID, nil)
		e.TargetType = "account"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return pr, err
}

// ---- tax ----

// Tax is how the store charges tax. With no rules, the seller block's single rate applies to everyone, included in the prices (ADR-0131).
type Tax struct {
	Exclusive     bool      `json:"exclusive"`      // prices are before tax: the tax is added on top
	Country       string    `json:"country"`        // the seller's country, for the reverse charge
	Rules         []TaxRule `json:"rules"`          // by the customer's country; "*" for every other one
	ReverseCharge bool      `json:"reverse_charge"` // EU: a business in another EU country with a tax ID pays no tax
}

// TaxRule is the tax of one country, or of one region of it (ADR-0212), with an optional second tax.
type TaxRule struct {
	Country string `json:"country"`          // ISO code, or "*"
	Region  string `json:"region,omitempty"` // a state or province as buyers write it (QC, Ontario); empty: the whole country
	Name    string `json:"name"`             // VAT, GST, Sales tax
	BP      int    `json:"bp"`               // basis points: 2000 = 20%
	// A second tax (PST, QST, a county tax): on the net, or with Compound on the net plus the first tax.
	Name2    string `json:"name2,omitempty"`
	BP2      int    `json:"bp2,omitempty"`
	Compound bool   `json:"compound,omitempty"`
}

func cleanTax(t Tax) (Tax, error) {
	t.Country = strings.ToUpper(strings.TrimSpace(t.Country))
	if t.Country != "" && len(t.Country) != 2 {
		return t, bad("tax", "the seller's country is a two-letter code")
	}
	if len(t.Rules) > 300 {
		return t, bad("tax", "at most 300 rules")
	}
	seen := map[string]bool{}
	for i, r := range t.Rules {
		r.Country, r.Name = strings.ToUpper(strings.TrimSpace(r.Country)), strings.TrimSpace(r.Name)
		r.Region, r.Name2 = strings.TrimSpace(r.Region), strings.TrimSpace(r.Name2)
		key := r.Country + "/" + strings.ToUpper(r.Region)
		switch {
		case r.Country != "*" && len(r.Country) != 2:
			return t, bad("tax", "a rule's country is a two-letter code or *")
		case r.Region != "" && (r.Country == "*" || len(r.Region) > 40):
			return t, bad("tax", "a region is part of one country, up to 40 characters")
		case seen[key]:
			return t, bad("tax", "one rule per country, or per region of a country")
		case r.BP2 < 0 || r.BP2 > 10000:
			return t, bad("tax", "a rate is 0 to 100 percent")
		case r.BP2 > 0 && (r.Name2 == "" || len(r.Name2) > 20):
			return t, bad("tax", "name the second tax (PST, QST, ...), up to 20 characters")
		case r.BP2 == 0 && (r.Name2 != "" || r.Compound):
			return t, bad("tax", "a second tax needs a rate")
		case r.BP < 0 || r.BP > 10000:
			return t, bad("tax", "a rate is 0 to 100 percent")
		case r.Name == "" || len(r.Name) > 20:
			return t, bad("tax", "name each rate (VAT, GST, ...), up to 20 characters")
		}
		seen[key] = true
		t.Rules[i] = r
	}
	if t.ReverseCharge && t.Country == "" {
		return t, bad("tax", "the reverse charge needs the seller's country")
	}
	return t, nil
}

// euCountries are the EU members, for the reverse charge (GR is EL in VAT numbers; both are accepted as the country).
var euCountries = map[string]bool{
	"AT": true, "BE": true, "BG": true, "HR": true, "CY": true, "CZ": true, "DK": true, "EE": true, "FI": true, "FR": true, "DE": true, "GR": true, "EL": true,
	"HU": true, "IE": true, "IT": true, "LV": true, "LT": true, "LU": true, "MT": true, "NL": true, "PL": true, "PT": true, "RO": true, "SK": true, "SI": true,
	"ES": true, "SE": true,
}

// Charge is an amount split into its parts.
type Charge struct {
	PriceMinor    int64  `json:"price_minor"`    // the list price
	DiscountMinor int64  `json:"discount_minor"` // taken off the list price
	NetMinor      int64  `json:"net_minor"`      // before tax
	TaxMinor      int64  `json:"tax_minor"`
	TotalMinor    int64  `json:"total_minor"` // what is paid
	TaxName       string `json:"tax_name"`
	TaxBP         int    `json:"tax_bp"`
	ReverseCharge bool   `json:"reverse_charge"`
	// The second tax, part of TaxMinor (ADR-0212).
	Tax2Name  string `json:"tax2_name,omitempty"`
	Tax2BP    int    `json:"tax2_bp,omitempty"`
	Tax2Minor int64  `json:"tax2_minor,omitempty"`
}

// ruleFor is the rule for a buyer: their region's, else their country's, else "*".
func ruleFor(rules []TaxRule, buyer Profile) *TaxRule {
	var country, other *TaxRule
	for i := range rules {
		r := &rules[i]
		switch {
		case buyer.Country != "" && r.Country == buyer.Country && r.Region != "" && strings.EqualFold(r.Region, strings.TrimSpace(buyer.Region)):
			return r
		case buyer.Country != "" && r.Country == buyer.Country && r.Region == "":
			country = r
		case r.Country == "*":
			other = r
		}
	}
	if country != nil {
		return country
	}
	return other
}

// charge splits a list price (less a discount) for a customer, by the store's tax settings.
func charge(t Tax, sl Seller, price, discount int64, buyer Profile) Charge {
	c := Charge{PriceMinor: price, DiscountMinor: min(discount, price)}
	base := price - c.DiscountMinor
	rules := t.Rules
	exclusive := t.Exclusive
	if len(rules) == 0 && sl.TaxBP > 0 { // the old single rate, included in prices
		rules, exclusive = []TaxRule{{Country: "*", Name: sl.TaxName, BP: sl.TaxBP}}, false
	}
	rule := ruleFor(rules, buyer)
	if rule != nil && reverseChargeCase(t, buyer) && buyer.vatOK {
		c.ReverseCharge, c.TaxName = true, rule.Name
		rule = nil
	}
	switch {
	case rule != nil && rule.BP2 > 0:
		return twoTaxes(c, *rule, base, exclusive)
	case rule == nil || rule.BP == 0:
		c.NetMinor, c.TotalMinor = base, base
		if c.ReverseCharge && !exclusive { // a price that included tax is charged without it
			c.NetMinor = base * 10000 / int64(10000+rulesRate(rules, buyer.Country))
			c.TotalMinor = c.NetMinor
		}
		if rule != nil {
			c.TaxName = rule.Name
		}
	case exclusive:
		c.NetMinor = base
		c.TaxMinor = (base*int64(rule.BP) + 5000) / 10000
		c.TotalMinor = base + c.TaxMinor
		c.TaxName, c.TaxBP = rule.Name, rule.BP
	default:
		bp := int64(rule.BP)
		c.TotalMinor = base
		c.TaxMinor = (base*bp + (10000+bp)/2) / (10000 + bp)
		c.NetMinor = base - c.TaxMinor
		c.TaxName, c.TaxBP = rule.Name, rule.BP
	}
	return c
}

// twoTaxes splits a price under a rule with a second tax. Exclusive: each tax is rounded on its own base. Inclusive: the net is taken out
// of the price with the combined rate, the first tax is rounded on it, and the second is what is left, so the parts add up to the price.
func twoTaxes(c Charge, r TaxRule, base int64, exclusive bool) Charge {
	b1, b2 := int64(r.BP), int64(r.BP2)
	c.TaxName, c.TaxBP, c.Tax2Name, c.Tax2BP = r.Name, r.BP, r.Name2, r.BP2
	if exclusive {
		t1 := (base*b1 + 5000) / 10000
		on := base
		if r.Compound {
			on += t1
		}
		c.Tax2Minor = (on*b2 + 5000) / 10000
		c.NetMinor, c.TaxMinor = base, t1+c.Tax2Minor
		c.TotalMinor = base + c.TaxMinor
		return c
	}
	den := 10000 * (10000 + b1 + b2) // per 10^8 of the net
	if r.Compound {
		den = (10000 + b1) * (10000 + b2)
	}
	c.NetMinor = (base*100_000_000 + den/2) / den
	t1 := (c.NetMinor*b1 + 5000) / 10000
	c.TaxMinor, c.TotalMinor = base-c.NetMinor, base
	c.Tax2Minor = c.TaxMinor - t1
	return c
}

// rulesRate is the rate that would apply to a country, for taking tax out of a price that includes it.
func rulesRate(rules []TaxRule, country string) int {
	bp := 0
	for _, r := range rules {
		if r.Country == country {
			return r.BP
		}
		if r.Country == "*" {
			bp = r.BP
		}
	}
	return bp
}

// chargeFor splits a price with the store's current tax settings.
func (s *Service) chargeFor(ctx context.Context, price, discount int64, buyer Profile) (Charge, error) {
	st, err := s.stored(ctx)
	if err != nil {
		return Charge{}, err
	}
	if reverseChargeCase(st.Tax, buyer) {
		buyer.vatOK = s.vatValid(ctx, buyer.Country, buyer.TaxID)
	}
	return charge(st.Tax, st.Seller, price, discount, buyer), nil
}

// reverseChargeCase is a business in another EU country than the seller's, when the store gives the reverse charge: it does,
// once VIES confirms the tax ID.
func reverseChargeCase(t Tax, buyer Profile) bool {
	return t.ReverseCharge && buyer.TaxID != "" && buyer.Country != t.Country && euCountries[buyer.Country] && euCountries[t.Country]
}
