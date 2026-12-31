package zones_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/dnsrr"
)

func TestACMEChallenge(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "alice", "example.com")
	e.waitServed(t, "example.com", func(l []string) bool { return len(l) > 0 })
	// The fake DNS answers from what the fake agent serves.
	e.svc.LookupTXT = func(_ context.Context, name string) ([]string, error) {
		z, _ := e.fake.Zone("example.com")
		var out []string
		for _, r := range z.Records {
			if r.Name == name && r.Type == "TXT" {
				out = append(out, dnsrr.Plain("TXT", r.Content))
			}
		}
		return out, nil
	}
	if !e.svc.HostsZone(ctx, "*.example.com") || e.svc.HostsZone(ctx, "*.elsewhere.example") {
		t.Error("HostsZone")
	}
	if err := e.svc.ACMEPresent(ctx, "*.example.com", "token-value-1"); err != nil {
		t.Fatal(err)
	}
	got := e.served("example.com")
	if !slices.ContainsFunc(got, func(l string) bool {
		return strings.HasPrefix(l, "_acme-challenge TXT") && strings.Contains(l, "token-value-1")
	}) {
		t.Errorf("served: %q", got)
	}
	if err := e.svc.ACMECleanUp(ctx, "*.example.com", "token-value-1"); err != nil {
		t.Fatal(err)
	}
	e.waitServed(t, "example.com", func(l []string) bool {
		return !slices.ContainsFunc(l, func(x string) bool { return strings.Contains(x, "_acme-challenge") })
	})
	if err := e.svc.ACMEPresent(ctx, "*.elsewhere.example", "x"); err == nil {
		t.Error("a zone not hosted here")
	}
	_ = a
}

func TestDNSSECSetting(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice", "example.com")
	z := e.zone(t, user, a.ID)
	if st, err := e.svc.DNSSEC(ctx, user, z.ID); err != nil || st.Enabled || len(st.Keys) != 0 {
		t.Fatalf("off: %+v %v", st, err)
	}
	st, err := e.svc.SetDNSSEC(ctx, client, user, z.ID, true)
	if err != nil || !st.Enabled || st.JobID == "" {
		t.Fatalf("on: %+v %v", st, err)
	}
	var keys []string
	for range 6000 {
		got, _ := e.svc.DNSSEC(ctx, user, z.ID)
		if len(got.Keys) == 1 {
			keys = got.Keys[0].DS
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "example.com. IN DS ") {
		t.Errorf("DS: %v", keys)
	}
	if got, _ := e.svc.Get(ctx, user, z.ID); !got.DNSSEC {
		t.Error("the zone does not say it is signed")
	}
	_, other := e.account(t, "bob", "bob.example")
	if _, err := e.svc.SetDNSSEC(ctx, client, other, z.ID, false); err == nil {
		t.Error("another customer changed it")
	}
}
