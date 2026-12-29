package zones_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

func callFrom(ip string) auth.Client { return auth.Client{IP: ip, RequestID: "r"} }

func (e *env) ddnsHost(t *testing.T, p *auth.Principal, accountID, zoneID, name string) zones.DDNSCreated {
	t.Helper()
	h, err := e.svc.CreateDDNS(ctx, client, p, accountID, zones.DDNSNew{ZoneID: zoneID, Name: name})
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return h
}

func TestDDNSLifecycle(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	z := e.zone(t, alice, a.ID)

	h := e.ddnsHost(t, alice, a.ID, z.ID, "Home")
	if !strings.HasPrefix(h.Token, "xddns_") || len(h.Token) < 40 || h.Name != "home" || h.FQDN != "home.example.com" || h.TTL != 120 || !h.Enabled {
		t.Fatalf("%+v", h)
	}
	// The list never has the token, and the database only a hash.
	list, err := e.svc.ListDDNS(ctx, alice, a.ID)
	if err != nil || len(list) != 1 || list[0].ID != h.ID || strings.Contains(fmt.Sprintf("%+v", list), h.Token) {
		t.Fatalf("%+v %v", list, err)
	}
	var stored string
	if err := e.db.R.QueryRowContext(ctx, `SELECT token_hash FROM ddns_hosts WHERE id = ?`, h.ID).Scan(&stored); err != nil || stored == h.Token || strings.Contains(stored, "xddns_") || len(stored) != 64 {
		t.Fatalf("stored %q %v", stored, err)
	}

	// The first update adds the record, the same address changes nothing, a new one replaces it.
	home := callFrom("198.51.100.7")
	res, err := e.svc.DDNSUpdate(ctx, home, h.Token, []string{"198.51.100.7"})
	if err != nil || !res.Changed || !slices.Equal(res.Addresses, []string{"198.51.100.7"}) {
		t.Fatalf("%+v %v", res, err)
	}
	e.waitServed(t, "example.com", has("home A 198.51.100.7"))
	jobsBefore := e.countJobs(t)
	if res, err = e.svc.DDNSUpdate(ctx, home, h.Token, []string{"198.51.100.7"}); err != nil || res.Changed {
		t.Fatalf("the same address: %+v %v", res, err)
	}
	if e.countJobs(t) != jobsBefore {
		t.Error("an update that changes nothing queued a job")
	}
	if res, err = e.svc.DDNSUpdate(ctx, callFrom("203.0.113.9"), h.Token, []string{"203.0.113.9"}); err != nil || !res.Changed {
		t.Fatalf("%+v %v", res, err)
	}
	got := e.waitServed(t, "example.com", has("home A 203.0.113.9"))
	if n := countPrefix(got, "home A "); n != 1 {
		t.Errorf("%d A records for home: %v", n, got)
	}
	// IPv6 next to it; an IPv4 address written as IPv6 is IPv4.
	if res, err = e.svc.DDNSUpdate(ctx, home, h.Token, []string{"2001:db8::7"}); err != nil || !res.Changed || !slices.Equal(res.Addresses, []string{"203.0.113.9", "2001:db8::7"}) {
		t.Fatalf("%+v %v", res, err)
	}
	e.waitServed(t, "example.com", has("home A 203.0.113.9", "home AAAA 2001:db8::7"))
	if res, err = e.svc.DDNSUpdate(ctx, home, h.Token, []string{"::ffff:192.0.2.77"}); err != nil || !slices.Contains(res.Addresses, "192.0.2.77") {
		t.Fatalf("%+v %v", res, err)
	}
	both, err := e.svc.ListDDNS(ctx, alice, a.ID)
	if err != nil || both[0].IP4 != "192.0.2.77" || both[0].IP6 != "2001:db8::7" || both[0].LastSource != "198.51.100.7" || both[0].LastUpdateAt == nil {
		t.Fatalf("%+v %v", both, err)
	}
	// The zone's own mail and web records are untouched.
	if served := e.served("example.com"); !slices.ContainsFunc(served, func(l string) bool { return strings.HasPrefix(l, "@ MX ") }) {
		t.Errorf("the zone lost its mail records: %v", served)
	}
}

func countPrefix(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func (e *env) countJobs(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDDNSRefusesBadAddresses(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	h := e.ddnsHost(t, alice, a.ID, e.zone(t, alice, a.ID).ID, "home")
	var ve *validate.Error
	for _, bad := range []string{"", "nope", "127.0.0.1", "0.0.0.0", "::1", "::", "224.0.0.1", "ff02::1", "fe80::1", "169.254.1.1", "1.2.3.4/24", "198.51.100.7 ", "999.1.1.1"} {
		_, err := e.svc.DDNSUpdate(ctx, callFrom("198.51.100.7"), h.Token, []string{bad})
		if bad == "198.51.100.7 " {
			if err != nil {
				t.Errorf("trailing space: %v", err) // trimmed, like any pasted address
			}
			continue
		}
		if !errors.As(err, &ve) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("198.51.100.7"), h.Token, nil); !errors.As(err, &ve) {
		t.Errorf("no address: %v", err)
	}
}

func TestDDNSTokens(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	z := e.zone(t, alice, a.ID)
	h := e.ddnsHost(t, alice, a.ID, z.ID, "home")
	other := e.ddnsHost(t, alice, a.ID, z.ID, "cam")
	ip := []string{"198.51.100.7"}

	// A wrong token, or none, is the same refusal; a token of another host is that host's.
	for _, tok := range []string{"", "xddns_nope", h.Token + "x", strings.ToUpper(h.Token)} {
		if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.1"), tok, ip); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("token %q: %v", tok, err)
		}
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.1"), other.Token, ip); err != nil {
		t.Fatal(err)
	}
	e.waitServed(t, "example.com", has("cam A 198.51.100.7")) // only cam's record, not home's
	if served := e.served("example.com"); slices.ContainsFunc(served, func(l string) bool { return strings.HasPrefix(l, "home A") }) {
		t.Errorf("another host's token set home: %v", served)
	}

	// A new token ends the old one at once.
	renewed, err := e.svc.RenewDDNSToken(ctx, client, alice, h.ID)
	if err != nil || renewed.Token == h.Token {
		t.Fatalf("%+v %v", renewed, err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.2"), h.Token, ip); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("the old token: %v", err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.2"), renewed.Token, ip); err != nil {
		t.Errorf("the new token: %v", err)
	}

	// Switched off it is refused; on again it works.
	off := false
	if _, err := e.svc.ChangeDDNS(ctx, client, alice, h.ID, zones.DDNSChange{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.2"), renewed.Token, []string{"198.51.100.8"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("switched off: %v", err)
	}
	on := true
	if _, err := e.svc.ChangeDDNS(ctx, client, alice, h.ID, zones.DDNSChange{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.2"), renewed.Token, []string{"198.51.100.8"}); err != nil {
		t.Errorf("switched on: %v", err)
	}

	// Deleting the host ends its token and leaves the record as it was.
	if err := e.svc.DeleteDDNS(ctx, client, alice, h.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.2"), renewed.Token, ip); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("deleted: %v", err)
	}
	e.waitServed(t, "example.com", has("home A 198.51.100.8"))
}

// Wrong tokens are counted per caller address: after enough of them even the
// right token is refused from that address, and another address is not affected.
func TestDDNSLockout(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	h := e.ddnsHost(t, alice, a.ID, e.zone(t, alice, a.ID).ID, "home")
	guesser := callFrom("203.0.113.66")
	for range 20 {
		_, _ = e.svc.DDNSUpdate(ctx, guesser, "xddns_wrong", []string{"198.51.100.7"})
	}
	var rl *auth.RateLimitedError
	if _, err := e.svc.DDNSUpdate(ctx, guesser, h.Token, []string{"198.51.100.7"}); !errors.As(err, &rl) {
		t.Errorf("the right token after 20 wrong ones: %v", err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("198.51.100.7"), h.Token, []string{"198.51.100.7"}); err != nil {
		t.Errorf("another address: %v", err)
	}
}

func TestDDNSChangesAreSlowedDown(t *testing.T) {
	e := newEnv(t) // the default ten seconds
	a, alice := e.account(t, "alice", "example.com")
	h := e.ddnsHost(t, alice, a.ID, e.zone(t, alice, a.ID).ID, "home")
	c := callFrom("198.51.100.7")
	if _, err := e.svc.DDNSUpdate(ctx, c, h.Token, []string{"198.51.100.7"}); err != nil {
		t.Fatal(err)
	}
	var rl *auth.RateLimitedError
	if _, err := e.svc.DDNSUpdate(ctx, c, h.Token, []string{"198.51.100.8"}); !errors.As(err, &rl) {
		t.Errorf("a second change at once: %v", err)
	}
	if res, err := e.svc.DDNSUpdate(ctx, c, h.Token, []string{"198.51.100.7"}); err != nil || res.Changed {
		t.Errorf("the same address again is not a change: %+v %v", res, err)
	}
}

func TestDDNSNames(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	b, bob := e.account(t, "bob", "example.org")
	z := e.zone(t, alice, a.ID)
	zb := e.zone(t, bob, b.ID)

	add := func(name, typ, content string) {
		if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, zones.RecordInput{Name: name, Type: typ, Content: content}); err != nil {
			t.Fatalf("%s %s: %v", name, typ, err)
		}
	}
	add("www2", "CNAME", "example.com.")
	add("rr", "A", "192.0.2.1")
	add("rr", "A", "192.0.2.2")
	add("mine", "A", "192.0.2.50")
	for name, want := range map[string]string{"www2": "other_records", "rr": "several_records"} {
		if _, err := e.svc.CreateDDNS(ctx, client, alice, a.ID, zones.DDNSNew{ZoneID: z.ID, Name: name}); !conflict(err, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var ve *validate.Error
	for name, in := range map[string]zones.DDNSNew{
		"a wildcard":  {ZoneID: z.ID, Name: "*"},
		"a bad name":  {ZoneID: z.ID, Name: "a b"},
		"a low ttl":   {ZoneID: z.ID, Name: "x", TTL: 5},
		"a high ttl":  {ZoneID: z.ID, Name: "x", TTL: 99999},
		"a long name": {ZoneID: z.ID, Name: strings.Repeat("a", 70)},
	} {
		if _, err := e.svc.CreateDDNS(ctx, client, alice, a.ID, in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A host takes over the one address record the name has.
	h := e.ddnsHost(t, alice, a.ID, z.ID, "mine")
	if res, err := e.svc.DDNSUpdate(ctx, client, h.Token, []string{"192.0.2.50"}); err != nil || res.Changed {
		t.Fatalf("adopting: %+v %v", res, err)
	}
	if res, err := e.svc.DDNSUpdate(ctx, client, h.Token, []string{"192.0.2.51"}); err != nil || !res.Changed {
		t.Fatalf("%+v %v", res, err)
	}
	got := e.waitServed(t, "example.com", has("mine A 192.0.2.51"))
	if countPrefix(got, "mine A ") != 1 {
		t.Errorf("the old record stayed: %v", got)
	}
	if _, err := e.svc.CreateDDNS(ctx, client, alice, a.ID, zones.DDNSNew{ZoneID: z.ID, Name: "mine"}); !conflict(err, "ddns_exists") {
		t.Errorf("twice: %v", err)
	}

	// Nothing of another account.
	if _, err := e.svc.CreateDDNS(ctx, client, alice, a.ID, zones.DDNSNew{ZoneID: zb.ID, Name: "x"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account's zone: %v", err)
	}
	if _, err := e.svc.ListDDNS(ctx, bob, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("list: %v", err)
	}
	off := false
	if _, err := e.svc.ChangeDDNS(ctx, client, bob, h.ID, zones.DDNSChange{Enabled: &off}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("change: %v", err)
	}
	if _, err := e.svc.RenewDDNSToken(ctx, client, bob, h.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("renew: %v", err)
	}
	if err := e.svc.DeleteDDNS(ctx, client, bob, h.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete: %v", err)
	}

	// At most 20 per account.
	for i := range zones.MaxDDNSHosts - 1 {
		if _, err := e.svc.CreateDDNS(ctx, client, alice, a.ID, zones.DDNSNew{ZoneID: z.ID, Name: fmt.Sprintf("h%d", i)}); err != nil {
			t.Fatalf("host %d: %v", i, err)
		}
	}
	if _, err := e.svc.CreateDDNS(ctx, client, alice, a.ID, zones.DDNSNew{ZoneID: z.ID, Name: "onetoomany"}); !conflict(err, "too_many") {
		t.Errorf("the 21st: %v", err)
	}
}

func TestDDNSSuspendedAccount(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	h := e.ddnsHost(t, alice, a.ID, e.zone(t, alice, a.ID).ID, "home")
	if err := e.db.SetAccountStatus(ctx, a.ID, store.AccountSuspended, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DDNSUpdate(ctx, client, h.Token, []string{"198.51.100.7"}); !conflict(err, "bad_status") {
		t.Errorf("suspended: %v", err)
	}
}

// Two updates for one host at the same moment still leave one record.
func TestDDNSConcurrentUpdates(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	h := e.ddnsHost(t, alice, a.ID, e.zone(t, alice, a.ID).ID, "home")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = e.svc.DDNSUpdate(ctx, client, h.Token, []string{fmt.Sprintf("198.51.100.%d", 10+i)})
		}()
	}
	wg.Wait()
	got := e.waitServed(t, "example.com", func(l []string) bool { return countPrefix(l, "home A ") >= 1 })
	time.Sleep(100 * time.Millisecond)
	if n := countPrefix(e.served("example.com"), "home A "); n != 1 {
		t.Errorf("%d A records for home after 8 updates at once: %v", n, got)
	}
	recs, err := store.ZoneRecords(ctx, e.db.R, e.zone(t, alice, a.ID).ID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range recs {
		if r.Name == "home.example.com" && r.Type == "A" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d A records in the database", n)
	}
}

func TestDDNSHistoryAndHostname(t *testing.T) {
	zones.SetDDNSInterval(0)
	t.Cleanup(func() { zones.SetDDNSInterval(10 * time.Second) })
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	z := e.zone(t, alice, a.ID)
	h := e.ddnsHost(t, alice, a.ID, z.ID, "home")

	// Another host name is refused and changes nothing; this one, in any case, works.
	if _, err := e.svc.DDNSUpdateFor(ctx, callFrom("198.51.100.7"), h.Token, "cam.example.com", []string{"198.51.100.7"}); !errors.Is(err, zones.ErrDDNSHostname) {
		t.Fatalf("other host: %v", err)
	}
	if res, err := e.svc.DDNSUpdateFor(ctx, callFrom("198.51.100.7"), h.Token, "HOME.example.com.", []string{"198.51.100.7"}); err != nil || !res.Changed {
		t.Fatalf("%+v %v", res, err)
	}
	// Only changes are kept, newest first, with where they came from.
	_, _ = e.svc.DDNSUpdate(ctx, callFrom("198.51.100.7"), h.Token, []string{"198.51.100.7"})
	if _, err := e.svc.DDNSUpdate(ctx, callFrom("203.0.113.9"), h.Token, []string{"203.0.113.9"}); err != nil {
		t.Fatal(err)
	}
	l, err := e.svc.DDNSHistory(ctx, alice, h.ID)
	if err != nil || len(l) != 2 || l[0].IP4 != "203.0.113.9" || l[0].Source != "203.0.113.9" || l[1].IP4 != "198.51.100.7" {
		t.Fatalf("%+v %v", l, err)
	}
	// Someone else's host is not found.
	_, bob := e.account(t, "bob", "example.org")
	if _, err := e.svc.DDNSHistory(ctx, bob, h.ID); err == nil {
		t.Fatal("bob read alice's history")
	}
	// The newest 50 are kept.
	for i := range 55 {
		if err := store.AddDDNSUpdate(ctx, e.db.W, h.ID, fmt.Sprintf("192.0.2.%d", i), "", "x", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if l, _ = e.svc.DDNSHistory(ctx, alice, h.ID); len(l) != 50 || l[0].IP4 != "192.0.2.54" {
		t.Fatalf("%d %+v", len(l), l[0])
	}
}
