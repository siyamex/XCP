package billing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

type nopReporter struct{}

func (nopReporter) Progress(int)        {}
func (nopReporter) Logf(string, ...any) {}

// fakeNamecheap answers like Namecheap's XML API; a domain starting with "refused" gets an error.
func fakeNamecheap(t *testing.T) (*httptest.Server, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var calls []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := req.ParseForm(); err != nil || req.Method != http.MethodPost || req.URL.RawQuery != "" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		mu.Lock()
		calls = append(calls, req.PostForm)
		mu.Unlock()
		d := req.PostForm.Get("DomainName")
		if len(d) > 7 && d[:7] == "refused" {
			fmt.Fprint(w, `<?xml version="1.0"?><ApiResponse Status="ERROR"><Errors><Error Number="2033409">Domain is not available</Error></Errors></ApiResponse>`)
			return
		}
		ok := `<?xml version="1.0"?><ApiResponse Status="OK"><Errors/><CommandResponse>%s</CommandResponse></ApiResponse>`
		switch cmd := req.PostForm.Get("Command"); {
		case strings.HasPrefix(d, "sync") && cmd == "namecheap.domains.getInfo": // ADR-0223, only for domains named sync...
			fmt.Fprintf(w, ok, `<DomainGetInfoResult Status="Ok" DomainName="x"><DomainDetails><ExpiredDate>06/30/2031</ExpiredDate></DomainDetails><Whoisguard Enabled="False"><ID>77</ID></Whoisguard></DomainGetInfoResult>`)
			return
		case strings.HasPrefix(d, "sync") && cmd == "namecheap.domains.getRegistrarLock":
			fmt.Fprintf(w, ok, `<DomainGetRegistrarLockResult Domain="x" RegistrarLockStatus="true"/>`)
			return
		case cmd == "namecheap.domains.setRegistrarLock":
			fmt.Fprintf(w, ok, `<DomainSetRegistrarLockResult Domain="x" IsSuccess="true"/>`)
			return
		case cmd == "namecheap.whoisguard.enable":
			fmt.Fprintf(w, ok, `<WhoisguardEnableResult DomainName="x" IsSuccess="true"/>`)
			return
		case cmd == "namecheap.domains.setContacts":
			fmt.Fprintf(w, ok, `<DomainSetContactResult Domain="x" IsSuccess="true"/>`)
			return
		}
		switch req.PostForm.Get("Command") {
		case "namecheap.domains.create":
			fmt.Fprintf(w, `<?xml version="1.0"?><ApiResponse Status="OK"><Errors/><CommandResponse Type="namecheap.domains.create"><DomainCreateResult Domain=%q Registered="true" ChargedAmount="20.87"/></CommandResponse></ApiResponse>`, d)
		case "namecheap.domains.renew":
			fmt.Fprintf(w, `<?xml version="1.0"?><ApiResponse Status="OK"><Errors/><CommandResponse Type="namecheap.domains.renew"><DomainRenewResult DomainName=%q Renew="true"/></CommandResponse></ApiResponse>`, d)
		case "namecheap.domains.transfer.create":
			fmt.Fprintf(w, `<?xml version="1.0"?><ApiResponse Status="OK"><Errors/><CommandResponse Type="namecheap.domains.transfer.create"><DomainTransferCreateResult DomainName=%q Transfer="true" TransferID="15" StatusID="1"/></CommandResponse></ApiResponse>`, d)
		case "namecheap.domains.dns.getList":
			fmt.Fprint(w, `<?xml version="1.0"?><ApiResponse Status="OK"><Errors/><CommandResponse Type="namecheap.domains.dns.getList"><DomainDNSGetListResult Domain="x" IsUsingOurDNS="false"><Nameserver>ns1.old.example</Nameserver><Nameserver>ns2.old.example</Nameserver></DomainDNSGetListResult></CommandResponse></ApiResponse>`)
		case "namecheap.domains.dns.setCustom":
			fmt.Fprint(w, `<?xml version="1.0"?><ApiResponse Status="OK"><Errors/><CommandResponse Type="namecheap.domains.dns.setCustom"><DomainDNSSetCustomResult Domain="x" Updated="true"/></CommandResponse></ApiResponse>`)
		default:
			fmt.Fprint(w, `<?xml version="1.0"?><ApiResponse Status="ERROR"><Errors><Error Number="1">unknown command</Error></Errors></ApiResponse>`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []url.Values { mu.Lock(); defer mu.Unlock(); return append([]url.Values(nil), calls...) }
}

func TestDomainRegistrar(t *testing.T) {
	r := newRig(t)
	r.configure()
	r.s.rdap = newRDAP(t)
	ctx, c := context.Background(), auth.Client{}
	srv, calls := fakeNamecheap(t)
	r.s.UseRegistrarAPI(srv.URL)
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: "com", PriceMinor: 1200, Currency: "usd", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	site := "https://panel.example.com"
	for _, bad := range []RegistrarInput{
		{Kind: "godaddy", APIUser: "me", ClientIP: "203.0.113.5", APIKey: "k"},
		{Kind: "namecheap", APIUser: "me", ClientIP: "2001:db8::1", APIKey: "k"},
		{Kind: "namecheap", APIUser: "me", ClientIP: "203.0.113.5"}, // no key yet
		{Kind: "namecheap", APIUser: "me me", ClientIP: "203.0.113.5", APIKey: "k"},
	} {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	st, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &RegistrarInput{Kind: "namecheap", APIUser: "shop", ClientIP: "203.0.113.5", APIKey: "nc-secret-key", Sandbox: true}})
	if err != nil {
		t.Fatal(err)
	}
	if v := st.Registrar; v.Kind != "namecheap" || !v.KeySet || v.Username != "shop" || !v.Sandbox {
		t.Fatalf("%+v", v)
	}
	// Saving again without the key keeps it.
	if st, err = r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &RegistrarInput{Kind: "namecheap", APIUser: "shop", ClientIP: "203.0.113.5"}}); err != nil || !st.Registrar.KeySet {
		t.Fatalf("%+v %v", st.Registrar, err)
	}

	// With a registrar, an order needs the holder's details.
	holder := &Profile{Name: "Dee Example", Address: "1 Main St", City: "Springfield", Postcode: "12345", Country: "US", Phone: "+1.5555551234"}
	if _, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.com", Email: "dee@example.com"}); err == nil {
		t.Fatal("ordered with no holder")
	}
	badPhone := *holder
	badPhone.Phone = "555 1234"
	if _, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.com", Email: "dee@example.com", Buyer: &badPhone}); err == nil {
		t.Fatal("ordered with a phone a registrar refuses")
	}
	o, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.com", Email: "dee@example.com", Years: 2, Buyer: holder})
	if err != nil {
		t.Fatal(err)
	}
	r.payByStripe(o.ID, 2400) // waits for "active": registered at the registrar
	got := calls()
	if len(got) != 1 {
		t.Fatalf("calls: %v", got)
	}
	f := got[0]
	if f.Get("Command") != "namecheap.domains.create" || f.Get("DomainName") != "free.com" || f.Get("Years") != "2" || f.Get("ApiKey") != "nc-secret-key" ||
		f.Get("ApiUser") != "shop" || f.Get("ClientIp") != "203.0.113.5" || f.Get("RegistrantFirstName") != "Dee" || f.Get("RegistrantLastName") != "Example" ||
		f.Get("AdminPhone") != "+1.5555551234" || f.Get("TechEmailAddress") != "dee@example.com" || f.Get("AuxBillingStateProvince") != "Springfield" {
		t.Fatalf("create: %v", f)
	}
	regs, err := r.s.DomainRegistrations(ctx, r.admin)
	if err != nil || len(regs) != 1 || regs[0].Registrar != "namecheap" || regs[0].Status != "active" || regs[0].ExpiresAt.Year() != r.s.now().Year()+2 {
		t.Fatalf("%+v %v", regs, err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := r.s.DomainRegistrations(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}

	// A renewal invoice is raised 30 days before the end, once, due on the end; paying it renews at the registrar.
	end := regs[0].ExpiresAt
	r.s.now = func() time.Time { return end.AddDate(0, 0, -40) }
	if n, err := r.s.domainRenewals(ctx, nopReporter{}); err != nil || n != 0 {
		t.Fatalf("too early: %d %v", n, err)
	}
	r.s.now = func() time.Time { return end.AddDate(0, 0, -20) }
	if n, err := r.s.domainRenewals(ctx, nopReporter{}); err != nil || n != 1 {
		t.Fatalf("renewal invoices: %d %v", n, err)
	}
	if n, _ := r.s.domainRenewals(ctx, nopReporter{}); n != 0 {
		t.Fatal("a second invoice for the same period")
	}
	var ren, due string
	if err := r.db.R.QueryRow(`SELECT id, due_at FROM orders WHERE kind = 'domain_renewal' AND domain = 'free.com'`).Scan(&ren, &due); err != nil || due != store.FormatTime(end) {
		t.Fatalf("%s %v", due, err)
	}
	r.payByStripe(ren, 1200)
	if got = calls(); got[len(got)-1].Get("Command") != "namecheap.domains.renew" || got[len(got)-1].Get("Years") != "1" { // after the daily checks (ADR-0223)
		t.Fatalf("calls: %v", got)
	}
	regs, _ = r.s.DomainRegistrations(ctx, r.admin)
	if !regs[0].ExpiresAt.Equal(end.AddDate(1, 0, 0)) {
		t.Fatalf("renewed until %v, want %v", regs[0].ExpiresAt, end.AddDate(1, 0, 0))
	}
	if n, _ := r.s.domainRenewals(ctx, nopReporter{}); n != 0 {
		t.Fatal("invoiced again right after a renewal")
	}

	// Past its end, unpaid, a domain is expired.
	r.s.now = func() time.Time { return end.AddDate(1, 0, 1) }
	if _, err := r.s.domainRenewals(ctx, nopReporter{}); err != nil {
		t.Fatal(err)
	}
	if regs, _ = r.s.DomainRegistrations(ctx, r.admin); regs[0].Status != "expired" {
		t.Fatalf("%+v", regs[0])
	}

	// The registrar refuses: the order needs attention, says why, and the admin can mark it done by hand.
	r.s.now = time.Now
	o, err = r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "refused-name.com", Email: "dee@example.com", Buyer: holder})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Pay(ctx, c, o.ID, PayInput{Method: "stripe"}); err != nil {
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_ref", o.ID, "cs_"+fmt.Sprint(len(r.forms)), 1200, "usd")); err != nil {
		t.Fatal(err)
	}
	var stt, detail string
	for range 6000 {
		if stt, detail = r.status(o.ID); stt == NeedsAttention {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stt != NeedsAttention || detail != "the registrar: namecheap: Domain is not available (2033409)" {
		t.Fatalf("%s %q", stt, detail)
	}
	if err := r.s.MarkRegistered(ctx, c, r.admin, o.ID); err != nil {
		t.Fatal(err)
	}
	if stt, _ = r.status(o.ID); stt != Active {
		t.Fatal(stt)
	}
}
