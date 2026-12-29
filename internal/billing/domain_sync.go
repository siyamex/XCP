package billing

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// ---- what the registrar says about a domain, and its lock, privacy, transfer code and holder (ADR-0223) ----

// DomainInfo is a domain as its registrar has it.
type DomainInfo struct {
	Expires time.Time `json:"expires_at"`
	Status  string    `json:"status"` // the registrar's word for it: Ok, Locked, Expired, ...
	Locked  bool      `json:"locked"` // transfers to another registrar are refused
	Privacy bool      `json:"privacy"`
}

// errByHand is a registrar that cannot do something through its API.
var errByHand = errors.New("not through this registrar's API")

// ---- Namecheap ----

// contactFields fills the four contacts Namecheap keeps for a domain with one holder.
func contactFields(f url.Values, p Profile, email string) {
	first, last, _ := strings.Cut(p.Name, " ")
	if last = strings.TrimSpace(last); last == "" {
		last = first
	}
	region := p.Region
	if region == "" {
		region = p.City
	}
	for _, role := range []string{"Registrant", "Tech", "Admin", "AuxBilling"} {
		f.Set(role+"FirstName", first)
		f.Set(role+"LastName", last)
		f.Set(role+"Address1", p.Address)
		f.Set(role+"City", p.City)
		f.Set(role+"StateProvince", region)
		f.Set(role+"PostalCode", p.Postcode)
		f.Set(role+"Country", p.Country)
		f.Set(role+"Phone", p.Phone)
		f.Set(role+"EmailAddress", email)
		if p.Company != "" {
			f.Set(role+"OrganizationName", p.Company)
		}
	}
}

func (n *namecheap) Info(ctx context.Context, domain string) (DomainInfo, error) {
	res, err := n.call(ctx, "namecheap.domains.getInfo", url.Values{"DomainName": {domain}})
	if err != nil {
		return DomainInfo{}, err
	}
	in := DomainInfo{Status: res.Info.Status, Privacy: strings.EqualFold(res.Info.Guard.Enabled, "true")}
	if in.Expires, err = time.Parse("01/02/2006", strings.TrimSpace(res.Info.Expired)); err != nil {
		return DomainInfo{}, errors.New("namecheap: no expiry date for " + domain)
	}
	lock, err := n.call(ctx, "namecheap.domains.getRegistrarLock", url.Values{"DomainName": {domain}})
	if err != nil {
		return DomainInfo{}, err
	}
	in.Locked = strings.EqualFold(lock.Lock.Status, "true")
	return in, nil
}

func (n *namecheap) SetLock(ctx context.Context, domain string, on bool) error {
	action := "UNLOCK"
	if on {
		action = "LOCK"
	}
	res, err := n.call(ctx, "namecheap.domains.setRegistrarLock", url.Values{"DomainName": {domain}, "LockAction": {action}})
	if err == nil && !strings.EqualFold(res.SetLock.OK, "true") {
		err = errors.New("namecheap: the lock was not changed")
	}
	return err
}

// SetPrivacy switches Namecheap's WhoisGuard, which hides the holder and forwards mail to email.
func (n *namecheap) SetPrivacy(ctx context.Context, domain string, on bool, email string) error {
	info, err := n.call(ctx, "namecheap.domains.getInfo", url.Values{"DomainName": {domain}})
	if err != nil {
		return err
	}
	id := strings.TrimSpace(info.Info.Guard.ID)
	if id == "" || id == "0" {
		return errors.New("namecheap: this domain has no WhoisGuard to switch")
	}
	f, command := url.Values{"WhoisguardID": {id}}, "namecheap.whoisguard.disable"
	if on {
		f.Set("ForwardedToEmail", email)
		command = "namecheap.whoisguard.enable"
	}
	res, err := n.call(ctx, command, f)
	if err == nil && !strings.EqualFold(res.GuardOn.OK, "true") && !strings.EqualFold(res.GuardOff.OK, "true") {
		err = errors.New("namecheap: privacy was not changed")
	}
	return err
}

// AuthCode: Namecheap's API has no command for it; Namecheap emails it to the holder from its own dashboard.
func (n *namecheap) AuthCode(context.Context, string) (string, error) { return "", errByHand }

func (n *namecheap) SetContact(ctx context.Context, domain string, p Profile, email string) error {
	f := url.Values{"DomainName": {domain}}
	contactFields(f, p, email)
	res, err := n.call(ctx, "namecheap.domains.setContacts", f)
	if err == nil && !strings.EqualFold(res.Contacts.OK, "true") {
		err = errors.New("namecheap: the holder was not changed")
	}
	return err
}

// ---- a bridge ----

func (b *bridgeRegistrar) Info(ctx context.Context, domain string) (DomainInfo, error) {
	var out DomainInfo
	err := b.do(ctx, map[string]any{"action": "info", "domain": domain}, &out)
	return out, err
}

func (b *bridgeRegistrar) SetLock(ctx context.Context, domain string, on bool) error {
	return b.do(ctx, map[string]any{"action": "set_lock", "domain": domain, "locked": on}, nil)
}

func (b *bridgeRegistrar) SetPrivacy(ctx context.Context, domain string, on bool, email string) error {
	return b.do(ctx, map[string]any{"action": "set_privacy", "domain": domain, "privacy": on, "email": email}, nil)
}

func (b *bridgeRegistrar) AuthCode(ctx context.Context, domain string) (string, error) {
	var out struct {
		AuthCode string `json:"auth_code"`
	}
	err := b.do(ctx, map[string]any{"action": "get_auth_code", "domain": domain}, &out)
	if err == nil && out.AuthCode == "" {
		err = errors.New("the registrar bridge gave no code")
	}
	return out.AuthCode, err
}

func (b *bridgeRegistrar) SetContact(ctx context.Context, domain string, p Profile, email string) error {
	return b.do(ctx, map[string]any{"action": "set_contact", "domain": domain, "contact": p, "email": email}, nil)
}

// ---- the daily check ----

// domainSync asks the registrar about the domains registered there that were not checked for a day: their end date (renewed or
// transferred away elsewhere), status, lock and privacy. One domain failing is noted on it and the others go on.
func (s *Service) domainSync(ctx context.Context, r jobs.Reporter) error {
	names, err := s.registrarNames(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		reg, err := s.registrarNamed(ctx, name)
		if err != nil {
			return err
		}
		if err := s.syncAt(ctx, r, reg, name); err != nil {
			return err
		}
	}
	return nil
}

// syncAt checks the domains recorded at one registrar.
func (s *Service) syncAt(ctx context.Context, r jobs.Reporter, reg Registrar, name string) error {
	now := s.now()
	list, err := s.strings(ctx, `SELECT domain FROM domain_registrations WHERE registrar = ? AND (synced_at IS NULL OR synced_at < ?)
		ORDER BY synced_at IS NOT NULL, synced_at LIMIT 200`, name, store.FormatTime(now.Add(-20*time.Hour)))
	if err != nil {
		return err
	}
	for _, d := range list {
		info, err := reg.Info(ctx, d)
		if err != nil {
			r.Logf("domain %s: %v", d, err)
			if _, err := s.db.W.ExecContext(ctx, `UPDATE domain_registrations SET synced_at = ?, sync_error = ? WHERE domain = ?`, store.FormatTime(now), truncate(err.Error(), 300), d); err != nil {
				return err
			}
			continue
		}
		if _, err := s.db.W.ExecContext(ctx, `UPDATE domain_registrations SET expires_at = ?, status = CASE WHEN ? > ? THEN 'active' ELSE status END,
			reg_status = ?, locked = ?, privacy = ?, synced_at = ?, sync_error = '' WHERE domain = ?`,
			store.FormatTime(info.Expires.UTC()), store.FormatTime(info.Expires.UTC()), store.FormatTime(now), truncate(info.Status, 40), info.Locked, info.Privacy, store.FormatTime(now), d); err != nil {
			return err
		}
	}
	return nil
}

// ---- what the holder (or an admin) does ----

// DomainProtection switches a domain's transfer lock and privacy; a nil field is left as it is.
type DomainProtection struct {
	Locked  *bool `json:"locked"`
	Privacy *bool `json:"privacy"`
}

// SetDomainProtection changes the lock and privacy of a domain at its registrar.
func (s *Service) SetDomainProtection(ctx context.Context, c auth.Client, p *auth.Principal, domain string, in DomainProtection) (DomainRegistration, error) {
	reg, err := s.managedDomain(ctx, p, domain)
	if err != nil {
		return DomainRegistration{}, err
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if in.Locked != nil {
		if err := reg.SetLock(ctx, domain, *in.Locked); err != nil {
			return DomainRegistration{}, apperr.NewConflict("registrar_failed", err.Error())
		}
	}
	if in.Privacy != nil {
		var email string
		if err := s.db.R.QueryRowContext(ctx, `SELECT email FROM domain_registrations WHERE domain = ?`, domain).Scan(&email); err != nil {
			return DomainRegistration{}, err
		}
		if err := reg.SetPrivacy(ctx, domain, *in.Privacy, email); err != nil {
			return DomainRegistration{}, apperr.NewConflict("registrar_failed", err.Error())
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE domain_registrations SET locked = COALESCE(?, locked), privacy = COALESCE(?, privacy) WHERE domain = ?`, in.Locked, in.Privacy, domain); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.domain_protection", domain, map[string]any{"locked": in.Locked, "privacy": in.Privacy}))
	})
	if err != nil {
		return DomainRegistration{}, err
	}
	return s.registration(ctx, domain)
}

// DomainAuthCode asks the registrar for the code that moves a domain to another registrar. It is shown once to the person who asked,
// and the asking is recorded.
func (s *Service) DomainAuthCode(ctx context.Context, c auth.Client, p *auth.Principal, domain string) (string, error) {
	reg, err := s.managedDomain(ctx, p, domain)
	if err != nil {
		return "", err
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	code, err := reg.AuthCode(ctx, domain)
	if errors.Is(err, errByHand) {
		return "", apperr.NewConflict("by_hand", "this registrar sends the transfer code to the domain holder itself: ask us and we will request it")
	}
	if err != nil {
		return "", apperr.NewConflict("registrar_failed", err.Error())
	}
	return code, s.db.Tx(ctx, func(tx *sql.Tx) error {
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.domain_auth_code", domain, nil))
	})
}

// SetDomainContact changes who holds a domain, at its registrar (the WHOIS contact), and here.
func (s *Service) SetDomainContact(ctx context.Context, c auth.Client, p *auth.Principal, domain string, in Profile, email string) error {
	in, err := cleanProfile(in)
	if err != nil {
		return err
	}
	if err := checkRegistrant(in); err != nil {
		return err
	}
	if email, err = validate.Email(email); err != nil {
		return err
	}
	reg, err := s.managedDomain(ctx, p, domain)
	if err != nil {
		return err
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if err := reg.SetContact(ctx, domain, in, email); err != nil {
		return apperr.NewConflict("registrar_failed", err.Error())
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE domain_registrations SET buyer = ? WHERE domain = ?`, profileJSON(in), domain); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.domain_contact", domain, map[string]any{"name": in.Name, "country": in.Country}))
	})
}

// registration reads one domain sold here.
func (s *Service) registration(ctx context.Context, domain string) (DomainRegistration, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+registrationCols+` FROM domain_registrations WHERE domain = ?`, domain)
	if err != nil {
		return DomainRegistration{}, err
	}
	list, err := scanRegistrations(rows)
	if err == nil && len(list) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return DomainRegistration{}, err
	}
	return list[0], nil
}
