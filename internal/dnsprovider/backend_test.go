package dnsprovider_test

import (
	"testing"

	"github.com/siyamex/XCP/internal/dnsprovider"
	"github.com/siyamex/XCP/internal/store"
)

func zr(name, typ, content string, ttl uint32) store.ZoneRecord {
	return store.ZoneRecord{ID: name + typ + content, Name: name, Type: typ, TTL: ttl, Content: content}
}

func TestFromZoneMapsTheTypes(t *testing.T) {
	two := 10
	for _, c := range []struct {
		in   store.ZoneRecord
		want dnsprovider.Rec
		ok   bool
	}{
		{zr("example.com", "A", "192.0.2.1", 3600), dnsprovider.Rec{Name: "example.com", Type: "A", Content: "192.0.2.1", TTL: 3600, Comment: dnsprovider.Marker}, true},
		{zr("WWW.example.com", "CNAME", "example.com.", 30), dnsprovider.Rec{Name: "www.example.com", Type: "CNAME", Content: "example.com", TTL: 1, Comment: dnsprovider.Marker}, true},
		{zr("example.com", "MX", "10 mail.example.com.", 300), dnsprovider.Rec{Name: "example.com", Type: "MX", Content: "mail.example.com", TTL: 300, Priority: &two, Comment: dnsprovider.Marker}, true},
		{zr("example.com", "TXT", `"v=spf1 " "include:x.example ~all"`, 300), dnsprovider.Rec{Name: "example.com", Type: "TXT", Content: "v=spf1 include:x.example ~all", TTL: 300, Comment: dnsprovider.Marker}, true},
		{zr("_sip._tcp.example.com", "SRV", "10 5 5060 sip.example.com.", 300), dnsprovider.Rec{
			Name: "_sip._tcp.example.com", Type: "SRV", TTL: 300, Comment: dnsprovider.Marker,
			Data: map[string]any{"priority": 10, "weight": 5, "port": 5060, "target": "sip.example.com"},
		}, true},
		{zr("example.com", "CAA", `0 issue "letsencrypt.org"`, 300), dnsprovider.Rec{
			Name: "example.com", Type: "CAA", TTL: 300, Comment: dnsprovider.Marker,
			Data: map[string]any{"flags": 0, "tag": "issue", "value": "letsencrypt.org"},
		}, true},
		{zr("example.com", "HTTPS", "1 . alpn=h2", 300), dnsprovider.Rec{}, false},
		{zr("example.com", "TLSA", "3 1 1 abcd", 300), dnsprovider.Rec{}, false},
		{zr("example.com", "MX", "bad", 300), dnsprovider.Rec{}, false},
		{zr("example.com", "SRV", "1 2 x t.", 300), dnsprovider.Rec{}, false},
	} {
		got, ok := dnsprovider.FromZone(c.in)
		if ok != c.ok {
			t.Errorf("%s %s: ok=%v", c.in.Type, c.in.Content, ok)
			continue
		}
		if !ok {
			continue
		}
		if dnsprovider.Key(got) != dnsprovider.Key(c.want) || got.TTL != c.want.TTL || got.Comment != c.want.Comment || got.Name != c.want.Name || got.Content != c.want.Content {
			t.Errorf("%s: got %+v, want %+v", c.in.Type, got, c.want)
		}
		if (got.Priority == nil) != (c.want.Priority == nil) {
			t.Errorf("%s priority: %v", c.in.Type, got.Priority)
		}
	}
}

func TestKeyIgnoresHowAProviderWritesIt(t *testing.T) {
	ten := 10
	a := dnsprovider.Rec{Name: "Example.com.", Type: "TXT", Content: `"hello world"`}
	b := dnsprovider.Rec{Name: "example.com", Type: "TXT", Content: "hello world"}
	if dnsprovider.Key(a) != dnsprovider.Key(b) {
		t.Errorf("quoted text: %q vs %q", dnsprovider.Key(a), dnsprovider.Key(b))
	}
	m1 := dnsprovider.Rec{Name: "example.com", Type: "MX", Content: "Mail.Example.com.", Priority: &ten}
	m2 := dnsprovider.Rec{Name: "example.com", Type: "MX", Content: "mail.example.com", Priority: &ten}
	if dnsprovider.Key(m1) != dnsprovider.Key(m2) {
		t.Error("mx host case or dot")
	}
	s1 := dnsprovider.Rec{Name: "_a._tcp.example.com", Type: "SRV", Data: map[string]any{"priority": float64(1), "weight": float64(2), "port": float64(3), "target": "t.example.com."}}
	s2 := dnsprovider.Rec{Name: "_a._tcp.example.com", Type: "SRV", Data: map[string]any{"priority": 1, "weight": 2, "port": 3, "target": "t.example.com"}}
	if dnsprovider.Key(s1) != dnsprovider.Key(s2) {
		t.Errorf("srv numbers as float and int: %q vs %q", dnsprovider.Key(s1), dnsprovider.Key(s2))
	}
	other := dnsprovider.Rec{Name: "example.com", Type: "A", Content: "192.0.2.2"}
	if dnsprovider.Key(other) == dnsprovider.Key(dnsprovider.Rec{Name: "example.com", Type: "A", Content: "192.0.2.1"}) {
		t.Error("different addresses share a key")
	}
}

func TestDiffTouchesOnlyWhatIsOurs(t *testing.T) {
	m := dnsprovider.Marker
	want := []dnsprovider.Rec{
		{Name: "example.com", Type: "A", Content: "192.0.2.1", TTL: 3600, Comment: m},      // there, same
		{Name: "www.example.com", Type: "A", Content: "192.0.2.1", TTL: 300, Comment: m},   // there, other ttl
		{Name: "new.example.com", Type: "A", Content: "192.0.2.9", TTL: 300, Comment: m},   // missing
		{Name: "adopt.example.com", Type: "A", Content: "192.0.2.5", TTL: 300, Comment: m}, // there, not marked
		{Name: "new.example.com", Type: "A", Content: "192.0.2.9", TTL: 300, Comment: m},   // twice
	}
	proxied := true
	have := []dnsprovider.Rec{
		{ID: "1", Name: "example.com", Type: "A", Content: "192.0.2.1", TTL: 3600, Comment: m},
		{ID: "2", Name: "www.example.com", Type: "A", Content: "192.0.2.1", TTL: 1, Comment: m},
		{ID: "3", Name: "old.example.com", Type: "A", Content: "192.0.2.7", TTL: 300, Comment: m},          // ours, gone: removed
		{ID: "4", Name: "hand.example.com", Type: "A", Content: "192.0.2.8", TTL: 300},                     // made by hand: left alone
		{ID: "5", Name: "adopt.example.com", Type: "A", Content: "192.0.2.5", TTL: 300, Proxied: &proxied}, // by hand, same: adopted
		{ID: "6", Name: "example.com", Type: "A", Content: "192.0.2.1", TTL: 3600, Comment: m},             // ours, twice: one goes
		{ID: "7", Name: "example.com", Type: "SOA", Content: "x"},                                          // not a type we carry: ignored
	}
	p := dnsprovider.Diff(want, have)
	ids := func(rs []dnsprovider.Rec) map[string]bool {
		out := map[string]bool{}
		for _, r := range rs {
			out[r.ID] = true
		}
		return out
	}
	del := ids(p.Delete)
	if len(p.Delete) != 2 || !del["3"] || !del["6"] {
		t.Errorf("deletes: %+v", p.Delete)
	}
	if len(p.Create) != 1 || p.Create[0].Name != "new.example.com" {
		t.Errorf("creates: %+v", p.Create)
	}
	up := map[string]dnsprovider.Update{}
	for _, u := range p.Update {
		up[u.Have.ID] = u
	}
	if len(p.Update) != 2 || up["2"].Want.TTL != 300 || up["5"].Want.Comment != m || up["5"].Want.Proxied == nil || !*up["5"].Want.Proxied {
		t.Errorf("updates: %+v", p.Update)
	}
	if p.Extra != 1 {
		t.Errorf("extra %d, want 1 (the record made by hand)", p.Extra)
	}
}
