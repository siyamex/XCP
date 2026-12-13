package dnsprovider_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/dnsprovider"
)

var ctx = context.Background()

type cfCall struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

func fakeCF(t *testing.T, handle func(c cfCall) (int, string)) (*dnsprovider.Cloudflare, *[]cfCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []cfCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := cfCall{Method: r.Method, Path: strings.TrimPrefix(r.URL.Path, "/client/v4"), Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
		if len(b) > 0 {
			_ = json.Unmarshal(b, &c.Body)
		}
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		st, body := handle(c)
		w.WriteHeader(st)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return dnsprovider.NewCloudflareAt("tok-123", srv.URL+"/client/v4"), &calls
}

func kind(err error) string {
	var e *dnsprovider.Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func TestCloudflareVerifyAndZones(t *testing.T) {
	cf, calls := fakeCF(t, func(c cfCall) (int, string) {
		switch {
		case c.Path == "/user/tokens/verify":
			return 200, `{"success":true,"result":{"status":"active"}}`
		case c.Path == "/zones" && strings.Contains(c.Query, "name=example.com"):
			return 200, `{"success":true,"result":[{"id":"z1","name":"example.com","name_servers":["a.ns.cloudflare.com","b.ns.cloudflare.com"]}]}`
		case c.Path == "/zones" && strings.Contains(c.Query, "name=missing.com"):
			return 200, `{"success":true,"result":[]}`
		case c.Path == "/zones" && c.Method == "POST":
			return 200, `{"success":true,"result":{"id":"z2","name":"new.com","name_servers":["c.ns.cloudflare.com"]}}`
		case c.Path == "/zones":
			return 200, `{"success":true,"result":[],"result_info":{"total_count":3}}`
		}
		return 404, `{"success":false}`
	})
	d, err := cf.Verify(ctx)
	if err != nil || !strings.Contains(d, "3 zone") {
		t.Fatalf("verify: %q %v", d, err)
	}
	if (*calls)[0].Auth != "Bearer tok-123" {
		t.Errorf("auth: %q", (*calls)[0].Auth)
	}
	z, err := cf.FindZone(ctx, "example.com")
	if err != nil || z == nil || z.ID != "z1" || len(z.NameServers) != 2 {
		t.Fatalf("find: %+v %v", z, err)
	}
	if z, err = cf.FindZone(ctx, "missing.com"); err != nil || z != nil {
		t.Errorf("missing: %+v %v", z, err)
	}
	z, err = cf.CreateZone(ctx, "new.com", "acct1")
	if err != nil || z.ID != "z2" {
		t.Fatalf("create: %+v %v", z, err)
	}
	last := (*calls)[len(*calls)-1]
	acct, _ := last.Body["account"].(map[string]any)
	if last.Body["name"] != "new.com" || acct["id"] != "acct1" || last.Body["type"] != "full" {
		t.Errorf("create zone body: %+v", last.Body)
	}
}

func TestCloudflareRecordsAreSentAsCloudflareWantsThem(t *testing.T) {
	cf, calls := fakeCF(t, func(c cfCall) (int, string) {
		if c.Method == "GET" && c.Path == "/zones/z1/dns_records" {
			if !strings.HasPrefix(c.Query, "page=2") {
				return 200, `{"success":true,"result":[{"id":"r1","type":"A","name":"example.com","content":"192.0.2.1","ttl":1,"comment":"managed by XCP"},{"id":"r2","type":"MX","name":"example.com","content":"mail.example.com","priority":10,"ttl":300}],"result_info":{"page":1,"total_pages":2}}`
			}
			return 200, `{"success":true,"result":[{"id":"r3","type":"SRV","name":"_a._tcp.example.com","ttl":300,"data":{"priority":1,"weight":2,"port":3,"target":"t.example.com"}}],"result_info":{"page":2,"total_pages":2}}`
		}
		return 200, `{"success":true,"result":{}}`
	})
	rs, err := cf.List(ctx, "z1")
	if err != nil || len(rs) != 3 || rs[0].Comment != dnsprovider.Marker || rs[1].Priority == nil || *rs[1].Priority != 10 || rs[2].Data["target"] != "t.example.com" {
		t.Fatalf("list: %+v %v", rs, err)
	}
	ten := 10
	if err := cf.Create(ctx, "z1", dnsprovider.Rec{Name: "example.com", Type: "MX", Content: "mail.example.com", TTL: 300, Priority: &ten, Comment: dnsprovider.Marker}); err != nil {
		t.Fatal(err)
	}
	c := (*calls)[len(*calls)-1]
	if c.Method != "POST" || c.Path != "/zones/z1/dns_records" || c.Body["priority"] != float64(10) || c.Body["comment"] != dnsprovider.Marker || c.Body["content"] != "mail.example.com" || c.Body["ttl"] != float64(300) {
		t.Errorf("create: %+v", c)
	}
	if err := cf.Update(ctx, "z1", "r9", dnsprovider.Rec{Name: "a.example.com", Type: "A", Content: "192.0.2.5", TTL: 1}); err != nil {
		t.Fatal(err)
	}
	if c = (*calls)[len(*calls)-1]; c.Method != "PUT" || c.Path != "/zones/z1/dns_records/r9" {
		t.Errorf("update: %+v", c)
	}
	if err := cf.Delete(ctx, "z1", "r9"); err != nil {
		t.Fatal(err)
	}
	if c = (*calls)[len(*calls)-1]; c.Method != "DELETE" || c.Path != "/zones/z1/dns_records/r9" {
		t.Errorf("delete: %+v", c)
	}
}

func TestCloudflareFailures(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		kind   string
	}{
		"bad token":   {401, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`, dnsprovider.KindBadToken},
		"forbidden":   {403, `{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}]}`, dnsprovider.KindBadToken},
		"slow down":   {429, `{"success":false}`, dnsprovider.KindRateLimited},
		"server down": {502, `bad gateway`, dnsprovider.KindUnreachable},
		"refused":     {200, `{"success":false,"errors":[{"code":81053,"message":"An A record with that content already exists."}]}`, dnsprovider.KindFailed},
	} {
		cf, _ := fakeCF(t, func(cfCall) (int, string) { return c.status, c.body })
		_, err := cf.List(ctx, "z1")
		if kind(err) != c.kind {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "tok-123") {
			t.Errorf("%s: the token is in the error: %v", name, err)
		}
	}
	// A refusal carries Cloudflare's words.
	cf, _ := fakeCF(t, func(cfCall) (int, string) {
		return 200, `{"success":false,"errors":[{"code":81053,"message":"An A record with that content already exists."}]}`
	})
	if err := cf.Create(ctx, "z1", dnsprovider.Rec{Name: "a.example.com", Type: "A", Content: "192.0.2.1", TTL: 1}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("message: %v", err)
	}
	// A redirect is not followed: the token would go with it.
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the token was sent on to %s", r.URL)
	}))
	defer other.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer front.Close()
	if _, err := dnsprovider.NewCloudflareAt("tok", front.URL).Verify(ctx); err == nil {
		t.Error("a redirect was accepted")
	}
	// Nothing listening.
	if _, err := dnsprovider.NewCloudflareAt("tok", "http://127.0.0.1:1").Verify(ctx); kind(err) != dnsprovider.KindUnreachable {
		t.Errorf("no host: %v", err)
	}
}
