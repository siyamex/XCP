package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Domain transfers and name servers (ADR-0211).

// transferPaid sends a paid transfer to the registrar, or, with none, leaves it to the admin, who reads the code with TransferCode.
// shortcut: the transfer's end is marked by hand (MarkRegistered) when the registrar reports it done; poll the registrar's transfer
// status if transfers become common.
func (s *Service) transferPaid(ctx context.Context, reg Registrar, name, orderID, domain, email string, sealed []byte, r jobs.Reporter) (any, error) {
	if reg == nil {
		s.notify(ctx, email, "domain_transfer_paid", kv("domain", domain), "Payment received for "+domain, "We received your payment for transferring the domain "+domain+" to us and are starting the transfer. You will get another email when it is done.\n")
		return "waiting for the transfer", nil
	}
	if len(sealed) == 0 {
		return nil, jobs.Permanent(s.attentionErr(ctx, orderID, "the transfer code is gone; ask the holder for it and transfer by hand"))
	}
	code, err := s.box.Open(sealed, []byte(transferAD))
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	var years int
	var raw string
	if err := s.db.R.QueryRowContext(ctx, `SELECT years, buyer FROM orders WHERE id = ?`, orderID).Scan(&years, &raw); err != nil {
		return nil, err
	}
	var buyer Profile
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &buyer); err != nil {
			return nil, jobs.Permanent(err)
		}
	}
	r.Logf("transferring %s to %s", domain, name)
	if err := reg.Transfer(ctx, domain, years, string(code), buyer, email); err != nil {
		// Not retried, as with a registration: the admin checks at the registrar. The code is kept for a transfer by hand.
		return nil, jobs.Permanent(s.attentionErr(ctx, orderID, "the registrar: "+err.Error()))
	}
	if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET transfer_code = NULL, detail = ? WHERE id = ?`,
		"transfer requested at "+name+"; mark it registered when the registrar reports it done", orderID); err != nil {
		return nil, err
	}
	s.notify(ctx, email, "domain_transfer_started", kv("domain", domain), "Transfer of "+domain+" started", "We asked for the transfer of "+domain+". Its current registrar may email the holder to approve it. It usually completes within 5 days; you will get another email then.\n")
	return "transfer requested", nil
}

// TransferCode shows an admin the auth code of a transfer to be made by hand; "" once it was sent to the registrar.
func (s *Service) TransferCode(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	var sealed []byte
	err := s.db.R.QueryRowContext(ctx, `SELECT transfer_code FROM orders WHERE id = ? AND transfer = 1 AND seller_id = ''`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	if err != nil || len(sealed) == 0 {
		return "", err
	}
	code, err := s.box.Open(sealed, []byte(transferAD))
	if err != nil {
		return "", err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.transfer_code_viewed", id, nil))
	})
	return string(code), err
}

// expiry is when the registry says a domain ends.
func (r *rdap) expiry(ctx context.Context, domain string) (time.Time, bool) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	base, err := r.base(ctx, domain[strings.LastIndex(domain, ".")+1:])
	if err != nil {
		return time.Time{}, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"domain/"+url.PathEscape(domain), nil)
	if err != nil {
		return time.Time{}, false
	}
	req.Header.Set("Accept", "application/rdap+json")
	res, err := r.hc.Do(req)
	if err != nil {
		return time.Time{}, false
	}
	defer res.Body.Close()
	var v struct {
		Events []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v) != nil {
		return time.Time{}, false
	}
	for _, e := range v.Events {
		if e.Action == "expiration" {
			t, err := time.Parse(time.RFC3339, e.Date)
			return t.UTC(), err == nil
		}
	}
	return time.Time{}, false
}

// managedDomain is a domain sold here that p may manage, and the registrar it is at: any for an admin; for a customer, one bought for
// their account or with their confirmed email address. Anything else is not found.
func (s *Service) managedDomain(ctx context.Context, p *auth.Principal, domain string) (Registrar, error) {
	if p == nil || p.Login == nil {
		return nil, apperr.ErrForbidden
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	var at, account, email string
	err := s.db.R.QueryRowContext(ctx, `SELECT registrar, account_id, email FROM domain_registrations WHERE domain = ?`, domain).Scan(&at, &account, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if admin(p) != nil {
		ok, err := s.owns(ctx, p, account, email)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, store.ErrNotFound
		}
	}
	reg, name, err := s.registrar(ctx)
	if err != nil {
		return nil, err
	}
	if reg == nil || at == "" || at != name {
		return nil, apperr.NewConflict("by_hand", "this domain's name servers are changed by hand here: ask us to change them")
	}
	return reg, nil
}

// owns reports whether a customer owns a registration: bought for their account, or with their email address once they confirmed it.
func (s *Service) owns(ctx context.Context, p *auth.Principal, account, email string) (bool, error) {
	if p.Login.Role != store.RoleUser {
		return false, nil
	}
	if account != "" && account == p.Login.AccountID {
		return true, nil
	}
	var n int
	err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM logins WHERE id = ? AND email_verified_at IS NOT NULL AND email <> '' AND lower(email) = lower(?)`, p.Login.ID, email).Scan(&n)
	return n > 0, err
}

// DomainNameservers asks the registrar for a domain's name servers.
func (s *Service) DomainNameservers(ctx context.Context, p *auth.Principal, domain string) ([]string, error) {
	reg, err := s.managedDomain(ctx, p, domain)
	if err != nil {
		return nil, err
	}
	ns, err := reg.Nameservers(ctx, strings.ToLower(strings.TrimSpace(domain)))
	if err != nil {
		return nil, apperr.NewConflict("registrar_failed", err.Error())
	}
	if ns == nil {
		ns = []string{}
	}
	return ns, nil
}

// SetDomainNameservers points a domain at other name servers, at the registrar.
func (s *Service) SetDomainNameservers(ctx context.Context, c auth.Client, p *auth.Principal, domain string, in []string) ([]string, error) {
	ns, err := cleanNameservers(in, 2)
	if err != nil {
		return nil, err
	}
	reg, err := s.managedDomain(ctx, p, domain)
	if err != nil {
		return nil, err
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if err := reg.SetNameservers(ctx, domain, ns); err != nil {
		return nil, apperr.NewConflict("registrar_failed", err.Error())
	}
	return ns, s.db.Tx(ctx, func(tx *sql.Tx) error {
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.domain_nameservers", domain, map[string]any{"nameservers": ns}))
	})
}

// MyDomains lists the domains a signed-in customer owns (see owns).
func (s *Service) MyDomains(ctx context.Context, p *auth.Principal) ([]DomainRegistration, error) {
	if p == nil || p.Login == nil || p.Login.Role != store.RoleUser {
		return nil, apperr.ErrForbidden
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT domain, email, account_id, registrar, status, registered_at, expires_at FROM domain_registrations d
		WHERE (account_id <> '' AND account_id = ?)
		   OR EXISTS (SELECT 1 FROM logins l WHERE l.id = ? AND l.email_verified_at IS NOT NULL AND l.email <> '' AND lower(l.email) = lower(d.email))
		ORDER BY expires_at, domain`, p.Login.AccountID, p.Login.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainRegistration{}
	for rows.Next() {
		var d DomainRegistration
		var reg, exp string
		if err := rows.Scan(&d.Domain, &d.Email, &d.AccountID, &d.Registrar, &d.Status, &reg, &exp); err != nil {
			return nil, err
		}
		d.RegisteredAt, _ = store.ParseTime(reg)
		d.ExpiresAt, _ = store.ParseTime(exp)
		out = append(out, d)
	}
	return out, rows.Err()
}
