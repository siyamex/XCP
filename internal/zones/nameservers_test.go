package zones_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

func (e *env) nameservers(zone string) []string {
	z, _ := e.fake.Zone(zone)
	return z.Nameservers
}

func TestOwnNameservers(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	_, bob := e.account(t, "bob", "other.example")
	id := e.zone(t, alice, a.ID).ID
	e.waitServed(t, "example.com", lacks("ns1 A 192.0.2.10"))

	v, err := e.svc.SetOwnNameservers(ctx, client, alice, id, true)
	own := []string{"ns1.example.com", "ns2.example.com"}
	if err != nil || !v.Own || !slices.Equal(v.Nameservers, own) || v.IPv4 != "192.0.2.10" || v.JobID == "" || len(v.Report) != 2 || v.Report[0].OK {
		t.Fatalf("%+v, %v", v, err)
	}
	// The names have addresses: the domain can be found.
	e.waitServed(t, "example.com", has("ns1 A 192.0.2.10", "ns2 A 192.0.2.10", "ns1 AAAA 2001:db8::10"))
	if got := e.nameservers("example.com"); !slices.Equal(got, own) {
		t.Fatalf("served with %q", got)
	}
	if got := e.nameservers("other.example"); !slices.Equal(got, []string{"ns1.host.example", "ns2.host.example"}) {
		t.Fatalf("another zone changed: %q", got)
	}
	e.hosts["ns1.example.com"] = []string{"192.0.2.10"}
	if v, err = e.svc.Nameservers(ctx, alice, id); err != nil || !v.Report[0].OK || v.Report[1].OK {
		t.Fatalf("%+v, %v", v, err)
	}
	if _, err := e.svc.SetOwnNameservers(ctx, client, bob, id, false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another customer: %v", err)
	}
	if v, err = e.svc.SetOwnNameservers(ctx, client, alice, id, false); err != nil || v.Own || v.Nameservers[0] != "ns1.host.example" {
		t.Fatalf("%+v, %v", v, err)
	}
	e.waitServed(t, "example.com", lacks("ns1 A 192.0.2.10"))
}

// The server's names inside a hosted zone, and ns1 and ns2 of every zone when the server names none.
func TestNameserverNamesHaveAddresses(t *testing.T) {
	e := newEnv(t)
	e.account(t, "host", "host.example")
	e.waitServed(t, "host.example", has("ns1 A 192.0.2.10", "ns2 A 192.0.2.10"))

	set, err := e.svc.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.Nameservers = nil
	if _, _, err := e.svc.SaveSettings(ctx, client, e.admin, set); err != nil {
		t.Fatal(err)
	}
	a, alice := e.account(t, "alice", "example.com")
	e.waitServed(t, "example.com", has("ns1 A 192.0.2.10", "ns2 A 192.0.2.10"))
	// An address the owner gave wins.
	if _, err := e.svc.AddRecord(ctx, client, alice, e.zone(t, alice, a.ID).ID, zones.RecordInput{Name: "ns1", Type: "A", Content: "198.51.100.9"}); err != nil {
		t.Fatal(err)
	}
	e.waitServed(t, "example.com", has("ns1 A 198.51.100.9", "ns2 A 192.0.2.10"))
	e.waitServed(t, "example.com", lacks("ns1 A 192.0.2.10"))
}

func TestResellerNameservers(t *testing.T) {
	e := newEnv(t)
	if err := store.CreateLogin(ctx, e.db.W, &store.Login{ID: "LR1", Username: "res1", Role: store.RoleReseller, PasswordHash: "x", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetResellerLimits(ctx, e.db.W, store.ResellerLimits{LoginID: "LR1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	res := &auth.Principal{Login: &store.Login{ID: "LR1", Role: store.RoleReseller}, Session: &store.Session{}}
	lists, err := e.plans.ListFeatureLists(ctx, res)
	if err != nil || len(lists) == 0 {
		t.Fatal(lists, err)
	}
	pk, err := e.plans.SavePackage(ctx, client, res, "", plans.PackageInput{Name: "R", FeatureListID: lists[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.accts.Create(ctx, client, res, accounts.CreateInput{Username: "brand", Domain: "brand.example", PackageID: pk.ID, Password: pw}); err != nil {
		t.Fatal(err)
	}
	e.waitServed(t, "brand.example", has("www CNAME brand.example."))
	e.account(t, "alice", "example.com")

	names := []string{"ns1.brand.example", "ns2.brand.example"}
	v, err := e.svc.SetResellerNameservers(ctx, client, res, []string{"NS1.Brand.example", "", "ns2.brand.example"})
	if err != nil || !slices.Equal(v.Nameservers, names) || v.ZonesQueued != 1 || len(v.Report) != 2 {
		t.Fatalf("%+v, %v", v, err)
	}
	e.waitServed(t, "brand.example", has("ns1 A 192.0.2.10", "ns2 A 192.0.2.10"))
	if got := e.nameservers("brand.example"); !slices.Equal(got, names) {
		t.Fatalf("served with %q", got)
	}
	if pt, err := e.svc.Pointing(ctx, "LR1"); err != nil || !slices.Equal(pt.Nameservers, names) {
		t.Fatalf("the reseller's order form: %+v, %v", pt, err)
	}
	// The admin's customers keep the server's.
	if pt, err := e.svc.Pointing(ctx, ""); err != nil || pt.Nameservers[0] != "ns1.host.example" {
		t.Fatalf("%+v, %v", pt, err)
	}
	e.waitServed(t, "example.com", has("www CNAME example.com."))
	if got := e.nameservers("example.com"); got[0] != "ns1.host.example" {
		t.Fatalf("the admin's customer: %q", got)
	}
	var ve *validate.Error
	if _, err := e.svc.SetResellerNameservers(ctx, client, res, []string{"not a host"}); !errors.As(err, &ve) || ve.Field != "nameservers" {
		t.Fatalf("%v", err)
	}
	if _, err := e.svc.SetResellerNameservers(ctx, client, e.admin, names); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("an admin: %v", err)
	}
	if v, err = e.svc.SetResellerNameservers(ctx, client, res, nil); err != nil || len(v.Nameservers) != 0 {
		t.Fatalf("%+v, %v", v, err)
	}
	waitFor(t, func() bool { ns := e.nameservers("brand.example"); return len(ns) > 0 && ns[0] == "ns1.host.example" })
}
