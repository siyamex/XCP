package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/dnsrr"
)

// fakePDNS is a small in-memory PowerDNS API.
type fakePDNS struct {
	mu        sync.Mutex
	zones     map[string]map[rrKey]pdnsRRset
	patches   [][]pdnsRRset
	keys      map[string][]pdnsKey
	rectified int
	kinds     map[string]string
	meta      map[string]map[string][]string
	notifies  int
}

func (f *fakePDNS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-API-Key") != "secret-key" {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	const base = "/api/v1/servers/localhost/zones"
	name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, base), "/")
	if strings.HasPrefix(r.URL.Path, "/api/v1/servers/localhost/cache/flush") {
		w.Write([]byte(`{"count":1}`))
		return
	}
	if z, rest, ok := strings.Cut(name, "/"); ok {
		f.keyCall(w, r, z, rest)
		return
	}
	zone, ok := f.zones[name]
	switch {
	case r.Method == http.MethodPost && name == "":
		var z pdnsZone
		json.NewDecoder(r.Body).Decode(&z)
		if z.SOAEditAPI == nil || *z.SOAEditAPI != "" {
			http.Error(w, `{"error":"want soa_edit_api off"}`, http.StatusBadRequest)
			return
		}
		f.zones[z.Name] = map[rrKey]pdnsRRset{}
		for _, rs := range z.RRsets {
			rs.ChangeType = ""
			f.zones[z.Name][rrKey{rs.Name, rs.Type}] = rs
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte("{}"))
	case !ok:
		http.Error(w, `{"error":"Could not find domain '`+name+`'"}`, http.StatusNotFound)
	case r.Method == http.MethodPut:
		var z pdnsZone
		json.NewDecoder(r.Body).Decode(&z)
		if f.kinds == nil {
			f.kinds = map[string]string{}
		}
		f.kinds[name] = z.Kind
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet:
		z := pdnsZone{Name: name, Kind: f.kinds[name]}
		if z.Kind == "" {
			z.Kind = "Native"
		}
		for _, rs := range zone {
			z.RRsets = append(z.RRsets, rs)
		}
		json.NewEncoder(w).Encode(z)
	case r.Method == http.MethodPatch:
		var z pdnsZone
		json.NewDecoder(r.Body).Decode(&z)
		f.patches = append(f.patches, z.RRsets)
		for _, rs := range z.RRsets {
			k := rrKey{rs.Name, rs.Type}
			if rs.ChangeType == "DELETE" {
				delete(zone, k)
			} else {
				rs.ChangeType = ""
				zone[k] = rs
			}
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodDelete:
		delete(f.zones, name)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *fakePDNS) contents(zone, name, typ string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.zones[zone][rrKey{name, typ}].Records {
		out = append(out, r.Content)
	}
	return out
}

func newDNS(t *testing.T) (*DNS, *fakePDNS) {
	t.Helper()
	f := &fakePDNS{zones: map[string]map[rrKey]pdnsRRset{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	key := filepath.Join(t.TempDir(), "pdns-api-key")
	if err := os.WriteFile(key, []byte("secret-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	return &DNS{URL: srv.URL, KeyFile: key, Now: func() time.Time { return day }}, f
}

func testZone() Zone {
	rec := func(name, typ, content string) dnsrr.Record {
		return dnsrr.Record{Name: name, Type: typ, TTL: 3600, Content: content}
	}
	return Zone{
		Name: "example.com", Nameservers: []string{"ns1.host.net", "ns2.host.net"}, Hostmaster: "hostmaster.example.com",
		Records: []dnsrr.Record{
			rec("example.com", "A", "192.0.2.10"),
			rec("www.example.com", "CNAME", "example.com."),
			rec("example.com", "MX", "10 mail.example.com."),
			rec("example.com", "TXT", `"v=spf1 a mx ~all"`),
		},
	}
}

func TestDNSApplyCreatesThenChangesOnlyTheDifference(t *testing.T) {
	d, f := newDNS(t)
	z := testZone()
	if changed, err := d.Apply(ctx, z); err != nil || !changed {
		t.Fatalf("create: changed=%v err=%v", changed, err)
	}
	if got := f.contents("example.com.", "example.com.", "SOA"); len(got) != 1 || got[0] != "ns1.host.net. hostmaster.example.com. 2026102801 10800 3600 604800 3600" {
		t.Fatalf("SOA = %q", got)
	}
	if got := f.contents("example.com.", "example.com.", "NS"); !slices.Equal(got, []string{"ns1.host.net.", "ns2.host.net."}) {
		t.Fatalf("NS = %q", got)
	}

	if changed, err := d.Apply(ctx, z); err != nil || changed || len(f.patches) != 0 {
		t.Fatalf("unchanged zone: changed=%v err=%v patches=%v", changed, err, f.patches)
	}

	if differs, err := d.Differs(ctx, z); err != nil || differs {
		t.Fatalf("same zone differs=%v err=%v", differs, err)
	}

	// One more A record, the CNAME gone: only those RRsets and the SOA change.
	z.Records = append(z.Records[:1], z.Records[2:]...)
	z.Records = append(z.Records, dnsrr.Record{Name: "example.com", Type: "A", TTL: 300, Content: "192.0.2.11"})
	if differs, err := d.Differs(ctx, z); err != nil || !differs || len(f.patches) != 0 {
		t.Fatalf("a dry run: differs=%v err=%v patches=%v", differs, err, f.patches)
	}
	if changed, err := d.Apply(ctx, z); err != nil || !changed {
		t.Fatalf("change: changed=%v err=%v", changed, err)
	}
	var kinds []string
	for _, rs := range f.patches[0] {
		kinds = append(kinds, rs.ChangeType+" "+rs.Name+" "+rs.Type)
	}
	if !slices.Equal(kinds, []string{"REPLACE example.com. A", "REPLACE example.com. SOA", "DELETE www.example.com. CNAME"}) {
		t.Fatalf("patch = %q", kinds)
	}
	if a := f.zones["example.com."][rrKey{"example.com.", "A"}]; a.TTL != 300 || len(a.Records) != 2 {
		t.Fatalf("A RRset = %+v (one TTL per RRset: the smallest)", a)
	}
	if got := f.contents("example.com.", "example.com.", "SOA"); !strings.Contains(got[0], " 2026102802 ") {
		t.Fatalf("serial not raised: %q", got)
	}

	// New name servers change the NS RRset and the SOA.
	z.Nameservers = []string{"ns9.host.net"}
	if changed, err := d.Apply(ctx, z); err != nil || !changed {
		t.Fatal(err)
	}
	if got := f.contents("example.com.", "example.com.", "SOA"); !strings.HasPrefix(got[0], "ns9.host.net. ") || !strings.Contains(got[0], " 2026102803 ") {
		t.Fatalf("SOA after NS change = %q", got)
	}

	if ok, err := d.Delete(ctx, "example.com"); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if ok, err := d.Delete(ctx, "example.com"); err != nil || ok {
		t.Fatalf("delete again: %v %v", ok, err)
	}
	if differs, err := d.Differs(ctx, z); err != nil || !differs {
		t.Fatalf("a zone PowerDNS does not have: differs=%v err=%v", differs, err)
	}
	if _, ok := f.zones["example.com."]; ok {
		t.Fatal("a dry run made the zone")
	}
}

func TestDNSRefusals(t *testing.T) {
	d, _ := newDNS(t)
	bad := testZone()
	bad.Records = append(bad.Records, dnsrr.Record{Name: "www.example.com", Type: "A", TTL: 3600, Content: "192.0.2.1"})
	if _, err := d.Apply(ctx, bad); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("CNAME next to A: %v", err)
	}
	noNS := testZone()
	noNS.Nameservers = nil
	if _, err := d.Apply(ctx, noNS); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("no name servers: %v", err)
	}
	if _, err := d.Delete(ctx, "Example.com"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unnormalised delete: %v", err)
	}
	d.KeyFile = filepath.Join(t.TempDir(), "missing")
	if _, err := d.Apply(ctx, testZone()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("no API key: %v", err)
	}
}

func (f *fakePDNS) keyCall(w http.ResponseWriter, r *http.Request, zone, rest string) {
	if _, ok := f.zones[zone]; !ok {
		http.Error(w, `{"error":"Could not find domain"}`, http.StatusNotFound)
		return
	}
	if f.keys == nil {
		f.keys = map[string][]pdnsKey{}
	}
	switch {
	case rest == "notify" && r.Method == http.MethodPut:
		f.notifies++
		w.Write([]byte(`{"result":"Notification queued"}`))
	case rest == "metadata" && r.Method == http.MethodGet:
		var out []pdnsMeta
		for k, v := range f.meta[zone] {
			out = append(out, pdnsMeta{Kind: k, Metadata: v})
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(rest, "metadata/") && r.Method == http.MethodPut:
		var m pdnsMeta
		json.NewDecoder(r.Body).Decode(&m)
		if f.meta == nil {
			f.meta = map[string]map[string][]string{}
		}
		if f.meta[zone] == nil {
			f.meta[zone] = map[string][]string{}
		}
		f.meta[zone][strings.TrimPrefix(rest, "metadata/")] = m.Metadata
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{}"))
	case strings.HasPrefix(rest, "metadata/") && r.Method == http.MethodDelete:
		delete(f.meta[zone], strings.TrimPrefix(rest, "metadata/"))
		w.WriteHeader(http.StatusNoContent)
	case rest == "rectify" && r.Method == http.MethodPut:
		f.rectified++
		w.Write([]byte(`{"result":"Rectified"}`))
	case rest == "cryptokeys" && r.Method == http.MethodGet:
		json.NewEncoder(w).Encode(f.keys[zone])
	case rest == "cryptokeys" && r.Method == http.MethodPost:
		var k pdnsKey
		json.NewDecoder(r.Body).Decode(&k)
		k.ID = len(f.keys[zone]) + 1
		k.DNSKey = "257 3 13 AAAA"
		k.DS = []string{"12345 13 1 abcd", "12345 13 2 deadbeef", "12345 13 4 cafe"}
		f.keys[zone] = append(f.keys[zone], k)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(k)
	case strings.HasPrefix(rest, "cryptokeys/") && r.Method == http.MethodDelete:
		f.keys[zone] = nil
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unexpected", http.StatusBadRequest)
	}
}

func TestDNSSEC(t *testing.T) {
	d, f := newDNS(t)
	ctx := context.Background()
	z := testZone()
	z.DNSSEC = true
	if _, err := d.Apply(ctx, z); err != nil {
		t.Fatal(err)
	}
	ks, err := d.DNSSECKeys(ctx, "example.com")
	if err != nil || len(ks) != 1 || ks[0].Algorithm != DNSSECAlgorithm || ks[0].Type != "csk" || len(ks[0].DS) != 1 ||
		ks[0].DS[0] != "example.com. IN DS 12345 13 2 deadbeef" || f.rectified != 1 {
		t.Fatalf("on: %+v %v (rectified %d)", ks, err, f.rectified)
	}
	if changed, _ := d.Apply(ctx, z); changed {
		t.Error("a second apply changed something")
	}
	z.DNSSEC = false
	if changed, err := d.Apply(ctx, z); err != nil || !changed {
		t.Fatalf("off: %v %v", changed, err)
	}
	if ks, _ := d.DNSSECKeys(ctx, "example.com"); len(ks) != 0 {
		t.Errorf("keys left: %+v", ks)
	}
}

func TestDNSClusterFollowsTheSecondaries(t *testing.T) {
	d, f := newDNS(t)
	z := testZone()
	ctx := context.Background()
	if _, err := d.Apply(ctx, z); err != nil {
		t.Fatal(err)
	}
	if f.kinds[fqdn(z.Name)] != "" && f.kinds[fqdn(z.Name)] != "Native" || len(f.meta[fqdn(z.Name)]) != 0 || f.notifies != 0 {
		t.Fatalf("a zone without secondaries is not native: %v %v", f.kinds, f.meta)
	}
	if ch, err := d.Differs(ctx, z); err != nil || ch {
		t.Fatalf("native zone differs: %v %v", ch, err)
	}
	// Two secondaries: Master, told of changes, allowed to transfer.
	z.Secondaries = []string{"198.51.100.7", "2001:db8::7"}
	if ch, err := d.Differs(ctx, z); err != nil || !ch {
		t.Fatalf("a zone that needs secondaries does not differ: %v %v", ch, err)
	}
	if ch, err := d.Apply(ctx, z); err != nil || !ch {
		t.Fatalf("apply: %v %v", ch, err)
	}
	name := fqdn(z.Name)
	want := []string{"198.51.100.7", "2001:db8::7"}
	if f.kinds[name] != "Master" || !slices.Equal(f.meta[name]["ALSO-NOTIFY"], want) || !slices.Equal(f.meta[name]["ALLOW-AXFR-FROM"], want) || f.notifies != 1 {
		t.Errorf("after applying: kind=%q meta=%v notifies=%d", f.kinds[name], f.meta[name], f.notifies)
	}
	// Nothing changed: nothing is done, and nobody is notified again.
	if ch, err := d.Apply(ctx, z); err != nil || ch || f.notifies != 1 {
		t.Errorf("a second apply: %v %v notifies=%d", ch, err, f.notifies)
	}
	if ch, err := d.Differs(ctx, z); err != nil || ch {
		t.Errorf("a zone as asked differs: %v %v", ch, err)
	}
	// A record changes: the secondaries are told of the new serial.
	z.Records = append(z.Records, dnsrr.Record{Name: "new." + z.Name, Type: "A", TTL: 300, Content: "192.0.2.99"})
	if _, err := d.Apply(ctx, z); err != nil || f.notifies != 2 {
		t.Errorf("a changed record: %v notifies=%d", err, f.notifies)
	}
	// One goes: the list is the new one.
	z.Secondaries = []string{"198.51.100.7"}
	if _, err := d.Apply(ctx, z); err != nil || !slices.Equal(f.meta[name]["ALLOW-AXFR-FROM"], []string{"198.51.100.7"}) || f.kinds[name] != "Master" {
		t.Errorf("one removed: %v %v %q", err, f.meta[name], f.kinds[name])
	}
	// None left: native again, no metadata.
	z.Secondaries = nil
	if _, err := d.Apply(ctx, z); err != nil || f.kinds[name] != "Native" || len(f.meta[name]) != 0 {
		t.Errorf("none left: %v kind=%q meta=%v", err, f.kinds[name], f.meta[name])
	}
	if ch, _ := d.Differs(ctx, z); ch {
		t.Error("differs after going native")
	}
}

func TestSecondariesAreChecked(t *testing.T) {
	for name, in := range map[string][]string{
		"not an address": {"ns.example.net"}, "loopback": {"127.0.0.1"}, "unspecified": {"0.0.0.0"}, "multicast": {"224.0.0.1"},
		"twice": {"198.51.100.7", "198.51.100.7"}, "a network": {"198.51.100.0/24"}, "padded": {" 198.51.100.7"},
		"too many": {"198.51.100.1", "198.51.100.2", "198.51.100.3", "198.51.100.4", "198.51.100.5", "198.51.100.6", "198.51.100.7", "198.51.100.8", "198.51.100.9"},
	} {
		if err := CheckSecondaries(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := CheckSecondaries([]string{"198.51.100.7", "2001:db8::7", "10.0.0.5"}); err != nil {
		t.Errorf("good addresses refused: %v", err)
	}
	z := testZone()
	z.Secondaries = []string{"nope"}
	if err := CheckZone(z); err == nil {
		t.Error("a zone with a bad secondary was accepted")
	}
}
