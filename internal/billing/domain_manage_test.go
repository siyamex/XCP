package billing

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
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ADR-0211: a domain moves here with its auth code, new domains get the store's name servers, and the holder changes them.
func TestDomainTransferAndNameservers(t *testing.T) {
	r := newRig(t)
	r.configure()
	r.s.rdap = newRDAP(t)
	ctx, c := context.Background(), auth.Client{}
	srv, calls := fakeNamecheap(t)
	r.s.UseRegistrarAPI(srv.URL)
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: "com", PriceMinor: 1200, Currency: "usd", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	reg := RegistrarInput{Kind: "namecheap", APIUser: "shop", ClientIP: "203.0.113.5", APIKey: "nc-secret-key", Nameservers: []string{"ns1.host.example", "ns1.host.example"}}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Registrar: &reg}); err == nil {
		t.Fatal("a name server twice")
	}
	reg.Nameservers = []string{"NS1.host.example.", "ns2.host.example"}
	if st, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Registrar: &reg}); err != nil || strings.Join(st.Registrar.Nameservers, ",") != "ns1.host.example,ns2.host.example" {
		t.Fatalf("%+v %v", st.Registrar, err)
	}
	holder := &Profile{Name: "Tom Example", Address: "1 Main St", City: "Springfield", Postcode: "12345", Country: "US", Phone: "+1.5555551234"}

	// A transfer needs a registered domain and a code.
	in := DomainOrderInput{Domain: "free.com", Email: "tom@example.com", Buyer: holder, Transfer: true, AuthCode: "Ab#12-xyz"}
	var cf *apperr.Conflict
	if _, err := r.s.PlaceDomain(ctx, c, in); !errors.As(err, &cf) || cf.Code != "domain_not_registered" {
		t.Fatal(err)
	}
	in.Domain = "taken.com"
	for _, code := range []string{"", "has space", strings.Repeat("x", 65)} {
		in.AuthCode = code
		if _, err := r.s.PlaceDomain(ctx, c, in); err == nil {
			t.Fatalf("code %q", code)
		}
	}
	in.AuthCode, in.Years = "Ab#12-xyz", 3
	o, err := r.s.PlaceDomain(ctx, c, in)
	if err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := r.db.R.QueryRow(`SELECT transfer_code FROM orders WHERE id = ?`, o.ID).Scan(&sealed); err != nil || len(sealed) == 0 || strings.Contains(string(sealed), "Ab#12") {
		t.Fatalf("code kept plain or not at all: %v", err)
	}
	if err := r.hook(completed("evt_t", o.ID, "cs_1", 1200, "usd")); err != nil { // one year, whatever was asked
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, d := r.status(o.ID); strings.HasPrefix(d, "transfer requested") {
			break
		}
		if i == 300 {
			t.Fatal(r.status(o.ID))
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := calls()
	if f := got[len(got)-1]; f.Get("Command") != "namecheap.domains.transfer.create" || f.Get("DomainName") != "taken.com" || f.Get("EPPCode") != "Ab#12-xyz" || f.Get("Years") != "1" {
		t.Fatalf("%v", f)
	}
	if code, err := r.s.TransferCode(ctx, c, r.admin, o.ID); err != nil || code != "" {
		t.Fatalf("the code was kept after it was sent: %q %v", code, err)
	}
	if err := r.s.MarkRegistered(ctx, c, r.admin, o.ID); err != nil {
		t.Fatal(err)
	}
	regs, _ := r.s.DomainRegistrations(ctx, r.admin)
	if len(regs) != 1 || regs[0].Domain != "taken.com" || !regs[0].ExpiresAt.Equal(time.Date(2031, 5, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("the registry's end: %+v", regs)
	}

	// A new domain is registered with the store's name servers.
	o2, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "fresh.com", Email: "tom@example.com", Buyer: holder})
	if err != nil {
		t.Fatal(err)
	}
	r.payByStripe(o2.ID, 1200)
	got = calls()
	if f := got[len(got)-1]; f.Get("Command") != "namecheap.domains.create" || f.Get("Nameservers") != "ns1.host.example,ns2.host.example" {
		t.Fatalf("%v", f)
	}

	// The admin reads and sets the name servers at the registrar.
	if ns, err := r.s.DomainNameservers(ctx, r.admin, "taken.com"); err != nil || strings.Join(ns, ",") != "ns1.old.example,ns2.old.example" {
		t.Fatalf("%v %v", ns, err)
	}
	if _, err := r.s.SetDomainNameservers(ctx, c, r.admin, "taken.com", []string{"ns1.x.example"}); err == nil {
		t.Fatal("one name server")
	}
	if _, err := r.s.SetDomainNameservers(ctx, c, r.admin, "taken.com", []string{"ns1.x.example", "ns2.x.example"}); err != nil {
		t.Fatal(err)
	}
	got = calls()
	if f := got[len(got)-1]; f.Get("Command") != "namecheap.domains.dns.setCustom" || f.Get("SLD") != "taken" || f.Get("TLD") != "com" || f.Get("Nameservers") != "ns1.x.example,ns2.x.example" {
		t.Fatalf("%v", f)
	}

	// A customer manages the domains bought with their email address, once they confirmed it; others are not there for them.
	now := store.FormatTime(time.Now())
	for _, q := range []string{
		`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at) VALUES ('ACT', 'tom', 30100, 'PBIG', 'tom.example', '', '', 'active', '', '` + now + `', '` + now + `')`,
		`INSERT INTO logins (id, username, role, password_hash, status, email, account_id, created_at, updated_at) VALUES ('TOM', 'tom', 'user', 'x', 'active', 'Tom@example.com', 'ACT', '` + now + `', '` + now + `')`,
	} {
		if _, err := r.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	tom := &auth.Principal{Login: &store.Login{ID: "TOM", Role: store.RoleUser, AccountID: "ACT"}, Session: &store.Session{}}
	if l, err := r.s.MyDomains(ctx, tom); err != nil || len(l) != 0 {
		t.Fatalf("not confirmed yet: %+v %v", l, err)
	}
	if _, err := r.s.DomainNameservers(ctx, tom, "taken.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.db.W.Exec(`UPDATE logins SET email_verified_at = ? WHERE id = 'TOM'`, now); err != nil {
		t.Fatal(err)
	}
	if l, err := r.s.MyDomains(ctx, tom); err != nil || len(l) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := r.s.SetDomainNameservers(ctx, c, tom, "fresh.com", []string{"ns1.y.example", "ns2.y.example"}); err != nil {
		t.Fatal(err)
	}
	other := &auth.Principal{Login: &store.Login{ID: "OTHER", Role: store.RoleUser, AccountID: "ACC9"}, Session: &store.Session{}}
	if _, err := r.s.SetDomainNameservers(ctx, c, other, "fresh.com", []string{"ns1.z.example", "ns2.z.example"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

// A registrar reached through a bridge gets signed requests and its answers are used.
func TestRegistrarBridge(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var got []map[string]any
	var mu sync.Mutex
	br := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if VerifySignature(gwSecret, body, req.Header.Get(sigHeader), r.s.now()) != nil {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		mu.Lock()
		got = append(got, in)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"nameservers":["ns1.b.example","ns2.b.example"]}`))
	}))
	t.Cleanup(br.Close)
	for _, bad := range []RegistrarInput{{Kind: "bridge", URL: "http://reg.example.com"}, {Kind: "bridge", URL: br.URL}, {Kind: "bridge", URL: br.URL, APIKey: "short"}} {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Registrar: &bad}); err == nil {
			t.Fatalf("saved %+v", bad)
		}
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Registrar: &RegistrarInput{Kind: "bridge", URL: br.URL, APIKey: gwSecret}}); err != nil {
		t.Fatal(err)
	}
	reg, name, err := r.s.registrar(ctx)
	if err != nil || name != "bridge" {
		t.Fatal(name, err)
	}
	if err := reg.Transfer(ctx, "a.com", 1, "code-1", Profile{Name: "A"}, "a@example.com"); err != nil {
		t.Fatal(err)
	}
	if ns, err := reg.Nameservers(ctx, "a.com"); err != nil || len(ns) != 2 {
		t.Fatal(ns, err)
	}
	if err := reg.SetLock(ctx, "a.com", true); err != nil { // ADR-0223
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || got[0]["action"] != "transfer" || got[0]["auth_code"] != "code-1" || got[1]["action"] != "get_nameservers" || got[2]["action"] != "set_lock" || got[2]["locked"] != true {
		t.Fatalf("%v", got)
	}
}
