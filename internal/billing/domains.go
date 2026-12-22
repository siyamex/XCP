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
	rows, err := s.db.R.QueryContext(ctx, `SELECT tld, price_minor, currency, enabled FROM domain_prices ORDER BY tld`)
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
	Domain     string `json:"domain"`
	TLD        string `json:"tld"`
	Available  *bool  `json:"available"` // null: the registry could not be asked
	Orderable  bool   `json:"orderable"` // sold here, and free
	PriceMinor int64  `json:"price_minor"`
	Currency   string `json:"currency"`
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
	}
	return out, nil
}

// DomainOrderInput is a visitor buying a domain for some years.
type DomainOrderInput struct {
	Domain string `json:"domain"`
	Email  string `json:"email"`
	Years  int    `json:"years"`
}

// PlaceDomain records the order and opens the Stripe page. The domain is registered by hand at the owner's registrar after the payment (see
// ADR-0141): the order stays "paid" until the admin marks it registered.
func (s *Service) PlaceDomain(ctx context.Context, c auth.Client, in DomainOrderInput) (OrderResult, error) {
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	email, err := validate.Email(in.Email)
	if err != nil {
		return OrderResult{}, validate.WithField(err, "email")
	}
	if in.Years == 0 {
		in.Years = 1
	}
	if in.Years < 1 || in.Years > 10 {
		return OrderResult{}, bad("years", "1 to 10 years")
	}
	domain, tld, err := registrable(in.Domain)
	if err != nil {
		return OrderResult{}, err
	}
	pr, ok, err := s.domainPrice(ctx, tld)
	if err != nil {
		return OrderResult{}, err
	}
	if !ok {
		return OrderResult{}, bad("domain", "."+tld+" is not sold here")
	}
	if a := s.rdap.available(ctx, domain); a == nil || !*a {
		return OrderResult{}, apperr.NewConflict("domain_unavailable", "this domain is taken, or its availability could not be checked right now")
	}
	key, _, site, err := s.secrets(ctx)
	if err != nil {
		return OrderResult{}, err
	}
	if pr.PriceMinor > 0 && (key == "" || site == "") {
		return OrderResult{}, apperr.NewConflict("payments_off", "online payment is not set up yet")
	}
	var open int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = ? AND created_at > ?`, AwaitingPayment, store.FormatTime(s.now().Add(-time.Hour))).Scan(&open); err != nil {
		return OrderResult{}, err
	}
	if open >= maxOpenOrders {
		return OrderResult{}, apperr.NewConflict("busy", "too many orders are open right now; try again later")
	}
	// One open order per domain: a second buyer of the same name waits for the first to pay or for the hour to pass.
	var dup int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE kind = 'domain' AND domain = ? AND (status = 'paid' OR status = 'active' OR (status = ? AND created_at > ?))`,
		domain, AwaitingPayment, store.FormatTime(s.now().Add(-time.Hour))).Scan(&dup); err != nil {
		return OrderResult{}, err
	}
	if dup > 0 {
		return OrderResult{}, apperr.NewConflict("domain_unavailable", "someone is already buying this domain")
	}
	amount := pr.PriceMinor * int64(in.Years)
	id := ids.New()
	name := "Domain " + domain
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind)
			VALUES (?, '', ?, ?, '', ?, ?, ?, ?, ?, 'once', 'domain')`, id, name, email, domain, amount, pr.Currency, AwaitingPayment, store.FormatTime(s.now())); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, "store.domain_order", id, map[string]any{"domain": domain, "years": in.Years, "amount_minor": amount}))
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
	addr, err := s.openCheckout(ctx, key, site, id, email, name+", "+yearsText(in.Years), pr.Currency, amount)
	if err != nil {
		return OrderResult{}, err
	}
	return OrderResult{ID: id, Status: AwaitingPayment, CheckoutURL: addr}, nil
}

func yearsText(n int) string {
	if n == 1 {
		return "1 year"
	}
	return strconv.Itoa(n) + " years"
}

// MarkRegistered is the admin saying the domain was registered at the registrar: the order turns active and the customer is written to.
func (s *Service) MarkRegistered(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	var email, domain string
	err := s.db.R.QueryRowContext(ctx, `SELECT email, domain FROM orders WHERE id = ? AND kind = 'domain'`, id).Scan(&email, &domain)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE orders SET status = ? WHERE id = ? AND status = ?`, Active, id, Paid)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("not_paid", "only a paid, not yet registered domain order can be marked registered")
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.domain_registered", id, map[string]any{"domain": domain}))
	})
	if err != nil {
		return err
	}
	s.notify(ctx, email, "Your domain "+domain+" is registered", "Your domain "+domain+" is registered.\n\nPoint its name servers where this host tells you, or ask us to set it up.\n")
	return nil
}
