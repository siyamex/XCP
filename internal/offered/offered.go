// Package offered keeps the provider's own domains below which customers take a free name for their website, such as shop.example.com, and
// says which names are free (ADR-0261).
package offered

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

const (
	settingKey = "offered_domains"
	maxDomains = 20
	lookupWait = 3 * time.Second
)

// reserved names would pass for the provider itself, or are used by mail, DNS and the panel.
var reserved = strings.Fields(`www www1 www2 mail email webmail smtp imap pop pop3 mx mx1 mx2 relay autoconfig autodiscover mta-sts openpgpkey
 ns ns1 ns2 ns3 ns4 dns ftp sftp ssh vpn panel cpanel whm xcp hosting host server admin administrator root system hostmaster postmaster webmaster
 abuse security support help billing pay payment payments account accounts login signin signup register auth sso oauth id my client clients portal
 dashboard api app cdn static assets status store shop blog docs dev test staging demo official secure ssl localhost wpad isatap`)

// Resolver looks names up (*net.Resolver in production).
type Resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// Service keeps the list and checks names.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	dns   Resolver
	lim   *auth.Limiter
	// Addresses are this server's own; Hostname is its name.
	Addresses func(ctx context.Context) []string
	Hostname  func(ctx context.Context) string
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, dns Resolver) *Service {
	return &Service{
		db: db, audit: rec, dns: dns, lim: auth.NewLimiter(60, 10*time.Minute, 5*time.Minute),
		Addresses: func(context.Context) []string { return nil }, Hostname: func(context.Context) string { return "" },
	}
}

// Domains lists the offered domains.
func (s *Service) Domains(ctx context.Context) ([]string, error) {
	l := []string{}
	if err := s.db.GetSetting(ctx, settingKey, &l); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return l, nil
}

// Domain is an offered domain as the admin sees it.
type Domain struct {
	Name string `json:"name"`
	// Ready says that every name below it leads to this server.
	Ready bool     `json:"ready"`
	Leads []string `json:"leads"` // where a name nobody took leads now
}

// Overview is what the admin's page shows.
type Overview struct {
	Items     []Domain `json:"items"`
	Addresses []string `json:"addresses"` // what the * record must hold
}

// Overview checks each domain's DNS.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	l, err := s.Domains(ctx)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Items: []Domain{}, Addresses: s.Addresses(ctx)}
	for _, n := range l {
		at := s.lookup(ctx, anyName(n))
		o.Items = append(o.Items, Domain{Name: n, Ready: s.here(ctx, at), Leads: at})
	}
	return o, nil
}

// Save replaces the list.
func (s *Service) Save(ctx context.Context, c auth.Client, p *auth.Principal, names []string) (Overview, error) {
	if len(names) > maxDomains {
		return Overview{}, bad("at most " + fmt.Sprint(maxDomains) + " domains")
	}
	out := []string{}
	for _, n := range names {
		d, err := validate.Domain(n)
		if err != nil {
			return Overview{}, validate.WithField(err, "domains")
		}
		if h := s.Hostname(ctx); h != "" && (d == h || strings.HasSuffix(d, "."+h)) {
			return Overview{}, bad(d + " is this server's own name")
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	if err := s.db.SetSetting(ctx, settingKey, out); err != nil {
		return Overview{}, err
	}
	if err := s.audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "offered_domains.save", Result: audit.ResultOK, TargetType: "server",
		Details: map[string]any{"domains": out}, ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}); err != nil {
		return Overview{}, err
	}
	return s.Overview(ctx)
}

func bad(msg string) error {
	return &validate.Error{Field: "domains", Code: validate.CodeFormat, Message: msg}
}

// Check says whether name is directly below an offered domain, and if it is, whether it may be taken: an error tells why not.
func (s *Service) Check(ctx context.Context, name string) (bool, error) {
	l, err := s.Domains(ctx)
	if err != nil {
		return false, err
	}
	label, base, _ := strings.Cut(name, ".")
	if !slices.Contains(l, base) {
		return false, nil
	}
	if slices.Contains(reserved, label) || strings.HasPrefix(label, "xn--") || strings.HasPrefix(label, "_") || label == "*" {
		return true, apperr.NewConflict("subdomain_reserved", name+" cannot be used; please choose another name")
	}
	free, err := s.free(ctx, name)
	if err == nil && !free {
		err = apperr.NewConflict("domain_taken", name+" is already used")
	}
	return true, err
}

// Order is Check for an order, where nobody has proved to own anything: names deeper below an offered domain are refused too.
func (s *Service) Order(ctx context.Context, name string) (bool, error) {
	ok, err := s.Check(ctx, name)
	if ok || err != nil {
		return ok, err
	}
	l, err := s.Domains(ctx)
	if slices.ContainsFunc(l, func(b string) bool { return name == b || strings.HasSuffix(name, "."+b) }) {
		return false, apperr.NewConflict("subdomain_reserved", name+" cannot be used; please choose another name")
	}
	return false, err
}

// free says whether nobody uses a name: no website, no reseller's panel, no DNS zone here, and no DNS record of its own that leads elsewhere.
func (s *Service) free(ctx context.Context, name string) (bool, error) {
	var n int
	if err := s.db.R.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM domains WHERE name = ?1) + (SELECT COUNT(*) FROM branding WHERE panel_host = ?1) + (SELECT COUNT(*) FROM dns_zones WHERE name = ?1)`, name).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 || strings.EqualFold(name, s.Hostname(ctx)) {
		return false, nil
	}
	at := s.lookup(ctx, name)
	if len(at) == 0 || s.here(ctx, at) {
		return true, nil
	}
	_, base, _ := strings.Cut(name, ".")
	return slices.Equal(at, s.lookup(ctx, anyName(base))), nil // a proxied * record leads to the proxy
}

func (s *Service) here(ctx context.Context, at []string) bool {
	own := s.Addresses(ctx)
	return len(at) > 0 && slices.ContainsFunc(at, func(a string) bool { return slices.Contains(own, a) })
}

func (s *Service) lookup(ctx context.Context, name string) []string {
	ctx, cancel := context.WithTimeout(ctx, lookupWait)
	defer cancel()
	at, _ := s.dns.LookupHost(ctx, name) // no answer: no record
	out := []string{}
	for _, a := range at {
		if ip := net.ParseIP(a); ip != nil {
			out = append(out, ip.String())
		}
	}
	slices.Sort(out)
	return out
}

func anyName(base string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return "xcp-" + hex.EncodeToString(b) + "." + base
}

// Name is one answer of a search.
type Name struct {
	Domain    string `json:"domain"`
	Available bool   `json:"available"`
}

// Search says for each offered domain whether the wished name is free below it. The wish may be a whole name.
func (s *Service) Search(ctx context.Context, c auth.Client, wish string) ([]Name, error) {
	if ok, wait := s.lim.Allowed(c.IP); !ok {
		return nil, &auth.RateLimitedError{RetryAfter: wait}
	}
	s.lim.Fail(c.IP)
	l, err := s.Domains(ctx)
	if err != nil {
		return nil, err
	}
	wish = strings.ToLower(strings.TrimSpace(wish))
	label, _, _ := strings.Cut(strings.TrimPrefix(wish, "www."), ".")
	if label, err = validate.SubdomainLabel(label); err != nil || label == "*" {
		return nil, &validate.Error{Field: "name", Code: validate.CodeFormat, Message: "letters, digits and hyphens only"}
	}
	out := make([]Name, len(l))
	errs := make(chan error, len(l))
	for i, base := range l {
		go func() {
			out[i].Domain = label + "." + base
			_, err := s.Check(ctx, out[i].Domain)
			out[i].Available = err == nil
			var known *apperr.Conflict
			if errors.As(err, &known) {
				err = nil
			}
			errs <- err
		}()
	}
	for range l {
		if e := <-errs; e != nil {
			err = e
		}
	}
	return out, err
}
