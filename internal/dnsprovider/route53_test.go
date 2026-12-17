package dnsprovider

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// AWS's own test vector for Signature Version 4 ("get-vanilla" of the signing test suite).
func TestSigV4MatchesAWSTestVector(t *testing.T) {
	u, _ := url.Parse("https://example.amazonaws.com/")
	at := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	h := sigV4("AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service", "GET", u, nil, at)
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := h.Get("Authorization"); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	if h.Get("X-Amz-Date") != "20150830T123600Z" {
		t.Fatal(h.Get("X-Amz-Date"))
	}
}

type fakeSet struct {
	Name, Type, Ident string
	TTL               int
	Values            []string
}

// fakeR53 is a small Route 53: hosted zones with record sets, the rules the backend relies on (a weighted set cannot sit next to a plain one, a DELETE
// must describe the set exactly) and its own check of the request signature.
type fakeR53 struct {
	mu     sync.Mutex
	secret string
	zones  map[string][]fakeSet
	names  map[string]string
	bad    int // requests that were not signed correctly
	page   int
	calls  []string
}

func newFakeR53(t *testing.T) (*fakeR53, *Route53) {
	f := &fakeR53{secret: "SECRET", zones: map[string][]fakeSet{}, names: map[string]string{}, page: 2}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := NewRoute53At("AKID:SECRET", srv.URL)
	return f, c
}

func (f *fakeR53) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	u := *r.URL
	u.Scheme, u.Host = "http", r.Host
	want := sigV4("AKID", f.secret, "us-east-1", "route53", r.Method, &u, body, mustDate(r.Header.Get("X-Amz-Date")))
	if r.Header.Get("Authorization") != want.Get("Authorization") {
		f.bad++
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `<ErrorResponse><Error><Code>SignatureDoesNotMatch</Code><Message>bad signature</Message></Error></ErrorResponse>`)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/2013-04-01/")
	f.calls = append(f.calls, r.Method+" "+p)
	fail := func(code, msg string) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `<ErrorResponse><Error><Code>%s</Code><Message>%s</Message></Error></ErrorResponse>`, code, msg)
	}
	switch {
	case r.Method == "GET" && p == "hostedzone":
		io.WriteString(w, `<ListHostedZonesResponse><HostedZones></HostedZones></ListHostedZonesResponse>`)
	case r.Method == "GET" && p == "hostedzonesbyname":
		dns := r.URL.Query().Get("dnsname")
		io.WriteString(w, "<ListHostedZonesByNameResponse><HostedZones>")
		for id, n := range f.names {
			if n+"." >= dns {
				fmt.Fprintf(w, "<HostedZone><Id>/hostedzone/%s</Id><Name>%s.</Name><Config><PrivateZone>false</PrivateZone></Config></HostedZone>", id, n)
			}
		}
		io.WriteString(w, "</HostedZones></ListHostedZonesByNameResponse>")
	case r.Method == "POST" && p == "hostedzone":
		var req struct{ Name string }
		_ = xml.Unmarshal(body, &req)
		id := "Z" + strconv.Itoa(len(f.names)+1)
		f.names[id], f.zones[id] = strings.TrimSuffix(req.Name, "."), []fakeSet{{Name: req.Name, Type: "NS", TTL: 172800, Values: []string{"ns-1.awsdns.example."}}}
		fmt.Fprintf(w, "<CreateHostedZoneResponse><HostedZone><Id>/hostedzone/%s</Id><Name>%s</Name></HostedZone><DelegationSet><NameServers><NameServer>ns-1.awsdns.example</NameServer><NameServer>ns-2.awsdns.example</NameServer></NameServers></DelegationSet></CreateHostedZoneResponse>", id, req.Name)
	case r.Method == "GET" && strings.HasPrefix(p, "hostedzone/") && !strings.Contains(strings.TrimPrefix(p, "hostedzone/"), "/"):
		id := strings.TrimPrefix(p, "hostedzone/")
		fmt.Fprintf(w, "<GetHostedZoneResponse><HostedZone><Id>/hostedzone/%s</Id><Name>%s.</Name></HostedZone><DelegationSet><NameServers><NameServer>ns-1.awsdns.example</NameServer></NameServers></DelegationSet></GetHostedZoneResponse>", id, f.names[id])
	case r.Method == "GET" && strings.HasSuffix(p, "/rrset"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "hostedzone/"), "/rrset")
		sets := f.zones[id]
		start := 0
		if n := r.URL.Query().Get("name"); n != "" {
			for i, s := range sets {
				if s.Name == n && s.Type == r.URL.Query().Get("type") && s.Ident == r.URL.Query().Get("identifier") {
					start = i
				}
			}
		}
		io.WriteString(w, "<ListResourceRecordSetsResponse><ResourceRecordSets>")
		end := min(start+f.page, len(sets))
		for _, s := range sets[start:end] {
			fmt.Fprintf(w, "<ResourceRecordSet><Name>%s</Name><Type>%s</Type>", s.Name, s.Type)
			if s.Ident != "" {
				fmt.Fprintf(w, "<SetIdentifier>%s</SetIdentifier><Weight>1</Weight>", s.Ident)
			}
			fmt.Fprintf(w, "<TTL>%d</TTL><ResourceRecords>", s.TTL)
			for _, v := range s.Values {
				fmt.Fprintf(w, "<ResourceRecord><Value>%s</Value></ResourceRecord>", strings.ReplaceAll(strings.ReplaceAll(v, "&", "&amp;"), `"`, "&quot;"))
			}
			io.WriteString(w, "</ResourceRecords></ResourceRecordSet>")
		}
		io.WriteString(w, "</ResourceRecordSets>")
		if end < len(sets) {
			n := sets[end]
			fmt.Fprintf(w, "<IsTruncated>true</IsTruncated><NextRecordName>%s</NextRecordName><NextRecordType>%s</NextRecordType><NextRecordIdentifier>%s</NextRecordIdentifier>", n.Name, n.Type, n.Ident)
		} else {
			io.WriteString(w, "<IsTruncated>false</IsTruncated>")
		}
		io.WriteString(w, "</ListResourceRecordSetsResponse>")
	case r.Method == "POST" && strings.HasSuffix(p, "/rrset"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "hostedzone/"), "/rrset")
		var req struct {
			Action string   `xml:"ChangeBatch>Changes>Change>Action"`
			Name   string   `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>Name"`
			Type   string   `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>Type"`
			Ident  string   `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>SetIdentifier"`
			TTL    int      `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>TTL"`
			Values []string `xml:"ChangeBatch>Changes>Change>ResourceRecordSet>ResourceRecords>ResourceRecord>Value"`
		}
		if err := xml.Unmarshal(body, &req); err != nil {
			fail("MalformedInput", err.Error())
			return
		}
		sets := f.zones[id]
		idx := -1
		for i, s := range sets {
			if s.Name == req.Name && s.Type == req.Type && s.Ident == req.Ident {
				idx = i
			}
			if s.Name == req.Name && s.Type == req.Type && s.Ident == "" && req.Ident != "" {
				fail("InvalidChangeBatch", "RRSet with DNS name "+req.Name+", type "+req.Type+" can't be created because a non-weighted rrset exists")
				return
			}
		}
		switch req.Action {
		case "UPSERT":
			ns := fakeSet{Name: req.Name, Type: req.Type, Ident: req.Ident, TTL: req.TTL, Values: req.Values}
			if idx >= 0 {
				sets[idx] = ns
			} else {
				sets = append(sets, ns)
			}
		case "DELETE":
			if idx < 0 || sets[idx].TTL != req.TTL || !slices.Equal(sets[idx].Values, req.Values) {
				fail("InvalidChangeBatch", "Tried to delete resource record set but it was not found or its values differ")
				return
			}
			sets = slices.Delete(sets, idx, idx+1)
		default:
			fail("InvalidChangeBatch", "action")
			return
		}
		f.zones[id] = sets
		io.WriteString(w, `<ChangeResourceRecordSetsResponse><ChangeInfo><Id>/change/C1</Id><Status>PENDING</Status></ChangeInfo></ChangeResourceRecordSetsResponse>`)
	default:
		http.NotFound(w, r)
	}
}

func mustDate(s string) time.Time {
	t, _ := time.Parse("20060102T150405Z", s)
	return t
}

func intp(n int) *int { return &n }

func TestRoute53BackendKeepsOnlyItsOwnRecords(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeR53(t)
	if _, err := c.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	bad := NewRoute53At("AKID:WRONG", c.base)
	if _, err := bad.Verify(ctx); err == nil || err.(*Error).Kind != KindBadToken {
		t.Fatalf("a wrong secret: %v", err)
	}
	if _, err := NewRoute53At("nokey", c.base).Verify(ctx); err == nil {
		t.Fatal("a token that is no key")
	}
	if z, err := c.FindZone(ctx, "example.com"); err != nil || z != nil {
		t.Fatalf("%v %v", z, err)
	}
	z, err := c.CreateZone(ctx, "example.com", "")
	if err != nil || z.ID == "" || len(z.NameServers) != 2 {
		t.Fatalf("%+v %v", z, err)
	}
	if got, err := c.FindZone(ctx, "example.com"); err != nil || got == nil || got.ID != z.ID || len(got.NameServers) == 0 {
		t.Fatalf("%+v %v", got, err)
	}
	// someone's own record at the zone, which the panel must never change
	f.zones[z.ID] = append(f.zones[z.ID], fakeSet{Name: "www.example.com.", Type: "A", TTL: 60, Values: []string{"198.51.100.9"}})

	recs := []Rec{
		{Name: "example.com", Type: "A", Content: "192.0.2.1", TTL: 1},
		{Name: "example.com", Type: "A", Content: "192.0.2.2", TTL: 1},
		{Name: "mail.example.com", Type: "CNAME", Content: "host.example.net", TTL: 3600},
		{Name: "example.com", Type: "MX", Content: "mail.example.com", Priority: intp(10), TTL: 3600},
		{Name: "example.com", Type: "TXT", Content: `v=spf1 "quoted" \ a ` + strings.Repeat("x", 300), TTL: 3600},
		{Name: "_sip._tcp.example.com", Type: "SRV", Data: map[string]any{"priority": 1, "weight": 5, "port": 5060, "target": "sip.example.com"}, TTL: 3600},
		{Name: "example.com", Type: "CAA", Data: map[string]any{"flags": 0, "tag": "issue", "value": "letsencrypt.org"}, TTL: 3600},
		{Name: "example.com", Type: "NS", Content: "ns1.panel.example", TTL: 3600}, // the zone's own NS: left to Route 53
		{Name: "*.example.com", Type: "A", Content: "192.0.2.1", TTL: 300},
	}
	for _, r := range recs {
		if err := c.Create(ctx, z.ID, r); err != nil {
			t.Fatalf("%s %s: %v", r.Type, r.Name, err)
		}
	}
	have, err := c.List(ctx, z.ID)
	if err != nil {
		t.Fatal(err)
	}
	// everything the panel made comes back, equal by Key, marked as the panel's; the foreign record is listed unmarked; the apex NS is not duplicated
	byKey := map[string]Rec{}
	for _, h := range have {
		byKey[Key(h)] = h
	}
	for _, r := range recs[:6] {
		h, ok := byKey[Key(r)]
		if !ok || h.Comment != Marker {
			t.Errorf("%s %s: %+v", r.Type, r.Name, h)
		}
	}
	if h, ok := byKey[Key(recs[8])]; !ok || h.Comment != Marker || host(h.Name) != "*.example.com" {
		t.Errorf("wildcard: %+v", h)
	}
	if h, ok := byKey["A|www.example.com|198.51.100.9"]; !ok || h.Comment != "" {
		t.Errorf("foreign record: %+v", h)
	}
	for _, h := range have {
		if h.Type == "NS" && h.Comment == Marker {
			t.Errorf("the zone's NS set was taken over: %+v", h)
		}
	}
	// the TXT with quotes, a backslash and 300 more bytes round trips
	if _, ok := byKey[Key(recs[4])]; !ok {
		t.Error("TXT did not round trip")
	}
	if got := f.zones[z.ID]; len(got) < 8 {
		t.Fatalf("sets: %+v", got)
	}
	// two A values live in one set; deleting one leaves the other, deleting the last removes the set
	a1 := byKey[Key(recs[0])]
	if err := c.Delete(ctx, z.ID, a1.ID); err != nil {
		t.Fatal(err)
	}
	have, _ = c.List(ctx, z.ID)
	cnt := 0
	for _, h := range have {
		if h.Type == "A" && host(h.Name) == "example.com" {
			cnt++
			if h.Content != "192.0.2.2" {
				t.Errorf("the wrong one was kept: %+v", h)
			}
		}
	}
	if cnt != 1 {
		t.Fatalf("%d A values left", cnt)
	}
	// update: a value changes, the TTL follows
	a2 := byKey[Key(recs[1])]
	if err := c.Update(ctx, z.ID, a2.ID, Rec{Name: "example.com", Type: "A", Content: "192.0.2.77", TTL: 600}); err != nil {
		t.Fatal(err)
	}
	have, _ = c.List(ctx, z.ID)
	found := false
	for _, h := range have {
		if h.Type == "A" && host(h.Name) == "example.com" {
			found = h.Content == "192.0.2.77" && h.TTL == 600
		}
	}
	if !found {
		t.Fatalf("%+v", have)
	}
	// deleting an id that is gone, or the foreign record, changes nothing
	if err := c.Delete(ctx, z.ID, "www.example.com|A|198.51.100.9"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, z.ID, "nothing|A|1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, z.ID, "garbage"); err == nil {
		t.Fatal("an id of another backend")
	}
	foreign := false
	for _, s := range f.zones[z.ID] {
		foreign = foreign || (s.Name == "www.example.com." && s.Ident == "" && slices.Equal(s.Values, []string{"198.51.100.9"}))
	}
	if !foreign {
		t.Fatal("the zone's own record was changed")
	}
	// a record of the panel where the zone has its own set of that name and type is refused, with the reason
	err = c.Create(ctx, z.ID, Rec{Name: "www.example.com", Type: "A", Content: "192.0.2.5", TTL: 300})
	if err == nil || !strings.Contains(err.Error(), "does not manage") {
		t.Fatalf("a clash with the zone's own record: %v", err)
	}
	if f.bad != 1 {
		t.Fatalf("%d requests were signed wrongly (only the one with the wrong secret should be)", f.bad)
	}
}

func TestRoute53ValueForms(t *testing.T) {
	for typ, c := range map[string]struct {
		r    Rec
		want string
	}{
		"MX":  {Rec{Type: "MX", Content: "Mail.Example.com.", Priority: intp(5)}, "5 mail.example.com."},
		"SRV": {Rec{Type: "SRV", Data: map[string]any{"priority": 1, "weight": 2, "port": 3, "target": "t.example.com"}}, "1 2 3 t.example.com."},
		"CAA": {Rec{Type: "CAA", Data: map[string]any{"flags": 0, "tag": "ISSUE", "value": "ca.example"}}, `0 issue "ca.example"`},
		"TXT": {Rec{Type: "TXT", Content: `a"b`}, `"a\"b"`},
		"A":   {Rec{Type: "A", Content: " 192.0.2.1 "}, "192.0.2.1"},
	} {
		if got := value(c.r); got != c.want {
			t.Errorf("%s: %q, want %q", typ, got, c.want)
		}
	}
	long := strings.Repeat("y", 600)
	if got := joinTXT(txtValue(long)); got != long {
		t.Error("a long TXT did not round trip")
	}
	if strings.Count(txtValue(long), `" "`) != 2 {
		t.Errorf("600 bytes make three strings: %s", txtValue(long)[:20])
	}
	if unescapeName(`\052.example.com.`) != "*.example.com." {
		t.Error("the wildcard escape")
	}
}
