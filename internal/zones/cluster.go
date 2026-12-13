package zones

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/miekg/dns"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/hostinfo"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// DNS cluster (ADM-DNS-06, ADR-0108): this server is the primary; secondary DNS servers pull its zones by
// zone transfer after a NOTIFY. The admin lists them here; every zone is then applied as a PowerDNS Master
// zone that notifies them and lets them transfer it, and a secondary's name joins the zones' name servers.

// MaxSecondaries bounds the cluster (the agent bounds a zone's secondaries by the same number).
const MaxSecondaries = 8

const (
	maxClusterName   = 60
	statusZoneLimit  = 300
	statusItemLimit  = 50
	statusWorkers    = 8
	statusZoneTimout = 4 * time.Second
)

// Secondary is a secondary DNS server as the admin sees it.
type Secondary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Address   string    `json:"address"`
	NSName    string    `json:"ns_name"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

// SecondaryInput adds or changes a secondary.
type SecondaryInput struct {
	Name    string  `json:"name"`
	Address string  `json:"address"`
	NSName  *string `json:"ns_name"`
	Enabled *bool   `json:"enabled"`
}

// Cluster is the secondaries with what they need to know about this server.
type Cluster struct {
	Items []Secondary `json:"items"`
	Max   int         `json:"max"`
	// PrimaryIPs are this server's addresses the secondaries pull from.
	PrimaryIPs []string `json:"primary_ips"`
	// Queued is how many zones were queued to be applied again after a change.
	Queued int `json:"queued,omitempty"`
}

// ZoneSync is a zone's state at a secondary.
type ZoneSync struct {
	Zone            string `json:"zone"`
	State           string `json:"state"` // behind, missing or unreachable (in-sync zones are only counted)
	PrimarySerial   uint32 `json:"primary_serial"`
	SecondarySerial uint32 `json:"secondary_serial,omitempty"`
	Detail          string `json:"detail,omitempty"`
}

// SecondaryStatus is what a look at a secondary found.
type SecondaryStatus struct {
	Secondary   Secondary  `json:"secondary"`
	Zones       int        `json:"zones"` // asked about
	InSync      int        `json:"in_sync"`
	Behind      int        `json:"behind"`
	Missing     int        `json:"missing"`
	Unreachable int        `json:"unreachable"`
	Items       []ZoneSync `json:"items"` // the ones not in sync, at most fifty
	Truncated   bool       `json:"truncated"`
}

func toSecondary(d store.DNSSecondary) Secondary {
	return Secondary{ID: d.ID, Name: d.Name, Address: d.Address, NSName: d.NSName, Enabled: d.Enabled, CreatedAt: d.CreatedAt}
}

// clusterNS are the names of the enabled secondaries that serve as name servers.
func (s *Service) clusterNS(ctx context.Context) ([]string, error) {
	ds, err := s.db.DNSSecondaries(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ds {
		if d.Enabled && d.NSName != "" {
			out = append(out, d.NSName)
		}
	}
	return out, nil
}

// secondaryAddresses are the addresses of the enabled secondaries.
func (s *Service) secondaryAddresses(ctx context.Context) ([]string, error) {
	ds, err := s.db.DNSSecondaries(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ds {
		if d.Enabled {
			out = append(out, d.Address)
		}
	}
	return out, nil
}

func (s *Service) primaryIPs(ctx context.Context) []string {
	set, _ := s.Settings(ctx)
	out := []string{}
	for _, ip := range slices.Concat([]string{set.IPv4, set.IPv6}, hostinfo.ServerIPs()) {
		if ip != "" && !slices.Contains(out, ip) {
			out = append(out, ip)
		}
	}
	return out
}

// Cluster returns the secondaries.
func (s *Service) Cluster(ctx context.Context, p *auth.Principal) (Cluster, error) {
	if err := admin(p); err != nil {
		return Cluster{}, err
	}
	return s.cluster(ctx, 0)
}

func (s *Service) cluster(ctx context.Context, queued int) (Cluster, error) {
	ds, err := s.db.DNSSecondaries(ctx)
	if err != nil {
		return Cluster{}, err
	}
	c := Cluster{Items: make([]Secondary, len(ds)), Max: MaxSecondaries, PrimaryIPs: s.primaryIPs(ctx), Queued: queued}
	for i, d := range ds {
		c.Items[i] = toSecondary(d)
	}
	return c, nil
}

func bad(name, msg string) error { return badField(name, validate.CodeFormat, msg) }

// checkSecondary applies the input to d and checks it.
func (s *Service) checkSecondary(ctx context.Context, d *store.DNSSecondary, in SecondaryInput, others []store.DNSSecondary) error {
	if name := strings.TrimSpace(in.Name); name != "" || d.Name == "" {
		if name == "" || len(name) > maxClusterName || strings.ContainsFunc(name, unicode.IsControl) {
			return bad("name", "a short name, like ns3 in Frankfurt")
		}
		d.Name = name
	}
	if in.Address != "" || d.Address == "" {
		ip, err := netip.ParseAddr(strings.TrimSpace(in.Address))
		if err != nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			return bad("address", "an IPv4 or IPv6 address of the secondary server")
		}
		if slices.Contains(s.primaryIPs(ctx), ip.String()) {
			return apperr.NewConflict("own_address", "that is this server's own address")
		}
		d.Address = ip.String()
	}
	if in.NSName != nil {
		ns := strings.TrimSpace(*in.NSName)
		if ns != "" {
			n, err := validate.Domain(ns)
			if err != nil || !strings.Contains(n, ".") {
				return bad("ns_name", "a host name like ns3.example.net, or empty")
			}
			ns = n
		}
		d.NSName = ns
	}
	if in.Enabled != nil {
		d.Enabled = *in.Enabled
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if d.NSName != "" && slices.Contains(set.Nameservers, d.NSName) {
		return apperr.NewConflict("name_server_taken", d.NSName+" is already one of the zones' name servers")
	}
	for _, o := range others {
		switch {
		case o.ID == d.ID:
		case strings.EqualFold(o.Name, d.Name):
			return apperr.NewConflict("name_taken", "a secondary with this name exists")
		case o.Address == d.Address:
			return apperr.NewConflict("address_taken", "a secondary with this address exists")
		case d.NSName != "" && o.NSName == d.NSName:
			return apperr.NewConflict("name_server_taken", d.NSName+" is another secondary's name server")
		}
	}
	return nil
}

// reapply queues every zone to be applied again, inside tx, as the secondaries are in each of them.
func (s *Service) reapply(ctx context.Context, tx *sql.Tx, by string, zs []store.Zone) error {
	for _, z := range zs {
		if _, err := s.enqueueApply(ctx, tx, by, z); err != nil {
			return err
		}
	}
	return nil
}

// AddSecondary adds a secondary and queues every zone to be applied with it.
func (s *Service) AddSecondary(ctx context.Context, c auth.Client, p *auth.Principal, in SecondaryInput) (Cluster, error) {
	if err := admin(p); err != nil {
		return Cluster{}, err
	}
	all, err := s.db.DNSSecondaries(ctx)
	if err != nil {
		return Cluster{}, err
	}
	if len(all) >= MaxSecondaries {
		return Cluster{}, apperr.NewConflict("limit_reached", fmt.Sprintf("at most %d secondary servers", MaxSecondaries))
	}
	d := &store.DNSSecondary{ID: ids.New(), Enabled: true}
	if err := s.checkSecondary(ctx, d, in, all); err != nil {
		return Cluster{}, err
	}
	zs, err := s.db.AllZones(ctx)
	if err != nil {
		return Cluster{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertDNSSecondary(ctx, tx, d); err != nil {
			return err
		}
		if err := s.reapply(ctx, tx, p.Login.ID, zs); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.cluster.add", d.ID, "dns", d.ID, map[string]any{"name": d.Name, "address": d.Address, "ns_name": d.NSName, "zones": len(zs)}))
	})
	if err != nil {
		return Cluster{}, err
	}
	return s.cluster(ctx, len(zs))
}

// UpdateSecondary changes a secondary and queues every zone to be applied again.
func (s *Service) UpdateSecondary(ctx context.Context, c auth.Client, p *auth.Principal, id string, in SecondaryInput) (Cluster, error) {
	if err := admin(p); err != nil {
		return Cluster{}, err
	}
	d, err := s.db.DNSSecondaryByID(ctx, id)
	if err != nil {
		return Cluster{}, err
	}
	all, err := s.db.DNSSecondaries(ctx)
	if err != nil {
		return Cluster{}, err
	}
	if err := s.checkSecondary(ctx, d, in, all); err != nil {
		return Cluster{}, err
	}
	zs, err := s.db.AllZones(ctx)
	if err != nil {
		return Cluster{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateDNSSecondary(ctx, tx, d); err != nil {
			return err
		}
		if err := s.reapply(ctx, tx, p.Login.ID, zs); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.cluster.update", d.ID, "dns", d.ID, map[string]any{"name": d.Name, "address": d.Address, "ns_name": d.NSName, "enabled": d.Enabled}))
	})
	if err != nil {
		return Cluster{}, err
	}
	return s.cluster(ctx, len(zs))
}

// DeleteSecondary removes a secondary and queues every zone to be applied without it.
func (s *Service) DeleteSecondary(ctx context.Context, c auth.Client, p *auth.Principal, id string) (Cluster, error) {
	if err := admin(p); err != nil {
		return Cluster{}, err
	}
	d, err := s.db.DNSSecondaryByID(ctx, id)
	if err != nil {
		return Cluster{}, err
	}
	zs, err := s.db.AllZones(ctx)
	if err != nil {
		return Cluster{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteDNSSecondary(ctx, tx, d.ID); err != nil {
			return err
		}
		if err := s.reapply(ctx, tx, p.Login.ID, zs); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.cluster.delete", d.ID, "dns", d.ID, map[string]any{"name": d.Name, "address": d.Address}))
	})
	if err != nil {
		return Cluster{}, err
	}
	return s.cluster(ctx, len(zs))
}

func soaSerial(r *dns.Msg) (serial uint32, rcode int, ok bool) {
	if r == nil {
		return 0, dns.RcodeServerFailure, false
	}
	for _, rr := range r.Answer {
		if soa, is := rr.(*dns.SOA); is {
			return soa.Serial, r.Rcode, true
		}
	}
	return 0, r.Rcode, false
}

// SecondaryStatus asks a secondary for the SOA serial of each zone and compares it with this server's: a
// secondary that has the same serial has the zone as it is.
func (s *Service) SecondaryStatus(ctx context.Context, p *auth.Principal, id string) (SecondaryStatus, error) {
	if err := admin(p); err != nil {
		return SecondaryStatus{}, err
	}
	d, err := s.db.DNSSecondaryByID(ctx, id)
	if err != nil {
		return SecondaryStatus{}, err
	}
	st := SecondaryStatus{Secondary: toSecondary(*d), Items: []ZoneSync{}}
	zs, err := s.db.AllZones(ctx)
	if err != nil {
		return st, err
	}
	zs = slices.DeleteFunc(zs, func(z store.Zone) bool { return !z.Serving })
	if len(zs) > statusZoneLimit {
		zs, st.Truncated = zs[:statusZoneLimit], true
	}
	ex := s.Exchange
	if ex == nil {
		ex = exchange
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, statusWorkers)
	record := func(item ZoneSync) {
		mu.Lock()
		defer mu.Unlock()
		st.Zones++
		switch item.State {
		case "in_sync":
			st.InSync++
			return
		case "behind":
			st.Behind++
		case "missing":
			st.Missing++
		default:
			st.Unreachable++
		}
		if len(st.Items) < statusItemLimit {
			st.Items = append(st.Items, item)
		} else {
			st.Truncated = true
		}
	}
	for _, z := range zs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			zctx, cancel := context.WithTimeout(ctx, statusZoneTimout)
			defer cancel()
			record(s.compareSerial(zctx, ex, d.Address, z.Name))
		}()
	}
	wg.Wait()
	slices.SortFunc(st.Items, func(a, b ZoneSync) int { return strings.Compare(a.Zone, b.Zone) })
	return st, nil
}

func (s *Service) compareSerial(ctx context.Context, ex Exchanger, secondary, zone string) ZoneSync {
	item := ZoneSync{Zone: zone}
	pr, err := ex(ctx, "127.0.0.1", zone, dns.TypeSOA, false)
	pserial, _, ok := soaSerial(pr)
	if err != nil || !ok {
		item.State, item.Detail = "unreachable", "this server's own DNS did not answer for the zone"
		return item
	}
	item.PrimarySerial = pserial
	sr, err := ex(ctx, secondary, zone, dns.TypeSOA, false)
	if err != nil {
		item.State, item.Detail = "unreachable", "no answer from the secondary"
		return item
	}
	sserial, rcode, ok := soaSerial(sr)
	switch {
	case !ok:
		item.State = "missing"
		item.Detail = "the secondary answered " + dns.RcodeToString[rcode] + " and has no SOA for the zone"
	case sserial == pserial:
		item.State = "in_sync"
		item.SecondarySerial = sserial
	default:
		item.State, item.SecondarySerial = "behind", sserial
		item.Detail = "its serial differs from this server's"
	}
	return item
}
