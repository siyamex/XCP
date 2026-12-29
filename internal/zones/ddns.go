package zones

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/dnsrr"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Dynamic DNS (USR-DNS-06, ADR-0070): a name in one of an account's zones
// whose A and AAAA records the holder of a secret token keeps pointed at
// wherever they are, for a home server or a camera whose address changes.

// Limits of dynamic DNS.
const (
	MaxDDNSHosts     = 20
	DDNSDefaultTTL   = 120
	ddnsTokenPrefix  = "xddns_"
	ddnsFailsPerIP   = 20
	ddnsFailsWindow  = time.Minute
	ddnsFailsLockFor = 5 * time.Minute
)

// ddnsMinInterval is the time between two changes of one host's addresses.
var ddnsMinInterval = 10 * time.Second

// DDNSHost is a dynamic DNS host as the panel shows it. The token is not
// part of it: it is shown once, when it is made.
type DDNSHost struct {
	ID           string     `json:"id"`
	ZoneID       string     `json:"zone_id"`
	Zone         string     `json:"zone"`
	Name         string     `json:"name"` // relative to the zone: "home", "@"
	FQDN         string     `json:"fqdn"`
	TTL          uint32     `json:"ttl"`
	Enabled      bool       `json:"enabled"`
	IP4          string     `json:"ip4"`
	IP6          string     `json:"ip6"`
	LastUpdateAt *time.Time `json:"last_update_at,omitempty"`
	LastSource   string     `json:"last_source"`
	CreatedAt    time.Time  `json:"created_at"`
}

// DDNSCreated is a new or renewed host with its token, which is never shown again.
type DDNSCreated struct {
	DDNSHost
	Token string `json:"token"`
}

// DDNSNew is a host to make.
type DDNSNew struct {
	ZoneID string `json:"zone_id"`
	Name   string `json:"name"`
	TTL    uint32 `json:"ttl"` // 0: 120 seconds
}

// DDNSChange is what to change of a host: only what is set.
type DDNSChange struct {
	Enabled *bool   `json:"enabled"`
	TTL     *uint32 `json:"ttl"`
}

// newDDNSToken makes a token: 256 random bits, prefixed so that a secret
// scanner can tell what it found.
func newDDNSToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return ddnsTokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// hashDDNSToken is how a token is kept: with 256 random bits a plain hash
// is as good as a slow one, and it lets the update find the host at once.
func hashDDNSToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func ddnsView(h store.DDNSHost, zone string) DDNSHost {
	return DDNSHost{
		ID: h.ID, ZoneID: h.ZoneID, Zone: zone, Name: dnsrr.Relative(h.Name, zone), FQDN: h.Name, TTL: h.TTL, Enabled: h.Enabled,
		IP4: h.IP4, IP6: h.IP6, LastUpdateAt: h.LastUpdateAt, LastSource: h.LastSource, CreatedAt: h.CreatedAt,
	}
}

func ddnsEvent(c auth.Client, p *auth.Principal, action string, h *store.DDNSHost, details map[string]any) audit.Event {
	return event(c, p, action, h.AccountID, "ddns_host", h.ID, details)
}

// ListDDNS returns an account's dynamic DNS hosts.
func (s *Service) ListDDNS(ctx context.Context, p *auth.Principal, accountID string) ([]DDNSHost, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	hosts, err := store.ListDDNSHosts(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	out := make([]DDNSHost, 0, len(hosts))
	for _, h := range hosts {
		if _, ok := names[h.ZoneID]; !ok {
			z, err := store.ZoneByID(ctx, s.db.R, h.ZoneID)
			if err != nil {
				return nil, err
			}
			names[h.ZoneID] = z.Name
		}
		out = append(out, ddnsView(h, names[h.ZoneID]))
	}
	return out, nil
}

// host loads a host the caller may manage.
func (s *Service) host(ctx context.Context, p *auth.Principal, id string) (*store.DDNSHost, *store.Zone, error) {
	h, err := store.DDNSHostByID(ctx, s.db.R, id)
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.access(ctx, p, h.AccountID); err != nil {
		return nil, nil, err
	}
	z, err := store.ZoneByID(ctx, s.db.R, h.ZoneID)
	return h, z, err
}

// CreateDDNS makes a host and its token. The name must be free, or hold
// only one A and one AAAA record, which the host then takes over.
func (s *Service) CreateDDNS(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in DDNSNew) (DDNSCreated, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return DDNSCreated{}, err
	}
	z, err := store.ZoneByID(ctx, s.db.R, in.ZoneID)
	if err != nil || z.AccountID != a.ID {
		return DDNSCreated{}, store.ErrNotFound
	}
	name, err := dnsrr.Name(in.Name, z.Name)
	if err != nil {
		return DDNSCreated{}, field("name", err)
	}
	if strings.Contains(name, "*") {
		return DDNSCreated{}, badField("name", validate.CodeFormat, "a wildcard cannot be a dynamic host")
	}
	ttl := in.TTL
	if ttl == 0 {
		ttl = DDNSDefaultTTL
	}
	if ttl < 60 || ttl > 3600 {
		return DDNSCreated{}, badField("ttl", validate.CodeOutOfRange, "60 to 3600 seconds")
	}
	token, err := newDDNSToken()
	if err != nil {
		return DDNSCreated{}, err
	}
	h := &store.DDNSHost{ID: ids.New(), AccountID: a.ID, ZoneID: z.ID, Name: name, TokenHash: hashDDNSToken(token), TTL: ttl, Enabled: true, CreatedAt: time.Now().UTC()}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if n, err := store.CountDDNSHosts(ctx, tx, a.ID); err != nil {
			return err
		} else if n >= MaxDDNSHosts {
			return apperr.NewConflict("too_many", "an account can have at most 20 dynamic hosts")
		}
		recs, err := store.ZoneRecords(ctx, tx, z.ID)
		if err != nil {
			return err
		}
		var a4, a6 int
		for _, r := range recs {
			if r.Name != name {
				continue
			}
			switch r.Type {
			case "A":
				a4++
			case "AAAA":
				a6++
			default:
				return apperr.NewConflict("other_records", "this name has "+r.Type+" records: a dynamic host needs a name of its own")
			}
		}
		if a4 > 1 || a6 > 1 {
			return apperr.NewConflict("several_records", "this name has several address records: leave one, or choose another name")
		}
		if err := store.InsertDDNSHost(ctx, tx, h); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return apperr.NewConflict("ddns_exists", "this name is a dynamic host already")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, ddnsEvent(c, p, "ddns.create", h, map[string]any{"name": name, "zone": z.Name, "ttl": ttl}))
	})
	if err != nil {
		return DDNSCreated{}, err
	}
	return DDNSCreated{DDNSHost: ddnsView(*h, z.Name), Token: token}, nil
}

// RenewDDNSToken makes a new token; the old one stops working at once.
func (s *Service) RenewDDNSToken(ctx context.Context, c auth.Client, p *auth.Principal, id string) (DDNSCreated, error) {
	h, z, err := s.host(ctx, p, id)
	if err != nil {
		return DDNSCreated{}, err
	}
	token, err := newDDNSToken()
	if err != nil {
		return DDNSCreated{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDDNSToken(ctx, tx, h.ID, hashDDNSToken(token)); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, ddnsEvent(c, p, "ddns.token", h, map[string]any{"name": h.Name}))
	})
	if err != nil {
		return DDNSCreated{}, err
	}
	return DDNSCreated{DDNSHost: ddnsView(*h, z.Name), Token: token}, nil
}

// ChangeDDNS switches a host on or off, or sets the TTL its records get at their next change.
func (s *Service) ChangeDDNS(ctx context.Context, c auth.Client, p *auth.Principal, id string, in DDNSChange) (DDNSHost, error) {
	h, z, err := s.host(ctx, p, id)
	if err != nil {
		return DDNSHost{}, err
	}
	if in.TTL != nil && (*in.TTL < 60 || *in.TTL > 3600) {
		return DDNSHost{}, badField("ttl", validate.CodeOutOfRange, "60 to 3600 seconds")
	}
	changed := map[string]any{"name": h.Name}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if in.Enabled != nil {
			if err := store.SetDDNSEnabled(ctx, tx, h.ID, *in.Enabled); err != nil {
				return err
			}
			h.Enabled, changed["enabled"] = *in.Enabled, *in.Enabled
		}
		if in.TTL != nil {
			if err := store.SetDDNSTTL(ctx, tx, h.ID, *in.TTL); err != nil {
				return err
			}
			h.TTL, changed["ttl"] = *in.TTL, *in.TTL
		}
		return s.audit.RecordTx(ctx, tx, ddnsEvent(c, p, "ddns.update", h, changed))
	})
	return ddnsView(*h, z.Name), err
}

// DDNSHistory returns the newest 50 address changes of a host.
func (s *Service) DDNSHistory(ctx context.Context, p *auth.Principal, id string) ([]store.DDNSUpdate, error) {
	h, _, err := s.host(ctx, p, id)
	if err != nil {
		return nil, err
	}
	return store.DDNSUpdates(ctx, s.db.R, h.ID)
}

// DeleteDDNS removes a host. Its records stay as they are.
func (s *Service) DeleteDDNS(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	h, _, err := s.host(ctx, p, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteDDNSHost(ctx, tx, h.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, ddnsEvent(c, p, "ddns.delete", h, map[string]any{"name": h.Name}))
	})
}

// DDNSResult is what an update did.
type DDNSResult struct {
	Changed   bool
	Addresses []string // what the host's records say now, IPv4 first
}

// ParseDDNSAddress checks an address a host may be set to: a unicast
// address of the world or of a private network. Loopback, unspecified,
// multicast and link-local addresses are refused, and an IPv4 address
// written as IPv6 is taken as IPv4.
func ParseDDNSAddress(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return netip.Addr{}, badField("ip", validate.CodeFormat, "not an IP address")
	}
	a = a.Unmap().WithZone("")
	if !a.IsGlobalUnicast() {
		return netip.Addr{}, badField("ip", validate.CodeFormat, "this address cannot be a host's")
	}
	return a, nil
}

// DDNSUpdate points a host's records at the addresses (one IPv4 and one
// IPv6 at most; the other family is left as it is). The token is the only
// credential: it is looked up by its hash, and wrong tokens are counted per
// caller address so that they cannot be tried at will.
func (s *Service) DDNSUpdate(ctx context.Context, c auth.Client, token string, addresses []string) (DDNSResult, error) {
	return s.DDNSUpdateFor(ctx, c, token, "", addresses)
}

// ErrDDNSHostname is returned when the update names a host the token is not for (dyndns2 "nohost").
var ErrDDNSHostname = apperr.NewConflict("nohost", "the token is not for this host name")

// DDNSUpdateFor is DDNSUpdate for a named host: when hostname is set it must
// be the token's host (ADR-0239, the dyndns2 /nic/update protocol).
func (s *Service) DDNSUpdateFor(ctx context.Context, c auth.Client, token, hostname string, addresses []string) (DDNSResult, error) {
	key := "ddns:" + c.IP
	if ok, wait := s.ddnsFails.Allowed(key); !ok {
		return DDNSResult{}, &auth.RateLimitedError{RetryAfter: wait}
	}
	var h *store.DDNSHost
	if token != "" {
		var err error
		h, err = store.DDNSHostByToken(ctx, s.db.R, hashDDNSToken(token))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return DDNSResult{}, err
		}
	}
	if h == nil {
		s.ddnsFails.Fail(key)
		return DDNSResult{}, auth.ErrUnauthenticated
	}
	if !h.Enabled {
		return DDNSResult{}, apperr.ErrForbidden
	}
	if hostname != "" && !strings.EqualFold(strings.TrimSuffix(hostname, "."), strings.TrimSuffix(h.Name, ".")) {
		return DDNSResult{}, ErrDDNSHostname
	}
	var want4, want6 netip.Addr
	for _, raw := range addresses {
		a, err := ParseDDNSAddress(raw)
		if err != nil {
			return DDNSResult{}, err
		}
		if a.Is4() {
			want4 = a
		} else {
			want6 = a
		}
	}
	if !want4.IsValid() && !want6.IsValid() {
		return DDNSResult{}, badField("ip", validate.CodeRequired, "no address")
	}

	s.ddnsMu.Lock() // two calls for one host must not both add a record
	defer s.ddnsMu.Unlock()
	h, err := store.DDNSHostByID(ctx, s.db.R, h.ID)
	if err != nil {
		return DDNSResult{}, err
	}
	a, err := s.db.AccountByID(ctx, h.AccountID)
	if err != nil {
		return DDNSResult{}, err
	}
	if a.Status != store.AccountActive {
		return DDNSResult{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	z, err := store.ZoneByID(ctx, s.db.R, h.ZoneID)
	if err != nil {
		return DDNSResult{}, err
	}
	res := DDNSResult{}
	cur := map[string]string{"A": h.IP4, "AAAA": h.IP6}
	for _, w := range []struct {
		typ  string
		addr netip.Addr
	}{{"A", want4}, {"AAAA", want6}} {
		if !w.addr.IsValid() {
			continue
		}
		changed, err := s.ddnsSet(ctx, c, h, z, a, w.typ, w.addr.String())
		if err != nil {
			return res, err
		}
		cur[w.typ] = w.addr.String()
		res.Changed = res.Changed || changed
	}
	if cur["A"] != h.IP4 || cur["AAAA"] != h.IP6 {
		now := time.Now().UTC()
		if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			if err := store.SetDDNSAddresses(ctx, tx, h.ID, cur["A"], cur["AAAA"], c.IP, now); err != nil {
				return err
			}
			return store.AddDDNSUpdate(ctx, tx, h.ID, cur["A"], cur["AAAA"], c.IP, now)
		}); err != nil {
			return res, err
		}
	}
	for _, t := range []string{"A", "AAAA"} {
		if cur[t] != "" {
			res.Addresses = append(res.Addresses, cur[t])
		}
	}
	return res, nil
}

// ddnsSet makes the host's record of a type say ip: it adds it, replaces
// the one there, or does nothing when it says that already.
func (s *Service) ddnsSet(ctx context.Context, c auth.Client, h *store.DDNSHost, z *store.Zone, a *store.Account, typ, ip string) (bool, error) {
	content, err := dnsrr.Content(typ, ip, z.Name)
	if err != nil {
		return false, field("ip", err)
	}
	recs, err := store.ZoneRecords(ctx, s.db.R, z.ID)
	if err != nil {
		return false, err
	}
	var same []store.ZoneRecord
	for _, r := range recs {
		if r.Name == h.Name {
			if r.Type == typ {
				same = append(same, r)
			} else if r.Type != "A" && r.Type != "AAAA" {
				return false, apperr.NewConflict("other_records", "the name has "+r.Type+" records now: a dynamic host needs a name of its own")
			}
		}
	}
	if len(same) > 1 {
		return false, apperr.NewConflict("several_records", "the name has several "+typ+" records now: leave one")
	}
	if len(same) == 1 && same[0].Content == content {
		return false, nil
	}
	if h.LastUpdateAt != nil {
		if wait := ddnsMinInterval - time.Since(*h.LastUpdateAt); wait > 0 {
			return false, &auth.RateLimitedError{RetryAfter: wait}
		}
	}
	rec := store.ZoneRecord{ZoneID: z.ID, Name: h.Name, Type: typ, TTL: h.TTL, Content: content}
	action := "dns.record.add"
	if len(same) == 1 {
		rec.ID, rec.DomainID = same[0].ID, same[0].DomainID
		action = "dns.record.update"
	} else {
		rec.ID = ids.New()
	}
	if _, err := s.change(ctx, c, nil, z, a, action, &rec, ""); err != nil {
		return false, err
	}
	return true, nil
}
