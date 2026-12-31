package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// rdapBootstrap is IANA's list of where each top-level domain answers RDAP queries (public, no key).
const rdapBootstrap = "https://data.iana.org/rdap/dns.json"

// rdap looks a name up in the public RDAP registries: no registrar account is needed to ask whether a domain is taken.
type rdap struct {
	hc       *http.Client
	bootURL  string
	insecure bool // tests: servers on 127.0.0.1 over http

	mu      sync.Mutex
	bases   map[string]string
	fetched time.Time
}

func (r *rdap) base(ctx context.Context, tld string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bases == nil || time.Since(r.fetched) > 24*time.Hour {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.bootURL, nil)
		if err != nil {
			return "", err
		}
		res, err := r.hc.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		var doc struct {
			Services [][][]string `json:"services"`
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&doc); err != nil || res.StatusCode != http.StatusOK {
			return "", errors.New("rdap bootstrap unavailable")
		}
		m := map[string]string{}
		for _, svc := range doc.Services {
			if len(svc) != 2 {
				continue
			}
			for _, t := range svc[0] {
				for _, b := range svc[1] {
					if r.okBase(b) {
						m[strings.ToLower(t)] = strings.TrimRight(b, "/") + "/"
						break
					}
				}
			}
		}
		r.bases, r.fetched = m, time.Now()
	}
	b, ok := r.bases[tld]
	if !ok {
		return "", errors.New("no RDAP service for ." + tld)
	}
	return b, nil
}

// okBase accepts https servers named by a host, never an address or a name that is local (the list comes from IANA, but it is still data).
func (r *rdap) okBase(b string) bool {
	u, err := url.Parse(b)
	if err != nil || u.Host == "" {
		return false
	}
	if r.insecure {
		return true
	}
	h := u.Hostname()
	return u.Scheme == "https" && net.ParseIP(h) == nil && strings.Contains(h, ".") && !strings.HasSuffix(h, ".local") && !strings.HasSuffix(h, ".internal")
}

// available reports true when the registry has no such domain (404), false when it has, nil when it cannot tell.
func (r *rdap) available(ctx context.Context, domain string) *bool {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tld := domain[strings.LastIndex(domain, ".")+1:]
	base, err := r.base(ctx, tld)
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"domain/"+url.PathEscape(domain), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/rdap+json")
	res, err := r.hc.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	var v bool
	switch res.StatusCode {
	case http.StatusNotFound:
		v = true
	case http.StatusOK:
		v = false
	default:
		return nil
	}
	return &v
}

// DomainPrice is what one TLD costs for a year.
type DomainPrice struct {
	TLD        string `json:"tld"`
	PriceMinor int64  `json:"price_minor"`
	Currency   string `json:"currency"`
	Enabled    bool   `json:"enabled"`
}

// DomainPrices lists the prices, for the admin.
func (s *Service) DomainPrices(ctx context.Context, p *auth.Principal) ([]DomainPrice, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	return s.domainPrices(ctx, false)
}

// DomainsForSale are the endings on sale with their prices, for the public home page.
func (s *Service) DomainsForSale(ctx context.Context) ([]DomainPrice, error) {
	return s.domainPrices(ctx, true)
}

func (s *Service) domainPrices(ctx context.Context, onSale bool) ([]DomainPrice, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT tld, price_minor, currency, enabled FROM domain_prices WHERE enabled = 1 OR NOT ? ORDER BY tld`, onSale)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainPrice{}
	for rows.Next() {
		var d DomainPrice
		if err := rows.Scan(&d.TLD, &d.PriceMinor, &d.Currency, &d.Enabled); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDomainPrice adds or changes the price of a TLD; the TLD must be a real public suffix.
func (s *Service) SetDomainPrice(ctx context.Context, c auth.Client, p *auth.Principal, in DomainPrice) (DomainPrice, error) {
	if err := admin(p); err != nil {
		return in, err
	}
	in.TLD = strings.ToLower(strings.Trim(strings.TrimSpace(in.TLD), "."))
	in.Currency = strings.ToLower(strings.TrimSpace(in.Currency))
	if ps, icann := publicsuffix.PublicSuffix(in.TLD); ps != in.TLD || !icann || in.TLD == "" || strings.ContainsAny(in.TLD, " /") {
		return in, bad("tld", "a public suffix such as com or co.uk")
	}
	if in.PriceMinor < 0 || in.PriceMinor > 100_000_000 {
		return in, bad("price_minor", "price must be between 0 and 1000000.00")
	}
	if !validCurrency(in.Currency) {
		return in, bad("currency", "a three-letter code with cents, such as usd or eur (currencies without cents, such as jpy, are not sold yet)")
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO domain_prices (tld, price_minor, currency, enabled) VALUES (?, ?, ?, ?)
			ON CONFLICT(tld) DO UPDATE SET price_minor = excluded.price_minor, currency = excluded.currency, enabled = excluded.enabled`, in.TLD, in.PriceMinor, in.Currency, in.Enabled); err != nil {
			return err
		}
		e := event(c, p, "store.domain_price", in.TLD, map[string]any{"price_minor": in.PriceMinor, "currency": in.Currency, "enabled": in.Enabled})
		e.TargetType = "tld"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return in, err
}

// DeleteDomainPrice stops selling a TLD.
func (s *Service) DeleteDomainPrice(ctx context.Context, c auth.Client, p *auth.Principal, tld string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM domain_prices WHERE tld = ?`, strings.ToLower(tld))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		e := event(c, p, "store.domain_price_delete", tld, nil)
		e.TargetType = "tld"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// DomainResult answers a search.
type DomainResult struct {
	Domain    string `json:"domain"`
	TLD       string `json:"tld"`
	Available *bool  `json:"available"` // null: the registry could not be asked
	Orderable bool   `json:"orderable"` // sold here, and free
	// Transferable: sold here and registered elsewhere, so it can be moved here (ADR-0211).
	Transferable bool   `json:"transferable"`
	PriceMinor   int64  `json:"price_minor"`
	Currency     string `json:"currency"`
}

// registrable checks that name is a domain someone can register (a name directly under a public suffix) and returns it and its suffix.
func registrable(name string) (domain, tld string, err error) {
	domain, err = validate.Domain(name)
	if err != nil {
		return "", "", validate.WithField(err, "domain")
	}
	root, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil || root != domain {
		return "", "", bad("domain", "a name directly under its ending, like example.com")
	}
	tld, _ = publicsuffix.PublicSuffix(domain)
	return domain, tld, nil
}

func (s *Service) domainPrice(ctx context.Context, tld string) (DomainPrice, bool, error) {
	var d DomainPrice
	err := s.db.R.QueryRowContext(ctx, `SELECT tld, price_minor, currency, enabled FROM domain_prices WHERE tld = ? AND enabled = 1`, tld).Scan(&d.TLD, &d.PriceMinor, &d.Currency, &d.Enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

// SearchDomain tells a visitor whether a name is free and what it costs here.
func (s *Service) SearchDomain(ctx context.Context, c auth.Client, name string) (DomainResult, error) {
	if err := s.limit(c); err != nil {
		return DomainResult{}, err
	}
	domain, tld, err := registrable(name)
	if err != nil {
		return DomainResult{}, err
	}
	out := DomainResult{Domain: domain, TLD: tld}
	pr, ok, err := s.domainPrice(ctx, tld)
	if err != nil {
		return out, err
	}
	out.Available = s.rdap.available(ctx, domain)
	if ok {
		out.PriceMinor, out.Currency = pr.PriceMinor, pr.Currency
		out.Orderable = out.Available != nil && *out.Available
		out.Transferable = out.Available != nil && !*out.Available
	}
	return out, nil
}

// DomainOrderInput is a visitor buying a domain for some years.
type DomainOrderInput struct {
	Domain string   `json:"domain"`
	Email  string   `json:"email"`
	Years  int      `json:"years"`
	Buyer  *Profile `json:"buyer"` // the domain holder; required, with an address and phone, when a registrar is set
	Ref    string   `json:"ref,omitempty"`
	// Transfer moves a domain registered elsewhere here, for a year at the domain's price; AuthCode is the code its registrar gives the holder.
	Transfer bool   `json:"transfer,omitempty"`
	AuthCode string `json:"auth_code,omitempty"`
}

const transferAD = "billing.transfer_code"

// PlaceDomain records the order and opens the Stripe page. After the payment the registrar that is set registers the domain (ADR-0177); with
// none, it is registered by hand (ADR-0141) and the order stays "paid" until the admin marks it registered.
func (s *Service) PlaceDomain(ctx context.Context, c auth.Client, in DomainOrderInput) (OrderResult, error) {
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	email, err := validate.Email(in.Email)
	if err != nil {
		return OrderResult{}, validate.WithField(err, "email")
	}
	var buyer Profile
	if in.Buyer != nil {
		if buyer, err = cleanProfile(*in.Buyer); err != nil {
			return OrderResult{}, err
		}
	}
	d, err := s.checkDomainBuy(ctx, in.Domain, in.Transfer, in.AuthCode, in.Years, buyer)
	if err != nil {
		return OrderResult{}, err
	}
	domain, pr, sealedCode := d.Domain, d.Price, d.Sealed
	in.Years = d.Years
	key, _, site, err := s.secrets(ctx)
	if err != nil {
		return OrderResult{}, err
	}
	stripe := key != "" && site != ""
	if pr.PriceMinor > 0 && !stripe && !s.otherWays(ctx, pr.PriceMinor*int64(in.Years), pr.Currency) {
		return OrderResult{}, apperr.NewConflict("payments_off", "no way to pay is set up yet")
	}
	var open int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = ? AND created_at > ?`, AwaitingPayment, store.FormatTime(s.now().Add(-time.Hour))).Scan(&open); err != nil {
		return OrderResult{}, err
	}
	if open >= maxOpenOrders {
		return OrderResult{}, apperr.NewConflict("busy", "too many orders are open right now; try again later")
	}
	amount := pr.PriceMinor * int64(in.Years)
	id := ids.New()
	name := "Domain " + domain
	if in.Transfer {
		name = "Domain transfer " + domain
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, years, buyer, affiliate, transfer, transfer_code)
			VALUES (?, '', ?, ?, '', ?, ?, ?, ?, ?, 'once', 'domain', ?, ?, ?, ?, ?)`, id, name, email, domain, amount, pr.Currency, AwaitingPayment, store.FormatTime(s.now()), in.Years, profileJSON(buyer.onInvoice()), referrer(ctx, tx, in.Ref), in.Transfer, sealedCode); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, "store.domain_order", id, map[string]any{"domain": domain, "years": in.Years, "amount_minor": amount, "transfer": in.Transfer}))
	})
	if err != nil {
		return OrderResult{}, err
	}
	if amount == 0 {
		if err := s.markPaid(ctx, c, system, id, "", "", 0, "", "free"); err != nil {
			return OrderResult{}, err
		}
		return OrderResult{ID: id, Status: Paid}, nil
	}
	if !stripe {
		return OrderResult{ID: id, Status: AwaitingPayment}, nil
	}
	addr, err := s.openCheckout(ctx, key, site, id, email, name+", "+yearsText(in.Years), pr.Currency, amount)
	if err != nil {
		return OrderResult{}, err
	}
	return OrderResult{ID: id, Status: AwaitingPayment, CheckoutURL: addr}, nil
}

// domainBuy is a domain checked for buying or transferring: free (or registered elsewhere for a transfer), sold here, not being bought.
type domainBuy struct {
	Domain string
	Price  DomainPrice
	Years  int
	Sealed []byte // the transfer code, sealed
}

// Amount is what the domain costs for its years.
func (d domainBuy) Amount() int64 { return d.Price.PriceMinor * int64(d.Years) }

// checkDomainBuy runs the checks of a domain order, alone or with hosting (ADR-0229).
func (s *Service) checkDomainBuy(ctx context.Context, name string, transfer bool, authCode string, years int, buyer Profile) (domainBuy, error) {
	if years == 0 {
		years = 1
	}
	if years < 1 || years > 10 {
		return domainBuy{}, bad("years", "1 to 10 years")
	}
	var sealedCode []byte
	if transfer {
		years = 1 // a transfer adds one year to the domain, at most registries
		code := strings.TrimSpace(authCode)
		if code == "" || len(code) > 64 || strings.ContainsFunc(code, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
			return domainBuy{}, bad("auth_code", "the transfer (EPP) code the domain's current registrar gives you")
		}
		sealedCode = s.box.Seal([]byte(code), []byte(transferAD))
	}
	reg, _, err := s.registrarFor(ctx, name)
	if err != nil {
		return domainBuy{}, err
	}
	if reg != nil {
		if err := checkRegistrant(buyer); err != nil {
			return domainBuy{}, err
		}
		if l, ok := reg.(interface{ maxYears() int }); ok && years > l.maxYears() {
			return domainBuy{}, bad("years", "this domain can only be bought for "+yearsText(l.maxYears())+" at a time")
		}
	}
	domain, tld, err := registrable(name)
	if err != nil {
		return domainBuy{}, err
	}
	pr, ok, err := s.domainPrice(ctx, tld)
	if err != nil {
		return domainBuy{}, err
	}
	if !ok {
		return domainBuy{}, bad("domain", "."+tld+" is not sold here")
	}
	if a := s.rdap.available(ctx, domain); transfer && (a == nil || *a) {
		return domainBuy{}, apperr.NewConflict("domain_not_registered", "this domain is not registered anywhere, or that could not be checked right now: buy it instead")
	} else if !transfer && (a == nil || !*a) {
		return domainBuy{}, apperr.NewConflict("domain_unavailable", "this domain is taken, or its availability could not be checked right now")
	}
	// One open order per domain: a second buyer of the same name waits for the first to pay or for the hour to pass.
	var dup int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE kind = 'domain' AND domain = ? AND (status = 'paid' OR status = 'active' OR (status = ? AND created_at > ?))`,
		domain, AwaitingPayment, store.FormatTime(s.now().Add(-time.Hour))).Scan(&dup); err != nil {
		return domainBuy{}, err
	}
	if dup > 0 {
		return domainBuy{}, apperr.NewConflict("domain_unavailable", "someone is already buying this domain")
	}
	return domainBuy{Domain: domain, Price: pr, Years: years, Sealed: sealedCode}, nil
}

func yearsText(n int) string {
	if n == 1 {
		return "1 year"
	}
	return strconv.Itoa(n) + " years"
}

// MarkRegistered is the admin saying the domain was registered, or renewed, at the registrar by hand: the order turns active, the domain's
// paid time is extended and the customer is written to.
func (s *Service) MarkRegistered(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.domainDone(ctx, c, p, id, "")
}

// domainPaid registers or renews a paid domain at the registrar; with none, it waits for the admin.
func (s *Service) domainPaid(ctx context.Context, orderID, kind, domain, email string, r jobs.Reporter) (any, error) {
	reg, name, err := s.registrarFor(ctx, domain)
	if err != nil {
		return nil, err
	}
	var transfer bool
	var code []byte
	if err := s.db.R.QueryRowContext(ctx, `SELECT transfer, transfer_code FROM orders WHERE id = ?`, orderID).Scan(&transfer, &code); err != nil {
		return nil, err
	}
	if transfer {
		return s.transferPaid(ctx, reg, name, orderID, domain, email, code, r)
	}
	if reg == nil {
		if kind == "domain" {
			s.notify(ctx, email, "domain_paid", kv("domain", domain), "Payment received for "+domain, "We received your payment for the domain "+domain+" and are registering it. You will get another email when it is done.\n")
		} else {
			s.notify(ctx, email, "domain_renewal_paid", kv("domain", domain), "Payment received for "+domain, "We received your payment for renewing the domain "+domain+". You will get another email when it is done.\n")
		}
		return "waiting for the registration", nil
	}
	var years int
	var raw string
	if err := s.db.R.QueryRowContext(ctx, `SELECT years, buyer FROM orders WHERE id = ?`, orderID).Scan(&years, &raw); err != nil {
		return nil, err
	}
	if kind == "domain" {
		var buyer Profile
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &buyer); err != nil {
				return nil, jobs.Permanent(err)
			}
		}
		r.Logf("registering %s for %d years at %s", domain, years, name)
		var ns []string // none are set when only some TLDs have a registrar
		if st, err := s.stored(ctx); err == nil && st.Registrar != nil {
			ns = st.Registrar.Nameservers
		}
		err = reg.Register(ctx, domain, years, buyer, email, ns)
	} else {
		r.Logf("renewing %s for %d years at %s", domain, years, name)
		err = reg.Renew(ctx, domain, years)
	}
	if err != nil {
		// Not retried: the registrar may have done it after all. The admin checks there and marks it done by hand.
		return nil, jobs.Permanent(s.attentionErr(ctx, orderID, "the registrar: "+err.Error()))
	}
	return nil, s.domainDone(ctx, auth.Client{RequestID: "registrar"}, system, orderID, name)
}

// domainDone records a registered or renewed domain: the order turns active and the domain's paid time is extended by the order's years.
func (s *Service) domainDone(ctx context.Context, c auth.Client, p *auth.Principal, id, registrar string) error {
	var kind, domain, email, account, buyer string
	var years int
	var transfer, sent bool
	err := s.db.R.QueryRowContext(ctx, `SELECT kind, domain, email, account_id, buyer, years, transfer, transfer_code IS NULL FROM orders WHERE id = ? AND kind IN ('domain', 'domain_renewal')`, id).
		Scan(&kind, &domain, &email, &account, &buyer, &years, &transfer, &sent)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	if transfer && sent && registrar == "" { // sent to the registrar, which finished it: the domain is there now
		if _, registrar, err = s.registrarFor(ctx, domain); err != nil {
			return err
		}
	}
	now := s.now()
	var until time.Time
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '' WHERE id = ? AND status IN (?, ?)`, Active, id, Paid, NeedsAttention)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("not_paid", "only a paid, not yet registered domain order can be marked registered")
		}
		action := "store.domain_registered"
		if kind == "domain" {
			until = now.AddDate(years, 0, 0)
			if transfer { // the domain keeps its time left and gains the year; the registry knows the new end
				if end, ok := s.rdap.expiry(ctx, domain); ok && end.After(now) {
					until = end
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO domain_registrations (domain, email, account_id, buyer, registrar, status, registered_at, expires_at) VALUES (?, ?, ?, ?, ?, 'active', ?, ?)
				ON CONFLICT (domain) DO UPDATE SET email = excluded.email, account_id = excluded.account_id, buyer = excluded.buyer, registrar = excluded.registrar,
				status = 'active', registered_at = excluded.registered_at, expires_at = excluded.expires_at`,
				domain, email, account, buyer, registrar, store.FormatTime(now), store.FormatTime(until)); err != nil {
				return err
			}
		} else {
			action = "store.domain_renewed"
			var exp string
			if err := tx.QueryRowContext(ctx, `SELECT expires_at FROM domain_registrations WHERE domain = ?`, domain).Scan(&exp); err != nil {
				return err
			}
			from, err := store.ParseTime(exp)
			if err != nil {
				return err
			}
			until = from.AddDate(years, 0, 0) // a renewal adds to the old end, even when it is paid late
			if _, err := tx.ExecContext(ctx, `UPDATE domain_registrations SET status = 'active', expires_at = ? WHERE domain = ?`, store.FormatTime(until), domain); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, id, map[string]any{"domain": domain, "registrar": registrar, "until": store.FormatTime(until)}))
	})
	if err != nil {
		return err
	}
	if transfer {
		s.notify(ctx, email, "domain_transferred", kv("domain", domain, "until", until.Format("2 January 2006")), "Your domain "+domain+" was transferred", "Your domain "+domain+" was transferred to us and is paid until "+until.Format("2 January 2006")+".\n")
	} else if kind == "domain" {
		s.notify(ctx, email, "domain_registered", kv("domain", domain, "until", until.Format("2 January 2006")), "Your domain "+domain+" is registered", "Your domain "+domain+" is registered until "+until.Format("2 January 2006")+".\n\nPoint its name servers where this host tells you, or ask us to set it up.\n")
	} else {
		s.notify(ctx, email, "domain_renewed", kv("domain", domain, "until", until.Format("2 January 2006")), "Your domain "+domain+" is renewed", "Your domain "+domain+" is renewed until "+until.Format("2 January 2006")+".\n")
	}
	return nil
}

// domainNoticeDays: a domain's renewal invoice is raised this long before it expires, whatever the hosting invoices' setting, so a late
// payment never loses the name.
const domainNoticeDays = 30

// domainRenewals marks domains past their end as expired and raises the renewal invoice of each domain that ends within domainNoticeDays,
// once per period (the invoice is due the day the domain ends).
func (s *Service) domainRenewals(ctx context.Context, r jobs.Reporter) (int, error) {
	if err := s.domainSync(ctx, r); err != nil { // the registrar's end dates first, so a domain renewed elsewhere is not invoiced
		return 0, err
	}
	now := s.now()
	if _, err := s.db.W.ExecContext(ctx, `UPDATE domain_registrations SET status = 'expired' WHERE status = 'active' AND expires_at < ?`, store.FormatTime(now)); err != nil {
		return 0, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT domain, email, account_id, buyer, expires_at FROM domain_registrations d WHERE status = 'active' AND expires_at < ?
		AND NOT EXISTS (SELECT 1 FROM orders o WHERE o.kind = 'domain_renewal' AND o.domain = d.domain AND (o.due_at = d.expires_at OR o.status IN (?, ?, ?)))`,
		store.FormatTime(now.AddDate(0, 0, domainNoticeDays)), AwaitingPayment, Paid, NeedsAttention)
	if err != nil {
		return 0, err
	}
	type due struct{ domain, email, account, buyer, expires string }
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.domain, &d.email, &d.account, &d.buyer, &d.expires); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, d := range list {
		_, tld, err := registrable(d.domain)
		if err != nil {
			r.Logf("domain %s: %v", d.domain, err)
			continue
		}
		pr, ok, err := s.domainPrice(ctx, tld)
		if err != nil {
			return n, err
		}
		if !ok {
			r.Logf("domain %s: .%s has no price, so no renewal invoice was raised", d.domain, tld)
			continue
		}
		var buyer Profile
		if d.buyer != "" {
			_ = json.Unmarshal([]byte(d.buyer), &buyer)
		}
		ch, err := s.chargeFor(ctx, pr.PriceMinor, 0, buyer)
		if err != nil {
			return n, err
		}
		lines, _ := json.Marshal([]Line{{Description: "Domain renewal: " + d.domain + ", 1 year", AmountMinor: pr.PriceMinor}})
		id := ids.New()
		var left int64
		err = s.db.Tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, account_id, buyer, due_at, lines, years)
				VALUES (?, '', ?, ?, '', ?, ?, ?, ?, ?, 'once', 'domain_renewal', ?, ?, ?, ?, 1)`, id, "Domain "+d.domain, d.email, d.domain, ch.TotalMinor, pr.Currency, AwaitingPayment,
				store.FormatTime(now), d.account, d.buyer, d.expires, string(lines)); err != nil {
				return err
			}
			if err := setCharge(ctx, tx, id, ch); err != nil {
				return err
			}
			if left, err = s.applyCredit(ctx, tx, id); err != nil {
				return err
			}
			return s.audit.RecordTx(ctx, tx, event(auth.Client{RequestID: "invoices"}, system, "store.domain_renewal_invoice", id, map[string]any{"domain": d.domain}))
		})
		if err != nil {
			return n, err
		}
		n++
		if left == 0 {
			if err := s.markPaid(ctx, auth.Client{RequestID: "invoices"}, system, id, "", "", 0, "", "credit"); err != nil {
				return n, err
			}
			continue
		}
		until, _ := store.ParseTime(d.expires)
		s.notify(ctx, d.email, "domain_invoice", kv("invoice_id", id, "domain", d.domain, "until", until.Format("2 January 2006"), "amount", money(left, pr.Currency), "pay_url", s.payURL(ctx, id)), "New invoice: renewal of "+d.domain, "Your domain "+d.domain+" ends on "+until.Format("2 January 2006")+". Renewing it for a year costs "+money(left, pr.Currency)+
			".\n\nView and pay the invoice at "+s.payURL(ctx, id)+"\n\nIf it is not paid by then, the domain may be lost.\n")
	}
	return n, nil
}

// DomainRegistration is a domain sold here.
type DomainRegistration struct {
	Domain       string    `json:"domain"`
	Email        string    `json:"email"`
	AccountID    string    `json:"account_id"`
	Registrar    string    `json:"registrar"` // "" when registered by hand
	Status       string    `json:"status"`    // active or expired
	RegisteredAt time.Time `json:"registered_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	// ADR-0223: as the registrar last said, checked daily; SyncError when it could not be asked.
	RegStatus string     `json:"reg_status"`
	Locked    bool       `json:"locked"`
	Privacy   bool       `json:"privacy"`
	SyncedAt  *time.Time `json:"synced_at,omitempty"`
	SyncError string     `json:"sync_error,omitempty"`
}

const registrationCols = `domain, email, account_id, registrar, status, registered_at, expires_at, reg_status, locked, privacy, COALESCE(synced_at, ''), sync_error`

func scanRegistrations(rows *sql.Rows) ([]DomainRegistration, error) {
	defer rows.Close()
	out := []DomainRegistration{}
	for rows.Next() {
		var d DomainRegistration
		var reg, exp, synced string
		if err := rows.Scan(&d.Domain, &d.Email, &d.AccountID, &d.Registrar, &d.Status, &reg, &exp, &d.RegStatus, &d.Locked, &d.Privacy, &synced, &d.SyncError); err != nil {
			return nil, err
		}
		d.RegisteredAt, _ = store.ParseTime(reg)
		d.ExpiresAt, _ = store.ParseTime(exp)
		if t, err := store.ParseTime(synced); err == nil {
			d.SyncedAt = &t
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DomainRegistrations lists the domains sold here, those ending soonest first, for the admin.
func (s *Service) DomainRegistrations(ctx context.Context, p *auth.Principal) ([]DomainRegistration, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+registrationCols+` FROM domain_registrations ORDER BY expires_at, domain`)
	if err != nil {
		return nil, err
	}
	return scanRegistrations(rows)
}

// domainAmountIn is a domain's price for its years in an order's currency, converted at the store's rates when it differs (ADR-0228).
func (s *Service) domainAmountIn(ctx context.Context, pr DomainPrice, years int, cur string) (int64, error) {
	amount := pr.PriceMinor * int64(years)
	if pr.Currency == cur {
		return amount, nil
	}
	st, err := s.stored(withSeller(ctx, ""))
	if err != nil {
		return 0, err
	}
	from, ok1 := st.Currencies.rateOf(pr.Currency)
	to, ok2 := st.Currencies.rateOf(cur)
	if !ok1 || !ok2 {
		return 0, bad("domain_action", "domains are sold in "+strings.ToUpper(pr.Currency)+": order the hosting in it, or the domain on its own")
	}
	return convert(amount, from, to), nil
}

// bundledDomain is the line a domain bought with hosting adds to the hosting order (ADR-0229).
func (s *Service) bundledDomain(ctx context.Context, action, domain, authCode string, years, trial int, cur string, buyer Profile) (*domainBuy, Line, error) {
	if action != "register" && action != "transfer" {
		return nil, Line{}, bad("domain_action", "register or transfer")
	}
	if trial > 0 {
		return nil, Line{}, bad("domain_action", "a free trial comes without a domain: order the domain on its own")
	}
	d, err := s.checkDomainBuy(ctx, domain, action == "transfer", authCode, years, buyer)
	if err != nil {
		return nil, Line{}, err
	}
	amount, err := s.domainAmountIn(ctx, d.Price, d.Years, cur)
	if err != nil {
		return nil, Line{}, err
	}
	desc := "Domain registration " + d.Domain + ", " + yearsText(d.Years)
	if action == "transfer" {
		desc = "Domain transfer " + d.Domain + ", 1 year"
	}
	return &d, Line{Description: desc, AmountMinor: amount}, nil
}

// payBundled marks the domain orders paid with a hosting order and queues their registration, in the hosting order's transaction.
func (s *Service) payBundled(ctx context.Context, tx *sql.Tx, parentID, method, now string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM orders WHERE parent_id = ? AND status = ?`, parentID, AwaitingPayment)
	if err != nil {
		return err
	}
	var kids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		kids = append(kids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range kids {
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, paid_at = ?, method = ? WHERE id = ?`, Paid, now, method, id); err != nil {
			return err
		}
		if _, err := s.jobs.EnqueueTx(ctx, tx, JobProvision, map[string]string{"order_id": id},
			jobs.EnqueueOptions{LockKey: "order:" + id, Unique: true, MaxAttempts: 3, CreatedBy: "system"}); err != nil {
			return err
		}
	}
	return nil
}
