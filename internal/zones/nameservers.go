package zones

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Custom name servers (RSL-DNS-02, ADR-0263): a domain may use ns1 and ns2 of its own, and a reseller's customers may get the
// reseller's names. This server answers under all of them.

func ownNames(zone string) []string { return []string{"ns1." + zone, "ns2." + zone} }

func resellerNSKey(resellerID string) string { return "dns.nameservers." + resellerID }

type resellerNS struct {
	Nameservers []string `json:"nameservers"`
}

// resellerNames are the names a reseller set for their customers, none if they set none.
func (s *Service) resellerNames(ctx context.Context, resellerID string) ([]string, error) {
	var r resellerNS
	if resellerID == "" {
		return nil, nil
	}
	if err := s.db.GetSetting(ctx, resellerNSKey(resellerID), &r); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return r.Nameservers, nil
}

func (s *Service) zoneOwner(ctx context.Context, z *store.Zone) (string, error) {
	a, err := s.db.AccountByID(ctx, z.AccountID)
	if err != nil {
		return "", err
	}
	return a.OwnerID, nil
}

// zoneNames are a zone's name servers: its own, else its reseller's, else the server's. Custom names stand alone, without the
// secondaries' names, which would show whose server it is.
func (s *Service) zoneNames(ctx context.Context, set Settings, z *store.Zone) ([]string, error) {
	if z.OwnNS {
		return ownNames(z.Name), nil
	}
	owner, err := s.zoneOwner(ctx, z)
	if err != nil {
		return nil, err
	}
	if ns, err := s.resellerNames(ctx, owner); err != nil || len(ns) > 0 {
		return ns, err
	}
	return set.nameservers(z.Name), nil
}

// nsAddresses are the address records of the name servers whose names are in the zone and have no records there: without them a
// domain delegated to ns1 of its own could not be found.
func (s *Service) nsAddresses(ctx context.Context, set Settings, z *store.Zone, recs []store.ZoneRecord) ([]store.ZoneRecord, error) {
	owner, err := s.zoneOwner(ctx, z)
	if err != nil {
		return nil, err
	}
	names, err := s.resellerNames(ctx, owner)
	if err != nil {
		return nil, err
	}
	names = append(slices.Clone(names), set.Nameservers...)
	if z.OwnNS || len(names) == 0 {
		names = append(names, ownNames(z.Name)...)
	}
	slices.Sort(names)
	var out []store.ZoneRecord
	for _, n := range slices.Compact(names) {
		if (n != z.Name && !strings.HasSuffix(n, "."+z.Name)) || slices.ContainsFunc(recs, func(r store.ZoneRecord) bool {
			return r.Name == n && (r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME")
		}) {
			continue
		}
		if set.IPv4 != "" {
			out = append(out, store.ZoneRecord{Name: n, Type: "A", TTL: set.TTL, Content: set.IPv4})
		}
		if set.IPv6 != "" {
			out = append(out, store.ZoneRecord{Name: n, Type: "AAAA", TTL: set.TTL, Content: set.IPv6})
		}
	}
	return out, nil
}

// checkNames looks name servers up in DNS.
func (s *Service) checkNames(ctx context.Context, set Settings, names []string) []NameserverCheck {
	out := []NameserverCheck{}
	for _, ns := range names {
		look, cancel := context.WithTimeout(ctx, 5*time.Second)
		addrs, err := s.resolver.LookupHost(look, ns)
		cancel()
		c := NameserverCheck{Name: ns, Addresses: addrs}
		if c.Addresses == nil {
			c.Addresses = []string{}
		}
		for _, a := range addrs {
			c.OK = c.OK || (a != "" && (a == set.IPv4 || a == set.IPv6))
		}
		switch {
		case err != nil:
			c.Problem = "does not resolve: add A records (glue at the registrar if it is under your own domain)"
		case !c.OK:
			c.Problem = "points elsewhere, not to this server's addresses"
		}
		out = append(out, c)
	}
	return out
}

// ZoneNameservers is what an owner sees of a domain's name servers.
type ZoneNameservers struct {
	Own         bool              `json:"own"`         // set to use ns1 and ns2 of itself; without any others it does so anyway
	OwnNames    []string          `json:"own_names"`   // what these are
	Nameservers []string          `json:"nameservers"` // the ones in use
	IPv4        string            `json:"ipv4"`        // where every name must point
	IPv6        string            `json:"ipv6"`
	Report      []NameserverCheck `json:"report"` // of the own names
	JobID       string            `json:"job_id,omitempty"`
}

// Nameservers returns a zone's name servers and how its own names look from the internet.
func (s *Service) Nameservers(ctx context.Context, p *auth.Principal, id string) (ZoneNameservers, error) {
	z, _, err := s.zone(ctx, p, id)
	if err != nil {
		return ZoneNameservers{}, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return ZoneNameservers{}, err
	}
	names, err := s.zoneNames(ctx, set, z)
	if err != nil {
		return ZoneNameservers{}, err
	}
	own := ownNames(z.Name)
	return ZoneNameservers{
		Own: z.OwnNS, OwnNames: own, Nameservers: names, IPv4: set.IPv4, IPv6: set.IPv6, Report: s.checkNames(ctx, set, own),
	}, nil
}

// SetOwnNameservers makes a zone use ns1 and ns2 of its own domain, or the usual ones again.
func (s *Service) SetOwnNameservers(ctx context.Context, c auth.Client, p *auth.Principal, id string, own bool) (ZoneNameservers, error) {
	z, a, err := s.zone(ctx, p, id)
	if err != nil {
		return ZoneNameservers{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetZoneOwnNS(ctx, tx, z.ID, own); err != nil {
			return err
		}
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, *z); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.nameservers", a.ID, "zone", z.ID, map[string]any{"zone": z.Name, "own": own}))
	})
	if err != nil {
		return ZoneNameservers{}, err
	}
	v, err := s.Nameservers(ctx, p, id)
	v.JobID = jobID
	return v, err
}

// ResellerNameservers is a reseller's name servers for their customers' domains.
type ResellerNameservers struct {
	Nameservers []string          `json:"nameservers"` // theirs; none: the server's apply
	Server      []string          `json:"server"`      // the server's; none: ns1 and ns2 of each domain
	IPv4        string            `json:"ipv4"`
	IPv6        string            `json:"ipv6"`
	Report      []NameserverCheck `json:"report"`
	ZonesQueued int               `json:"zones_queued"` // being updated by this change
}

// ResellerNameservers returns the caller's own name servers.
func (s *Service) ResellerNameservers(ctx context.Context, p *auth.Principal) (ResellerNameservers, error) {
	if err := reseller(p); err != nil {
		return ResellerNameservers{}, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return ResellerNameservers{}, err
	}
	names, err := s.resellerNames(ctx, p.Login.ID)
	if err != nil {
		return ResellerNameservers{}, err
	}
	return ResellerNameservers{
		Nameservers: append([]string{}, names...), Server: append([]string{}, set.Nameservers...),
		IPv4: set.IPv4, IPv6: set.IPv6, Report: s.checkNames(ctx, set, names),
	}, nil
}

// SetResellerNameservers saves a reseller's name servers and applies the zones of their customers again; no names: the server's.
func (s *Service) SetResellerNameservers(ctx context.Context, c auth.Client, p *auth.Principal, in []string) (ResellerNameservers, error) {
	if err := reseller(p); err != nil {
		return ResellerNameservers{}, err
	}
	names, err := normalNames(in)
	if err != nil {
		return ResellerNameservers{}, err
	}
	zs, err := s.db.ListZones(ctx, store.ZoneFilter{OwnerID: p.Login.ID})
	if err != nil {
		return ResellerNameservers{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, resellerNSKey(p.Login.ID), resellerNS{Nameservers: names}); err != nil {
			return err
		}
		if err := s.reapply(ctx, tx, p.Login.ID, zs); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.reseller_nameservers", "", "dns", p.Login.ID, map[string]any{"nameservers": names}))
	})
	if err != nil {
		return ResellerNameservers{}, err
	}
	v, err := s.ResellerNameservers(ctx, p)
	v.ZonesQueued = len(zs)
	return v, err
}
