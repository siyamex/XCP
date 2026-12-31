package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
)

// fakeAPI answers "METHOD /path" from a table and writes down each call as "METHOD /path body".
func fakeAPI(t *testing.T, answers map[string]string) (restAPI, *[]string, *[]http.Header) {
	t.Helper()
	var calls []string
	var heads []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		at := r.Method + " " + r.URL.RequestURI()
		calls, heads = append(calls, strings.TrimSpace(at+" "+string(b))), append(heads, r.Header)
		a, ok := answers[at]
		if strings.Contains(string(b), `"dryRun":true`) {
			a, ok = answers["dry "+at]
		}
		if !ok {
			http.Error(w, `{"message":"unknown call `+at+`"}`, http.StatusNotFound)
			return
		}
		if id, is := strings.CutPrefix(a, "async "); is {
			w.Header().Set("spaceship-async-operationid", id)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if code, body, is := strings.Cut(a, "|"); is {
			var n int
			_, _ = fmt.Sscan(code, &n)
			w.WriteHeader(n)
			a = body
		}
		fmt.Fprint(w, a)
	}))
	t.Cleanup(srv.Close)
	return restAPI{title: "Test", base: srv.URL, hc: srv.Client()}, &calls, &heads
}

var testHolder = Profile{Name: "Dee van Example", Company: "Dee Ltd", Address: "12 Main St", City: "Springfield", Postcode: "12345", Country: "US", Phone: "+1.5555551234"}

// sent finds the call that starts with prefix and reads its body.
func sent(t *testing.T, calls []string, prefix string) map[string]any {
	t.Helper()
	for _, c := range calls {
		if body, ok := strings.CutPrefix(c, prefix+" "); ok {
			var m map[string]any
			if err := json.Unmarshal([]byte(body), &m); err != nil {
				t.Fatal(err)
			}
			return m
		}
	}
	t.Fatalf("no call %q in %q", prefix, calls)
	return nil
}

func same(t *testing.T, what string, got any, want string) {
	t.Helper()
	var g, w any
	b, _ := json.Marshal(got)
	if json.Unmarshal(b, &g) != nil || json.Unmarshal([]byte(want), &w) != nil || !reflect.DeepEqual(g, w) {
		t.Fatalf("%s: %s, want %s", what, b, want)
	}
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v, want %q", err, want)
	}
}

func ok(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestNameCom(t *testing.T) {
	ctx := context.Background()
	d := "/core/v1/domains/a.com"
	api, calls, heads := fakeAPI(t, map[string]string{
		"POST /core/v1/domains": `{"domain":{"domainName":"a.com"}}`, "POST " + d + ":renew": `{}`, "POST /core/v1/transfers": `{}`,
		"GET " + d:                  `{"domainName":"a.com","expireDate":"2031-06-30T10:00:00Z","locked":true,"privacyEnabled":true,"nameservers":["ns1.x.com"]}`,
		"PATCH " + d:                `{}`,
		"GET " + d + ":getAuthCode": `{"authCode":"abc"}`, "POST " + d + ":setNameservers": `{}`, "POST " + d + ":setContacts": `400|{"message":"Bad","details":"state is unknown"}`,
	})
	r := registrarKinds["namecom"].client(api, "me", "tok")
	ok(t, r.Register(ctx, "a.com", 2, testHolder, "d@e.com", []string{"ns1.h.com", "ns2.h.com"}), r.Renew(ctx, "a.com", 3), r.Transfer(ctx, "a.com", 1, "EPP", testHolder, "d@e.com"),
		r.SetLock(ctx, "a.com", false), r.SetPrivacy(ctx, "a.com", true, ""), r.SetNameservers(ctx, "a.com", []string{"ns9.h.com"}))
	if u, p, is := (&http.Request{Header: (*heads)[0]}).BasicAuth(); !is || u != "me" || p != "tok" {
		t.Fatal(u, p, is)
	}
	reg := sent(t, *calls, "POST /core/v1/domains")
	dom := reg["domain"].(map[string]any)
	holder := dom["contacts"].(map[string]any)["registrant"].(map[string]any)
	if reg["years"] != 2.0 || dom["autorenewEnabled"] != false || holder["phone"] != "+15555551234" || holder["lastName"] != "van Example" || holder["state"] != "Springfield" {
		t.Fatalf("%v", reg)
	}
	same(t, "nameservers", dom["nameservers"], `["ns1.h.com","ns2.h.com"]`)
	same(t, "renew", sent(t, *calls, "POST "+d+":renew"), `{"years":3}`)
	same(t, "lock", sent(t, *calls, "PATCH "+d), `{"locked":false}`)
	in, err := r.Info(ctx, "a.com")
	if err != nil || in.Expires.Year() != 2031 || !in.Locked || !in.Privacy {
		t.Fatalf("%+v %v", in, err)
	}
	if code, err := r.AuthCode(ctx, "a.com"); err != nil || code != "abc" {
		t.Fatal(code, err)
	}
	wantErr(t, r.SetContact(ctx, "a.com", testHolder, "d@e.com"), "Test: Bad; state is unknown")
}

func TestOpenprovider(t *testing.T) {
	ctx := context.Background()
	answers := map[string]string{
		"POST /auth/login": `{"code":0,"data":{"token":"T"}}`, "POST /customers": `{"code":0,"data":{"handle":"XX1-US"}}`,
		"POST /domains": `{"code":0,"data":{"id":7,"status":"ACT"}}`, "POST /domains/transfer": `{"code":0,"data":{"status":"REQ"}}`,
		"GET /domains?full_name=a.co.uk": `{"code":0,"data":{"results":[{"id":7,"status":"ACT","renewal_date":"2031-06-30 10:00:00","is_locked":true,"name_servers":[{"name":"ns1.x.com"}]}]}}`,
		"GET /domains?full_name=not.com": `{"code":0,"data":{"results":[]}}`,
		"POST /domains/7/renew":          `{"code":0,"data":{"status":"ACT"}}`, "PUT /domains/7": `500|{"code":367,"desc":"Not allowed","data":""}`,
		"GET /domains/7/authcode": `{"code":0,"data":{"auth_code":""}}`,
	}
	api, calls, heads := fakeAPI(t, answers)
	r := registrarKinds["openprovider"].client(api, "me", "pw")
	ok(t, r.Register(ctx, "a.co.uk", 2, testHolder, "d@e.com", []string{"ns1.h.com"}), r.Renew(ctx, "a.co.uk", 1), r.Transfer(ctx, "a.co.uk", 1, "EPP", testHolder, "d@e.com"))
	if n := strings.Count(strings.Join(*calls, "\n"), "/auth/login"); n != 1 || (*heads)[1].Get("Authorization") != "Bearer T" {
		t.Fatalf("%d sign-ins, %v", n, (*heads)[1])
	}
	c := sent(t, *calls, "POST /customers")
	same(t, "phone", c["phone"], `{"country_code":"+1","area_code":"555","subscriber_number":"5551234"}`)
	if a := c["address"].(map[string]any); a["street"] != "Main St" || a["number"] != "12" {
		t.Fatalf("%v", a)
	}
	same(t, "register", sent(t, *calls, "POST /domains"), `{"domain":{"name":"a","extension":"co.uk"},"period":2,"unit":"y","autorenew":"off","owner_handle":"XX1-US","admin_handle":"XX1-US","tech_handle":"XX1-US","billing_handle":"XX1-US","name_servers":[{"name":"ns1.h.com","seq_nr":1}]}`)
	in, err := r.Info(ctx, "a.co.uk")
	if err != nil || in.Expires.Year() != 2031 || !in.Locked || in.Privacy {
		t.Fatalf("%+v %v", in, err)
	}
	wantErr(t, r.SetLock(ctx, "a.co.uk", false), "Not allowed")
	wantErr(t, r.Renew(ctx, "not.com", 1), "not in the account")
	_, err = r.AuthCode(ctx, "a.co.uk")
	wantErr(t, err, "no transfer code")
	for in, want := range map[string][2]string{"Main St 5a": {"Main St", "5a"}, "10, High Road": {"High Road", "10"}, "Hilltop": {"Hilltop", ""}} {
		if s, n := splitStreet(in); s != want[0] || n != want[1] {
			t.Fatalf("%q: %q %q", in, s, n)
		}
	}
}

func TestPorkbun(t *testing.T) {
	ctx := context.Background()
	quote := `{"status":"SUCCESS","dryRun":true,"wouldSucceed":true,"duration":1,"cost":973}`
	yes := `{"status":"SUCCESS"}`
	api, calls, heads := fakeAPI(t, map[string]string{
		"dry POST /domain/create/a.com": quote, "POST /domain/create/a.com": yes, "POST /domain/updateAutoRenew/a.com": yes, "POST /domain/updateContacts/a.com": yes, "POST /domain/updateNs/a.com": yes,
		"dry POST /domain/create/half.com": quote, "POST /domain/create/half.com": yes, "POST /domain/updateAutoRenew/half.com": yes, "POST /domain/updateContacts/half.com": `{"status":"ERROR","message":"unknown state"}`,
		"dry POST /domain/renew/a.com":    `{"status":"SUCCESS","dryRun":true,"wouldSucceed":false,"duration":1,"cost":1099,"message":"not enough credit"}`,
		"dry POST /domain/create/two.ai":  `{"status":"SUCCESS","dryRun":true,"wouldSucceed":true,"duration":2,"cost":14000}`,
		"dry POST /domain/transfer/a.com": quote, "POST /domain/transfer/a.com": yes,
		"GET /domain/get/a.com": `{"status":"SUCCESS","domain":{"status":"ACTIVE","expireDate":"2031-06-30 10:00:00","securityLock":"1","whoisPrivacy":0}}`,
	})
	r := registrarKinds["porkbun"].client(api, "pk1", "sk1")
	ok(t, r.Register(ctx, "a.com", 1, testHolder, "d@e.com", []string{"ns1.h.com"}), r.Transfer(ctx, "a.com", 1, "EPP", testHolder, ""))
	if h := (*heads)[0]; h.Get("X-Api-Key") != "pk1" || h.Get("X-Secret-Api-Key") != "sk1" {
		t.Fatal(h)
	}
	if (*calls)[1] != `POST /domain/create/a.com {"agreeToTerms":"yes","cost":973}` {
		t.Fatalf("bought with %q", (*calls)[1])
	}
	same(t, "auto-renew", sent(t, *calls, "POST /domain/updateAutoRenew/a.com"), `{"status":"off"}`)
	if c := sent(t, *calls, "POST /domain/updateContacts/a.com")["contact"].(map[string]any); c["phoneCountryCode"] != "1" || c["phone"] != "5555551234" || c["email"] != "d@e.com" {
		t.Fatalf("%v", c)
	}
	n := len(*calls)
	wantErr(t, r.Register(ctx, "two.ai", 1, testHolder, "d@e.com", nil), "2 years at a time")
	wantErr(t, r.Renew(ctx, "a.com", 1), "not enough credit")
	if len(*calls) != n+2 {
		t.Fatalf("bought anyway: %q", (*calls)[n:])
	}
	wantErr(t, r.Register(ctx, "half.com", 1, testHolder, "d@e.com", nil), "the domain is registered, but")
	in, err := r.Info(ctx, "a.com")
	if err != nil || in.Expires.Year() != 2031 || !in.Locked || in.Privacy {
		t.Fatalf("%+v %v", in, err)
	}
}

func TestSpaceship(t *testing.T) {
	ctx := context.Background()
	d := "/v1/domains/a.com"
	api, calls, heads := fakeAPI(t, map[string]string{
		"PUT /v1/contacts": `{"contactId":"C1"}`, "POST " + d: "async op1", "POST " + d + "/renew": "async op2", "POST " + d + "/transfer": "async op3", "PUT " + d + "/nameservers": `{}`,
		"GET /v1/async-operations/op1": `{"status":"success"}`, "GET /v1/async-operations/op2": `{"status":"failed","details":{"reason":"no money"}}`, "GET /v1/async-operations/op3": `{"status":"pending"}`,
		"GET " + d:                         `{"expirationDate":"2031-06-30T10:00:00.000Z","lifecycleStatus":"registered","eppStatuses":["clientTransferProhibited"],"privacyProtection":{"level":"public"},"nameservers":{"hosts":["ns1.x.com"]}}`,
		"PUT " + d + "/privacy/preference": ``, "PUT " + d + "/transfer/lock": `422|{"detail":"Invalid","data":[{"field":"isLocked","details":"too new"}]}`,
		"GET " + d + "/transfer/auth-code": `{"authCode":"abc"}`,
	})
	r := registrarKinds["spaceship"].client(api, "k", "s").(*spaceship)
	r.poll = 0
	ok(t, r.Register(ctx, "a.com", 1, testHolder, "d@e.com", []string{"ns1.h.com"}), r.Transfer(ctx, "a.com", 1, "EPP", testHolder, "d@e.com"), r.SetPrivacy(ctx, "a.com", false, ""))
	if h := (*heads)[0]; h.Get("X-Api-Key") != "k" || h.Get("X-Api-Secret") != "s" {
		t.Fatal(h)
	}
	same(t, "register", sent(t, *calls, "POST "+d), `{"autoRenew":false,"years":1,"privacyProtection":{"level":"high","userConsent":true},"contacts":{"registrant":"C1","admin":"C1","tech":"C1","billing":"C1"}}`)
	same(t, "nameservers", sent(t, *calls, "PUT "+d+"/nameservers"), `{"provider":"custom","hosts":["ns1.h.com"]}`)
	if c := sent(t, *calls, "PUT /v1/contacts"); c["phone"] != "+1.5555551234" || c["stateProvince"] != nil {
		t.Fatalf("%v", c)
	}
	wantErr(t, r.Renew(ctx, "a.com", 1), "no money")
	same(t, "renew", sent(t, *calls, "POST "+d+"/renew"), `{"years":1,"currentExpirationDate":"2031-06-30T10:00:00.000Z"}`)
	wantErr(t, r.SetLock(ctx, "a.com", true), "Invalid; isLocked: too new")
	in, err := r.Info(ctx, "a.com")
	if err != nil || in.Expires.Year() != 2031 || !in.Locked || in.Privacy {
		t.Fatalf("%+v %v", in, err)
	}
}

// TestRegistrarKinds: each built-in registrar can be set, keeps its secret, and never shows it.
func TestRegistrarKinds(t *testing.T) {
	r := newRig(t)
	r.configure()
	r.s.rdap = newRDAP(t)
	ctx, c, site := context.Background(), auth.Client{}, "https://panel.example.com"
	for kind := range registrarKinds {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &RegistrarInput{Kind: kind, APIUser: "me@example.com"}}); err == nil {
			t.Fatal(kind + ": set without a secret")
		}
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &RegistrarInput{Kind: kind, APIUser: "a\nb", APIKey: "s"}}); err == nil {
			t.Fatal(kind + ": took a line break")
		}
		st, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &RegistrarInput{Kind: kind, APIUser: "me@example.com", APIKey: "hush-hush", Sandbox: true}})
		if err != nil || !st.Registrar.KeySet || st.Registrar.Sandbox != (kind == "namecom") {
			t.Fatalf("%s: %+v %v", kind, st.Registrar, err)
		}
		if b, _ := json.Marshal(st); strings.Contains(string(b), "hush") {
			t.Fatal("the secret is shown")
		}
		if reg, name, err := r.s.registrar(ctx); err != nil || name != kind || reg == nil {
			t.Fatal(name, err)
		}
	}
	// Porkbun sells a year at a time: more is refused before anyone pays.
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: "com", PriceMinor: 1200, Currency: "usd", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: site, Registrar: &RegistrarInput{Kind: "porkbun", APIUser: "pk1", APIKey: "sk1"}}); err != nil {
		t.Fatal(err)
	}
	_, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.com", Email: "d@e.com", Years: 2, Buyer: &testHolder})
	wantErr(t, err, "1 year at a time")
	if _, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.com", Email: "d@e.com", Years: 1, Buyer: &testHolder}); err != nil {
		t.Fatal(err)
	}
}
