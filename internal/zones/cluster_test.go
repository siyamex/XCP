package zones_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

func waitSecondaries(t *testing.T, e *env, zone string, want []string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		z, _ := e.fake.Zone(zone)
		if slices.Equal(z.Secondaries, want) || (len(z.Secondaries) == 0 && len(want) == 0 && z.Name != "") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: secondaries %v, want %v", zone, z.Secondaries, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSecondariesJoinEveryZone(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "clusterer", "cluster.example")
	e.add(t, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "second.example"})
	e.waitServed(t, "cluster.example", func(r []string) bool { return len(r) > 0 })
	e.waitServed(t, "second.example", func(r []string) bool { return len(r) > 0 })
	waitSecondaries(t, e, "cluster.example", nil)
	if z, _ := e.fake.Zone("cluster.example"); len(z.Nameservers) != 2 {
		t.Fatalf("name servers before: %v", z.Nameservers)
	}

	ns := "ns3.example.net"
	c, err := e.svc.AddSecondary(ctx, client, e.admin, zones.SecondaryInput{Name: "Frankfurt", Address: "198.51.100.7", NSName: &ns})
	if err != nil || len(c.Items) != 1 || c.Queued != 2 || !c.Items[0].Enabled || c.Items[0].NSName != ns {
		t.Fatalf("add: %+v %v", c, err)
	}
	two, err := e.svc.AddSecondary(ctx, client, e.admin, zones.SecondaryInput{Name: "Tokyo", Address: "2001:db8::7"})
	if err != nil || len(two.Items) != 2 {
		t.Fatalf("add a second: %+v %v", two, err)
	}
	want := []string{"198.51.100.7", "2001:db8::7"}
	for _, z := range []string{"cluster.example", "second.example"} {
		waitSecondaries(t, e, z, want)
	}
	// The secondary with a name is a name server of every zone, after the server's own.
	for _, z := range []string{"cluster.example", "second.example"} {
		got, _ := e.fake.Zone(z)
		if !slices.Equal(got.Nameservers, []string{"ns1.host.example", "ns2.host.example", ns}) {
			t.Errorf("%s name servers: %v", z, got.Nameservers)
		}
	}
	if set, _ := e.svc.GetSettings(ctx, e.admin); slices.Contains(set.Nameservers, ns) {
		t.Errorf("the cluster's name is saved with the settings: %v", set.Nameservers)
	}

	// Switching one off, then removing the other.
	off := false
	if _, err := e.svc.UpdateSecondary(ctx, client, e.admin, c.Items[0].ID, zones.SecondaryInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	waitSecondaries(t, e, "cluster.example", []string{"2001:db8::7"})
	deadline := time.Now().Add(60 * time.Second)
	for {
		got, _ := e.fake.Zone("cluster.example")
		if len(got.Nameservers) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("name servers with one switched off: %v", got.Nameservers)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := e.svc.DeleteSecondary(ctx, client, e.admin, two.Items[1].ID); err != nil {
		t.Fatal(err)
	}
	waitSecondaries(t, e, "cluster.example", nil)
	if cl, _ := e.svc.Cluster(ctx, e.admin); len(cl.Items) != 1 || cl.Items[0].Enabled || cl.Max != zones.MaxSecondaries || len(cl.PrimaryIPs) == 0 {
		t.Errorf("cluster: %+v", cl)
	}
	// A zone made later has them too.
	on := true
	e.svc.UpdateSecondary(ctx, client, e.admin, c.Items[0].ID, zones.SecondaryInput{Enabled: &on})
	b, _ := e.account(t, "late", "late.example")
	_ = b
	e.waitServed(t, "late.example", func(r []string) bool { return len(r) > 0 })
	waitSecondaries(t, e, "late.example", []string{"198.51.100.7"})
}

func TestSecondariesAreChecked(t *testing.T) {
	e := newEnv(t)
	ns := "ns1.host.example"
	bad := map[string]zones.SecondaryInput{
		"no name":        {Address: "198.51.100.7"},
		"no address":     {Name: "x"},
		"a host name":    {Name: "x", Address: "ns.example.net"},
		"loopback":       {Name: "x", Address: "127.0.0.1"},
		"unspecified":    {Name: "x", Address: "0.0.0.0"},
		"multicast":      {Name: "x", Address: "224.0.0.1"},
		"link local":     {Name: "x", Address: "fe80::1"},
		"a network":      {Name: "x", Address: "198.51.100.0/24"},
		"this server":    {Name: "x", Address: "192.0.2.10"},
		"bad ns name":    {Name: "x", Address: "198.51.100.8", NSName: strPtr("not a host")},
		"no dot ns name": {Name: "x", Address: "198.51.100.8", NSName: strPtr("ns3")},
	}
	for name, in := range bad {
		_, err := e.svc.AddSecondary(ctx, client, e.admin, in)
		var ve *validate.Error
		var c *apperr.Conflict
		if !errors.As(err, &ve) && !errors.As(err, &c) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	if _, err := e.svc.AddSecondary(ctx, client, e.admin, zones.SecondaryInput{Name: "x", Address: "198.51.100.8", NSName: &ns}); err == nil {
		t.Error("a name that is already one of the zones' name servers was accepted")
	}
	good, err := e.svc.AddSecondary(ctx, client, e.admin, zones.SecondaryInput{Name: "One", Address: "198.51.100.9", NSName: strPtr("NS9.Example.Net")})
	if err != nil || good.Items[0].NSName != "ns9.example.net" {
		t.Fatalf("a good one: %+v %v", good, err)
	}
	for name, in := range map[string]zones.SecondaryInput{
		"same name":    {Name: "one", Address: "198.51.100.10"},
		"same address": {Name: "Two", Address: "198.51.100.9"},
		"same ns name": {Name: "Two", Address: "198.51.100.10", NSName: strPtr("ns9.example.net")},
	} {
		var c *apperr.Conflict
		if _, err := e.svc.AddSecondary(ctx, client, e.admin, in); !errors.As(err, &c) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// At most eight.
	var err2 error
	for i := 0; i < zones.MaxSecondaries+1 && err2 == nil; i++ {
		_, err2 = e.svc.AddSecondary(ctx, client, e.admin, zones.SecondaryInput{Name: fmt.Sprintf("s%d", i), Address: fmt.Sprintf("203.0.113.%d", 20+i)})
	}
	var c *apperr.Conflict
	if !errors.As(err2, &c) || c.Code != "limit_reached" {
		t.Errorf("no limit: %v", err2)
	}
	// Customers have none of it.
	_, p := e.account(t, "cust", "cust.example")
	for name, err := range map[string]error{
		"get": func() error { _, err := e.svc.Cluster(ctx, p); return err }(),
		"add": func() error {
			_, err := e.svc.AddSecondary(ctx, client, p, zones.SecondaryInput{Name: "x", Address: "198.51.100.77"})
			return err
		}(),
		"status": func() error { _, err := e.svc.SecondaryStatus(ctx, p, good.Items[0].ID); return err }(),
	} {
		if !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s by a customer: %v", name, err)
		}
	}
}

func TestSecondaryStatusComparesSerials(t *testing.T) {
	e := newEnv(t)
	for i, d := range []string{"in.sync", "behind.zone", "gone.zone", "dead.zone"} {
		e.account(t, fmt.Sprintf("st%d", i), d)
	}
	for _, d := range []string{"in.sync", "behind.zone", "gone.zone", "dead.zone"} {
		e.waitServed(t, d, func(r []string) bool { return len(r) > 0 })
	}
	c, err := e.svc.AddSecondary(ctx, client, e.admin, zones.SecondaryInput{Name: "S", Address: "198.51.100.7"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	asked := map[string]int{}
	e.svc.Exchange = func(_ context.Context, server, name string, qtype uint16, rec bool) (*dns.Msg, error) {
		mu.Lock()
		asked[server]++
		mu.Unlock()
		if qtype != dns.TypeSOA || rec {
			t.Errorf("asked %d for %s (recursion %v)", qtype, name, rec)
		}
		zone := name
		soa := func(serial uint32) *dns.Msg {
			m := new(dns.Msg)
			m.Answer = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: zone + ".", Rrtype: dns.TypeSOA, Class: dns.ClassINET}, Serial: serial}}
			return m
		}
		switch {
		case server == "127.0.0.1":
			return soa(2026121301), nil
		case name == "in.sync":
			return soa(2026121301), nil
		case name == "behind.zone":
			return soa(2026121201), nil
		case name == "gone.zone":
			m := new(dns.Msg)
			m.Rcode = dns.RcodeRefused
			return m, nil
		}
		return nil, errors.New("i/o timeout")
	}
	st, err := e.svc.SecondaryStatus(ctx, e.admin, c.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Zones != 4 || st.InSync != 1 || st.Behind != 1 || st.Missing != 1 || st.Unreachable != 1 || len(st.Items) != 3 || st.Truncated {
		t.Fatalf("status: %+v", st)
	}
	by := map[string]zones.ZoneSync{}
	for _, it := range st.Items {
		by[it.Zone] = it
	}
	if b := by["behind.zone"]; b.State != "behind" || b.PrimarySerial != 2026121301 || b.SecondarySerial != 2026121201 {
		t.Errorf("behind: %+v", b)
	}
	if m := by["gone.zone"]; m.State != "missing" || m.Detail == "" {
		t.Errorf("missing: %+v", m)
	}
	if u := by["dead.zone"]; u.State != "unreachable" {
		t.Errorf("unreachable: %+v", u)
	}
	if asked["198.51.100.7"] != 4 || asked["127.0.0.1"] != 4 {
		t.Errorf("questions: %v", asked)
	}
	if _, err := e.svc.SecondaryStatus(ctx, e.admin, "nope"); err == nil {
		t.Error("an unknown secondary")
	}
}

func strPtr(s string) *string { return &s }
