package zones

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/dnsrr"
	"github.com/siyamex/XCP/internal/store"
)

// The DNS check (USR-DNS-07): what the internet sees of a zone next to what
// this server holds.

// PublicResolvers are the resolvers the check asks, besides the zone's own
// name servers.
var PublicResolvers = []string{"1.1.1.1", "8.8.8.8"}

// CheckTypes are the record types compared.
var CheckTypes = []string{"A", "AAAA", "MX", "TXT", "CAA"}

// Exchanger sends one DNS question to a server ("ip" or "ip:port"). Tests
// replace it.
type Exchanger func(ctx context.Context, server, name string, qtype uint16, recursion bool) (*dns.Msg, error)

func exchange(ctx context.Context, server, name string, qtype uint16, recursion bool) (*dns.Msg, error) {
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)
	m.RecursionDesired = recursion
	c := &dns.Client{Timeout: 4 * time.Second}
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "53")
	}
	r, _, err := c.ExchangeContext(ctx, m, server)
	if err == nil && r.Truncated {
		c.Net = "tcp"
		r, _, err = c.ExchangeContext(ctx, m, server)
	}
	return r, err
}

// Answer is one server's answer to one question.
type Answer struct {
	Server string   `json:"server"` // the name server or resolver asked
	Kind   string   `json:"kind"`   // nameserver (the zone's own, asked directly) or resolver (public, cached)
	Values []string `json:"values"` // sorted
	Error  string   `json:"error,omitempty"`
	Match  bool     `json:"match"` // the same as this server's records
}

// RecordCheck is one name and type.
type RecordCheck struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Ours    []string `json:"ours"`
	Answers []Answer `json:"answers"`
	OK      bool     `json:"ok"` // every answer matched
}

// DNSCheck is the whole report.
type DNSCheck struct {
	Zone string `json:"zone"`
	// Delegation: the name servers the parent zone (the registry) points
	// to, and this server's settings'.
	Delegated     []string      `json:"delegated"`
	Ours          []string      `json:"ours"`
	DelegationOK  bool          `json:"delegation_ok"`
	DelegationErr string        `json:"delegation_error,omitempty"`
	Records       []RecordCheck `json:"records"`
	CheckedAt     time.Time     `json:"checked_at"`
}

func lowerDot(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

// values turns an answer's records of one type into this server's form.
func values(name, typ string, rrs []dns.RR) []string {
	out := []string{}
	for _, rr := range rrs {
		if dns.TypeToString[rr.Header().Rrtype] != typ || !strings.EqualFold(lowerDot(rr.Header().Name), name) {
			continue
		}
		data := strings.TrimPrefix(rr.String(), rr.Header().String())
		out = append(out, dnsrr.Normalize(name, typ, data))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// delegation asks the parent zone's servers which name servers the zone has.
func (s *Service) delegation(ctx context.Context, zone string) ([]string, error) {
	ex := s.exchanger()
	parent := zone
	if i := strings.IndexByte(zone, '.'); i >= 0 {
		parent = zone[i+1:]
	}
	r, err := ex(ctx, PublicResolvers[0], parent, dns.TypeNS, true)
	if err != nil {
		return nil, err
	}
	var parentNS []string
	for _, rr := range r.Answer {
		if ns, ok := rr.(*dns.NS); ok {
			parentNS = append(parentNS, lowerDot(ns.Ns))
		}
	}
	if len(parentNS) == 0 {
		return nil, fmt.Errorf("the parent zone %s has no name servers", parent)
	}
	slices.Sort(parentNS)
	var lastErr error
	for _, pns := range parentNS[:min(len(parentNS), 3)] {
		addrs, err := s.resolver.LookupHost(ctx, pns)
		if err != nil || len(addrs) == 0 {
			lastErr = err
			continue
		}
		r, err := ex(ctx, addrs[0], zone, dns.TypeNS, false)
		if err != nil {
			lastErr = err
			continue
		}
		var out []string
		for _, rr := range append(r.Ns, r.Answer...) {
			if ns, ok := rr.(*dns.NS); ok && strings.EqualFold(lowerDot(ns.Header().Name), zone) {
				out = append(out, lowerDot(ns.Ns))
			}
		}
		slices.Sort(out)
		return slices.Compact(out), nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no answer from the parent zone's servers")
	}
	return nil, lastErr
}

func (s *Service) exchanger() Exchanger {
	if s.Exchange != nil {
		return s.Exchange
	}
	return exchange
}

// Check asks the internet about a zone: its delegation, then the zone's
// own records of the main types at the zone's apex, its www and mail names
// and every other name it holds those types for, from the delegated name
// servers (asked directly) and two public resolvers. At most 20 names.
func (s *Service) Check(ctx context.Context, p *auth.Principal, zoneID string) (DNSCheck, error) {
	z, _, err := s.zone(ctx, p, zoneID)
	if err != nil {
		return DNSCheck{}, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return DNSCheck{}, err
	}
	recs, err := store.ZoneRecords(ctx, s.db.R, z.ID)
	if err != nil {
		return DNSCheck{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := DNSCheck{Zone: z.Name, Ours: []string{}, Delegated: []string{}, Records: []RecordCheck{}, CheckedAt: time.Now().UTC()}
	names, err := s.zoneNames(ctx, set, z)
	if err != nil {
		return DNSCheck{}, err
	}
	for _, ns := range names {
		out.Ours = append(out.Ours, lowerDot(ns))
	}
	slices.Sort(out.Ours)
	if d, err := s.delegation(ctx, z.Name); err != nil {
		out.DelegationErr = err.Error()
	} else {
		out.Delegated = d
		out.DelegationOK = slices.Equal(d, out.Ours)
	}

	// The servers asked: the delegated name servers (else ours), then the resolvers.
	type server struct{ name, addr, kind string }
	var servers []server
	nsNames := out.Delegated
	if len(nsNames) == 0 {
		nsNames = out.Ours
	}
	for _, n := range nsNames[:min(len(nsNames), 4)] {
		if addrs, err := s.resolver.LookupHost(ctx, n); err == nil && len(addrs) > 0 {
			servers = append(servers, server{n, addrs[0], "nameserver"})
		} else {
			servers = append(servers, server{n, "", "nameserver"})
		}
	}
	for _, r := range PublicResolvers {
		servers = append(servers, server{r, r, "resolver"})
	}

	// What to compare: the main types this server holds, by name.
	ours := map[[2]string][]string{}
	var keys [][2]string
	for _, r := range recs {
		if !slices.Contains(CheckTypes, r.Type) {
			continue
		}
		k := [2]string{r.Name, r.Type}
		if _, ok := ours[k]; !ok {
			keys = append(keys, k)
		}
		ours[k] = append(ours[k], dnsrr.Normalize(r.Name, r.Type, r.Content))
	}
	slices.SortFunc(keys, func(a, b [2]string) int {
		if c := strings.Compare(a[0], b[0]); c != 0 {
			return c
		}
		return strings.Compare(a[1], b[1])
	})
	keys = keys[:min(len(keys), 20)]

	out.Records = make([]RecordCheck, len(keys))
	var wg sync.WaitGroup
	ex := s.exchanger()
	for i, k := range keys {
		vals := ours[k]
		slices.Sort(vals)
		rc := RecordCheck{Name: k[0], Type: k[1], Ours: slices.Compact(vals), Answers: make([]Answer, len(servers)), OK: true}
		for j, srv := range servers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				a := Answer{Server: srv.name, Kind: srv.kind, Values: []string{}}
				if srv.addr == "" {
					a.Error = "its address does not resolve"
				} else if r, err := ex(ctx, srv.addr, k[0], dns.StringToType[k[1]], srv.kind == "resolver"); err != nil {
					a.Error = err.Error()
				} else if r.Rcode != dns.RcodeSuccess {
					a.Error = dns.RcodeToString[r.Rcode]
				} else {
					a.Values = values(k[0], k[1], r.Answer)
					a.Match = slices.Equal(a.Values, rc.Ours)
				}
				rc.Answers[j] = a
			}()
		}
		wg.Wait()
		for _, a := range rc.Answers {
			rc.OK = rc.OK && a.Match
		}
		out.Records[i] = rc
	}
	return out, nil
}
