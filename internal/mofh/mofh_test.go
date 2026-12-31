package mofh_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/mofh"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

const (
	apiUser = "api-user-0123456789"
	apiPass = "api-secret-ABCDEFGHIJ"
)

// call is what the fake host saw.
type call struct {
	Method, Script, Query string
	Form                  url.Values
	User, Pass            string
}

type fake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls []call
	// reply gives the body for a script; nil means a plain success.
	reply func(script string, form url.Values) string
	// ipRefusal makes every login call answer that the address is not allowed.
	ipRefusal bool
}

func (f *fake) last() call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *fake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		u, p, _ := r.BasicAuth()
		script := strings.TrimPrefix(r.URL.Path, "/json-api/")
		f.mu.Lock()
		f.calls = append(f.calls, call{r.Method, script, r.URL.RawQuery, r.PostForm, u, p})
		f.mu.Unlock()
		if script == "version.php" {
			io.WriteString(w, `{"version":"11.40.4"}`)
			return
		}
		switch {
		case f.ipRefusal:
			io.WriteString(w, `{"cpanelresult":{"apiversion":"2","error":"The API ip address calling (203.0.113.9) does not match the allowed ip address.  Please log into your reseller panel.","data":{"reason":"x","result":"0"},"type":"text"}}`)
		case u != apiUser || p != apiPass:
			io.WriteString(w, `{"cpanelresult":{"apiversion":"2","error":"The API key you are using appears to be invalid 1. . ","data":{"reason":"The API key you are using appears to be invalid 1. . ","result":"0"},"type":"text"}}`)
		case f.reply != nil:
			io.WriteString(w, f.reply(script, r.PostForm))
		case script == "listpkgs.php":
			io.WriteString(w, `{"package":[{"name":"Default","QUOTA":"1"},{"name":"Test"}]}`)
		case script == "createacct.php":
			io.WriteString(w, `{"result":[{"options":{"vpusername":"hname_12345678"},"statusmsg":"Account Creation Ok","rawout":"Account Creation Ok","status":1}]}`)
		case script == "passwd.php":
			io.WriteString(w, `{"passwd":[{"status":1,"statusmsg":"Password changed"}]}`)
		case script == "checkavailable.php":
			io.WriteString(w, `1`)
		default:
			io.WriteString(w, `{"result":[{"status":1,"statusmsg":"ok"}]}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type env struct {
	svc   *mofh.Service
	db    *store.DB
	f     *fake
	admin *auth.Principal
	user  *auth.Principal
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	f := newFake(t)
	svc := mofh.NewService(db, audit.NewRecorder(db), box, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.SetEndpoints(f.srv.URL+"/json-api/", "")
	pr := func(role string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "L" + role, Role: role}, Session: &store.Session{}}
	}
	return &env{svc: svc, db: db, f: f, admin: pr(store.RoleAdmin), user: pr(store.RoleUser)}
}

func (e *env) connect(t *testing.T) {
	t.Helper()
	if _, err := e.svc.Save(ctx, client, e.admin, mofh.ConnectionInput{APIUser: apiUser, APIPassword: apiPass}); err != nil {
		t.Fatal(err)
	}
}

func isConflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func TestConnectionIsSealedAndNeverReturned(t *testing.T) {
	e := newEnv(t)
	if c, err := e.svc.Get(ctx, e.admin); err != nil || c.Configured {
		t.Fatalf("before saving: %+v %v", c, err)
	}
	c, err := e.svc.Save(ctx, client, e.admin, mofh.ConnectionInput{APIUser: apiUser, APIPassword: apiPass, InsecureTLS: true})
	if err != nil || !c.Configured || !c.InsecureTLS || c.UserHint != "api-…" {
		t.Fatalf("saved: %+v %v", c, err)
	}
	if b, _ := json.Marshal(c); strings.Contains(string(b), apiPass) || strings.Contains(string(b), apiUser) {
		t.Errorf("the answer carries the login: %s", b)
	}
	var raw string
	if err := e.db.R.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'mofh.connection'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, apiPass) {
		t.Errorf("the password is stored in clear: %s", raw)
	}
	// An empty password keeps the saved one: the test still logs in.
	if _, err := e.svc.Save(ctx, client, e.admin, mofh.ConnectionInput{APIUser: apiUser}); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.svc.Test(ctx, e.admin, mofh.ConnectionInput{}); !r.OK {
		t.Errorf("the kept password did not log in: %+v", r)
	}
	// The audit log names the change and not the login.
	var n, all int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE ? OR details LIKE ?`, "%"+apiPass+"%", "%"+apiUser+"%").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'mofh.connect'`).Scan(&all); err != nil || all != 2 || n != 0 {
		t.Errorf("audit log: %d saves recorded (want 2), %d with the login (want 0), %v", all, n, err)
	}
	if err := e.svc.Delete(ctx, client, e.admin); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.svc.Get(ctx, e.admin); c.Configured {
		t.Error("not forgotten")
	}
	// Validation.
	for _, in := range []mofh.ConnectionInput{{APIPassword: "x"}, {APIUser: "a b", APIPassword: "x"}, {APIUser: "a:b", APIPassword: "x"}, {APIUser: "u"}} {
		var ve *validate.Error
		if _, err := e.svc.Save(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%+v accepted: %v", in, err)
		}
	}
}

func TestOnlyTheAdminMayUseIt(t *testing.T) {
	e := newEnv(t)
	e.connect(t)
	for name, err := range map[string]error{
		"get": func() error { _, err := e.svc.Get(ctx, e.user); return err }(),
		"save": func() error {
			_, err := e.svc.Save(ctx, client, e.user, mofh.ConnectionInput{APIUser: "a", APIPassword: "b"})
			return err
		}(),
		"test": func() error { _, err := e.svc.Test(ctx, e.user, mofh.ConnectionInput{}); return err }(),
		"list": func() error { _, err := e.svc.List(ctx, e.user); return err }(),
		"create": func() error {
			_, err := e.svc.Create(ctx, client, e.user, mofh.CreateInput{})
			return err
		}(),
	} {
		if !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s by a customer: %v", name, err)
		}
	}
	if e.f.count() != 0 {
		t.Errorf("the host was called %d times", e.f.count())
	}
}

func TestTestClassifiesTheAnswer(t *testing.T) {
	e := newEnv(t)
	good := mofh.ConnectionInput{APIUser: apiUser, APIPassword: apiPass}
	r, err := e.svc.Test(ctx, e.admin, good)
	if err != nil || !r.OK || r.State != "ok" || !r.Checked || r.Version != "11.40.4" || len(r.Packages) != 2 || r.Packages[0] != "Default" {
		t.Fatalf("a good login: %+v %v", r, err)
	}
	if c := e.f.last(); c.Script != "listpkgs.php" || c.User != apiUser || c.Pass != apiPass || c.Query != "" {
		t.Errorf("the call: %+v", c)
	}
	// The version call carries no login.
	if c := e.f.calls[0]; c.Script != "version.php" || c.User != "" {
		t.Errorf("the first call: %+v", c)
	}
	r, _ = e.svc.Test(ctx, e.admin, mofh.ConnectionInput{APIUser: apiUser, APIPassword: "wrong"})
	if r.OK || r.State != "bad_credentials" || r.Checked || len(r.Packages) != 0 {
		t.Errorf("a wrong password: %+v", r)
	}
	e.f.ipRefusal = true
	r, _ = e.svc.Test(ctx, e.admin, good)
	if r.OK || r.State != "ip_not_allowed" || r.SeenIP != "203.0.113.9" || !strings.Contains(r.Detail, "allowed IP") {
		t.Errorf("an address the host refuses: %+v", r)
	}
	e.f.ipRefusal = false
	// A host that is not there.
	e.svc.SetEndpoints("http://127.0.0.1:1/json-api/", "")
	if r, _ = e.svc.Test(ctx, e.admin, good); r.OK || r.State != "unreachable" {
		t.Errorf("no host: %+v", r)
	}
	// Nothing saved and nothing entered.
	if _, err := e.svc.Test(ctx, e.admin, mofh.ConnectionInput{}); !isConflict(err, "not_connected") {
		t.Errorf("without a login: %v", err)
	}
}

func TestFallbackAddressIsTriedWhenTheFirstIsDown(t *testing.T) {
	e := newEnv(t)
	e.svc.SetEndpoints("http://127.0.0.1:1/json-api/", e.f.srv.URL+"/json-api/")
	r, _ := e.svc.Test(ctx, e.admin, mofh.ConnectionInput{APIUser: apiUser, APIPassword: apiPass})
	if !r.OK {
		t.Errorf("the fallback was not used: %+v", r)
	}
}

func TestCertificateErrorAndTheSwitch(t *testing.T) {
	e := newEnv(t)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "version.php") {
			io.WriteString(w, `{"version":"1"}`)
			return
		}
		io.WriteString(w, `{"package":[{"name":"Default"}]}`)
	}))
	defer tlsSrv.Close()
	e.svc.SetEndpoints(tlsSrv.URL+"/json-api/", "")
	in := mofh.ConnectionInput{APIUser: apiUser, APIPassword: apiPass}
	r, _ := e.svc.Test(ctx, e.admin, in)
	if r.OK || r.State != "tls" {
		t.Errorf("a certificate that does not verify: %+v", r)
	}
	in.InsecureTLS = true
	if r, _ = e.svc.Test(ctx, e.admin, in); !r.OK {
		t.Errorf("with the check skipped: %+v", r)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	e := newEnv(t)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the login was sent on to %s", r.URL)
	}))
	defer other.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "version.php") {
			io.WriteString(w, `{"version":"1"}`)
			return
		}
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer front.Close()
	e.svc.SetEndpoints(front.URL+"/json-api/", "")
	if r, _ := e.svc.Test(ctx, e.admin, mofh.ConnectionInput{APIUser: apiUser, APIPassword: apiPass}); r.OK || r.State != "failed" {
		t.Errorf("a redirect: %+v", r)
	}
}

func TestAccountLifecycle(t *testing.T) {
	e := newEnv(t)
	e.connect(t)
	in := mofh.CreateInput{Username: "freeuser1", Password: "pw secret 12345", Email: "owner@example.net", Domain: "Free-Site.Example.COM", Plan: "MyAwesomePlan"}
	a, err := e.svc.Create(ctx, client, e.admin, in)
	if err != nil || a.VPUsername != "hname_12345678" || a.Status != "active" || a.Domain != "free-site.example.com" {
		t.Fatalf("create: %+v %v", a, err)
	}
	c := e.f.last()
	if c.Method != "POST" || c.Script != "createacct.php" || c.Query != "" || c.Form.Get("username") != "freeuser1" || c.Form.Get("password") != "pw secret 12345" ||
		c.Form.Get("contactemail") != "owner@example.net" || c.Form.Get("domain") != "free-site.example.com" || c.Form.Get("plan") != "MyAwesomePlan" {
		t.Errorf("create call: %+v", c)
	}
	if _, err := e.svc.Create(ctx, client, e.admin, in); !isConflict(err, "name_taken") {
		t.Errorf("the same username: %v", err)
	}
	// Passwords are not kept anywhere.
	var n, made int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%pw secret%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'mofh.account_create'`).Scan(&made); err != nil || made != 1 || n != 0 {
		t.Errorf("audit log: %d creations (want 1), %d with the password (want 0), %v", made, n, err)
	}

	// The host wants it suspended before it is removed.
	if err := e.svc.Remove(ctx, client, e.admin, a.ID); !isConflict(err, "not_suspended") {
		t.Errorf("remove while active: %v", err)
	}
	before := e.f.count()
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, "  "); err == nil {
		t.Error("a suspension without a reason")
	}
	if s, err := e.svc.Suspend(ctx, client, e.admin, a.ID, "abuse report"); err != nil || s.Status != "suspended" {
		t.Fatalf("suspend: %+v %v", s, err)
	}
	if c := e.f.last(); c.Script != "suspendacct.php" || c.Form.Get("user") != "freeuser1" || c.Form.Get("reason") != "abuse report" {
		t.Errorf("suspend call: %+v", c)
	}
	if e.f.count() != before+1 {
		t.Errorf("a refused action reached the host")
	}
	if s, err := e.svc.Unsuspend(ctx, client, e.admin, a.ID); err != nil || s.Status != "active" {
		t.Fatalf("unsuspend: %+v %v", s, err)
	}
	if c := e.f.last(); c.Script != "unsuspendacct.php" || c.Form.Get("user") != "freeuser1" {
		t.Errorf("unsuspend call: %+v", c)
	}
	if err := e.svc.ChangePassword(ctx, client, e.admin, a.ID, "short"); err == nil {
		t.Error("a short password")
	}
	if err := e.svc.ChangePassword(ctx, client, e.admin, a.ID, "another secret 99"); err != nil {
		t.Fatal(err)
	}
	if c := e.f.last(); c.Script != "passwd.php" || c.Form.Get("user") != "freeuser1" || c.Form.Get("pass") != "another secret 99" || c.Query != "" {
		t.Errorf("password call: %+v", c)
	}
	if p, err := e.svc.ChangePlan(ctx, client, e.admin, a.ID, "Bigger Plan"); err != nil || p.Plan != "Bigger Plan" {
		t.Fatalf("plan: %+v %v", p, err)
	}
	if c := e.f.last(); c.Script != "changepackage.php" || c.Form.Get("pkg") != "bigger plan" || c.Form.Get("user") != "freeuser1" {
		t.Errorf("the package is sent in lower case: %+v", c)
	}
	e.svc.Suspend(ctx, client, e.admin, a.ID, "closing")
	if err := e.svc.Remove(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	if c := e.f.last(); c.Script != "removeacct.php" || c.Form.Get("user") != "freeuser1" {
		t.Errorf("remove call: %+v", c)
	}
	if l, _ := e.svc.List(ctx, e.admin); len(l) != 0 {
		t.Errorf("still listed: %+v", l)
	}
	if err := e.svc.Remove(ctx, client, e.admin, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removed twice: %v", err)
	}
}

func TestRefusalByTheHostLeavesTheRecordAlone(t *testing.T) {
	e := newEnv(t)
	e.connect(t)
	e.f.reply = func(_ string, _ url.Values) string {
		return `{"result":[{"status":0,"statusmsg":"Domain already in use"}]}`
	}
	in := mofh.CreateInput{Username: "freeuser2", Password: "pw secret 12345", Email: "o@example.net", Domain: "taken.example.com", Plan: "p1"}
	_, err := e.svc.Create(ctx, client, e.admin, in)
	var c *apperr.Conflict
	if !errors.As(err, &c) || c.Code != "mofh_failed" || !strings.Contains(c.Message, "Domain already in use") {
		t.Errorf("a refused create: %v", err)
	}
	if l, _ := e.svc.List(ctx, e.admin); len(l) != 0 {
		t.Errorf("recorded although the host refused: %+v", l)
	}
	e.f.reply = nil
	e.f.ipRefusal = true
	if _, err := e.svc.Create(ctx, client, e.admin, in); !isConflict(err, "mofh_ip_not_allowed") {
		t.Errorf("an address the host refuses: %v", err)
	}
}

func TestCreateValidation(t *testing.T) {
	e := newEnv(t)
	e.connect(t)
	ok := mofh.CreateInput{Username: "freeuser3", Password: "pw secret 12345", Email: "o@example.net", Domain: "site.example.com", Plan: "p1"}
	for name, mutate := range map[string]func(*mofh.CreateInput){
		"short username": func(i *mofh.CreateInput) { i.Username = "ab" },
		"symbols":        func(i *mofh.CreateInput) { i.Username = "a_b-cd" },
		"short password": func(i *mofh.CreateInput) { i.Password = "short" },
		"bad email":      func(i *mofh.CreateInput) { i.Email = "not an email" },
		"display email":  func(i *mofh.CreateInput) { i.Email = "Name <o@example.net>" },
		"bad domain":     func(i *mofh.CreateInput) { i.Domain = "not a domain" },
		"bad plan":       func(i *mofh.CreateInput) { i.Plan = "../x" },
		"empty plan":     func(i *mofh.CreateInput) { i.Plan = "" },
	} {
		in := ok
		mutate(&in)
		var ve *validate.Error
		if _, err := e.svc.Create(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	if e.f.count() != 0 {
		t.Errorf("a bad request reached the host (%d calls)", e.f.count())
	}
	// Not connected.
	e2 := newEnv(t)
	if _, err := e2.svc.Create(ctx, client, e2.admin, ok); !isConflict(err, "not_connected") {
		t.Errorf("without a login: %v", err)
	}
}

func TestPackagesAndDomainCheck(t *testing.T) {
	e := newEnv(t)
	e.connect(t)
	ps, err := e.svc.Packages(ctx, e.admin)
	if err != nil || len(ps) != 2 || ps[1] != "Test" {
		t.Errorf("packages: %v %v", ps, err)
	}
	ok, raw, err := e.svc.DomainCheck(ctx, e.admin, "free.example.com")
	if err != nil || !ok || raw != "1" {
		t.Errorf("domain check: %v %q %v", ok, raw, err)
	}
	if c := e.f.last(); c.Script != "checkavailable.php" || c.Form.Get("api_user") != apiUser || c.Form.Get("api_key") != apiPass || c.Form.Get("domain") != "free.example.com" {
		t.Errorf("domain check call: %+v", c)
	}
	e.f.reply = func(string, url.Values) string { return `0` }
	if ok, _, _ := e.svc.DomainCheck(ctx, e.admin, "free.example.com"); ok {
		t.Error("a 0 is available")
	}
	if _, _, err := e.svc.DomainCheck(ctx, e.admin, "nope nope"); err == nil {
		t.Error("a bad domain")
	}
}
