package samlsso_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/logger"
	"github.com/crewjam/saml/samlsp"

	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/samlsso"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7", UserAgent: "test"}
)

const pw = "correct horse battery"

// testIDP is a real SAML identity provider (crewjam's) on a local port, signing with its own key.
type testIDP struct {
	srv   *httptest.Server
	idp   *saml.IdentityProvider
	email string // who it says signed in
	sp    func() *saml.EntityDescriptor
}

func (p *testIDP) GetServiceProvider(_ *http.Request, _ string) (*saml.EntityDescriptor, error) {
	return p.sp(), nil
}

func (p *testIDP) GetSession(_ http.ResponseWriter, _ *http.Request, _ *saml.IdpAuthnRequest) *saml.Session {
	return &saml.Session{ID: "s-" + p.email, CreateTime: time.Now(), ExpireTime: time.Now().Add(time.Hour), Index: "1", NameID: p.email, UserEmail: p.email, UserName: "someone"}
}

func newIDP(t *testing.T) *testIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "test idp"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	p := &testIDP{}
	mux := http.NewServeMux()
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	meta, _ := url.Parse(p.srv.URL + "/metadata")
	sso, _ := url.Parse(p.srv.URL + "/sso")
	p.idp = &saml.IdentityProvider{Key: key, Certificate: cert, MetadataURL: *meta, SSOURL: *sso, ServiceProviderProvider: p, SessionProvider: p, Logger: logger.DefaultLogger}
	mux.HandleFunc("/metadata", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		b, _ := xml.MarshalIndent(p.idp.Metadata(), "", " ")
		w.Write(b)
	})
	mux.HandleFunc("/sso", p.idp.ServeSSO)
	return p
}

type env struct {
	svc   *samlsso.Service
	au    *auth.Service
	db    *store.DB
	admin *auth.Principal
	idp   *testIDP
	panel string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	au, err := auth.NewService(db, rec, box, auth.Options{SessionIdle: time.Hour, SessionMax: time.Hour, Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	l, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "root", Password: pw, Role: store.RoleAdmin, Email: "boss@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{svc: samlsso.New(db, rec, au, box, log), au: au, db: db, admin: &auth.Principal{Login: l, Session: &store.Session{}}, idp: newIDP(t), panel: "http://127.0.0.1:2443"}
	// the provider knows the panel from the panel's own metadata
	e.idp.sp = func() *saml.EntityDescriptor {
		b, err := e.svc.SPMetadata(ctx)
		if err != nil {
			t.Fatal(err)
		}
		md, err := samlsp.ParseMetadata(b)
		if err != nil {
			t.Fatal(err)
		}
		return md
	}
	return e
}

func (e *env) save(t *testing.T, mod func(*samlsso.Input)) samlsso.View {
	t.Helper()
	in := samlsso.Input{Enabled: true, PanelURL: e.panel, MetadataURL: e.idp.srv.URL + "/metadata", Label: "Company login"}
	if mod != nil {
		mod(&in)
	}
	v, err := e.svc.Save(ctx, client, e.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

var formRe = regexp.MustCompile(`name="(SAMLResponse|RelayState)" value="([^"]*)"`)

// signIn runs the whole round: the panel starts, the provider answers, the browser posts the answer back. It returns what the post carried.
func (e *env) round(t *testing.T) (cookie string, form url.Values) {
	t.Helper()
	to, cookie, err := e.svc.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(to)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	form = url.Values{}
	for _, m := range formRe.FindAllStringSubmatch(string(body), -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	if form.Get("SAMLResponse") == "" {
		t.Fatalf("the provider did not answer with a form (%d): %s", res.StatusCode, body)
	}
	return cookie, form
}

func (e *env) callback(cookie string, form url.Values) (string, error) {
	req := httptest.NewRequest(http.MethodPost, e.panel+samlsso.ACSPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return e.svc.Callback(ctx, client, req, cookie)
}

func code(err error) string {
	var f *samlsso.Failure
	if errors.As(err, &f) {
		return f.Code
	}
	return ""
}

func TestSignInThroughARealIdentityProvider(t *testing.T) {
	e := newEnv(t)
	if p := e.svc.Public(ctx); p.Enabled {
		t.Fatal("enabled before it is set up")
	}
	v := e.save(t, nil)
	if v.ACSURL != e.panel+samlsso.ACSPath || v.EntityID != e.panel+samlsso.MetadataPath {
		t.Fatalf("%+v", v)
	}
	if p := e.svc.Public(ctx); !p.Enabled || p.Label != "Company login" {
		t.Fatalf("%+v", p)
	}
	e.idp.email = "boss@example.com"
	cookie, form := e.round(t)
	token, err := e.callback(cookie, form)
	if err != nil {
		t.Fatal(err)
	}
	pr, err := e.au.Authenticate(ctx, token)
	if err != nil || pr.Login.Username != "root" || pr.Login.Role != store.RoleAdmin {
		t.Fatalf("%+v %v", pr, err)
	}
	// the same answer cannot be used again for another sign-in
	if _, err := e.callback(cookie, form); err == nil || code(err) != "bad_response" {
		t.Fatalf("a replayed answer: %v", err)
	}
	// an answer to another request than the one this browser made
	_, otherForm := e.round(t)
	if _, err := e.callback(cookie, otherForm); code(err) != "bad_response" {
		t.Fatalf("an answer to another request: %v", err)
	}
	// no cookie, or a garbled one
	cookie, form = e.round(t)
	for _, c := range []string{"", "garbage", cookie[:len(cookie)-4]} {
		if _, err := e.callback(c, form); code(err) != "expired" {
			t.Errorf("cookie %q: %v", c, err)
		}
	}
	// a damaged answer is refused (the assertion is encrypted to the panel, so any change breaks it)
	cookie, form = e.round(t)
	raw, _ := base64.StdEncoding.DecodeString(form.Get("SAMLResponse"))
	raw[len(raw)/2] ^= 0x01
	form.Set("SAMLResponse", base64.StdEncoding.EncodeToString(raw))
	if _, err := e.callback(cookie, form); code(err) != "bad_response" {
		t.Fatalf("a damaged answer: %v", err)
	}
	// an answer signed by a provider the panel does not trust, to a request the panel really made
	to, cookie, err := e.svc.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evil := newIDP(t)
	evil.email, evil.sp = "boss@example.com", e.idp.sp
	evil.idp.SSOURL = e.idp.idp.SSOURL // it answers the panel's request as if it were the real provider
	u, _ := url.Parse(to)
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(evil.srv.URL + "/sso?" + u.RawQuery)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	forged := url.Values{}
	for _, m := range formRe.FindAllStringSubmatch(string(body), -1) {
		forged.Set(m[1], html.UnescapeString(m[2]))
	}
	if forged.Get("SAMLResponse") == "" {
		t.Skipf("the other provider did not answer: %d %s", res.StatusCode, body)
	}
	if _, err := e.callback(cookie, forged); code(err) != "bad_response" {
		t.Fatalf("an answer signed by an unknown key: %v", err)
	}
}

func TestOnlyAnExistingAdminSignsIn(t *testing.T) {
	e := newEnv(t)
	e.save(t, nil)
	if _, err := e.au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "cust", Password: pw, Role: store.RoleUser, Email: "cust@example.com"}); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]string{"nobody@example.com": "no_account", "cust@example.com": "no_account"} {
		e.idp.email = who
		cookie, form := e.round(t)
		if _, err := e.callback(cookie, form); code(err) != want {
			t.Errorf("%s: %v", who, err)
		}
	}
	// allowed domains
	e.save(t, func(in *samlsso.Input) { in.AllowedDomains = []string{"corp.example"} })
	e.idp.email = "boss@example.com"
	cookie, form := e.round(t)
	if _, err := e.callback(cookie, form); code(err) != "domain_not_allowed" {
		t.Fatalf("%v", err)
	}
	// switched off: no sign-in starts
	e.save(t, func(in *samlsso.Input) { in.Enabled = false })
	if _, _, err := e.svc.Start(ctx); code(err) != "not_enabled" {
		t.Fatalf("%v", err)
	}
}

func TestSettingsAreChecked(t *testing.T) {
	e := newEnv(t)
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{}}
	good := samlsso.Input{Enabled: true, PanelURL: e.panel, MetadataURL: e.idp.srv.URL + "/metadata"}
	if _, err := e.svc.Save(ctx, client, user, good); err == nil {
		t.Fatal("a user saved the settings")
	}
	for name, mod := range map[string]func(*samlsso.Input){
		"http panel":        func(in *samlsso.Input) { in.PanelURL = "http://panel.example.com" },
		"panel with a path": func(in *samlsso.Input) { in.PanelURL = "https://panel.example.com/x" },
		"no metadata":       func(in *samlsso.Input) { in.MetadataURL = "" },
		"http metadata":     func(in *samlsso.Input) { in.MetadataURL = "http://idp.example.com/md" },
		"bad xml":           func(in *samlsso.Input) { in.MetadataURL, in.MetadataXML = "", "<not saml/>" },
		"bad domain":        func(in *samlsso.Input) { in.AllowedDomains = []string{"a@b.c"} },
		"unreachable":       func(in *samlsso.Input) { in.MetadataURL = "http://127.0.0.1:1/md" },
	} {
		in := good
		mod(&in)
		if _, err := e.svc.Save(ctx, client, e.admin, in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// pasted metadata works too, and the panel's own metadata names the address to register
	b, _ := xml.Marshal(e.idp.idp.Metadata())
	in := good
	in.MetadataURL, in.MetadataXML = "", string(b)
	if _, err := e.svc.Save(ctx, client, e.admin, in); err != nil {
		t.Fatal(err)
	}
	md, err := e.svc.SPMetadata(ctx)
	if err != nil || !strings.Contains(string(md), e.panel+samlsso.ACSPath) {
		t.Fatalf("%s %v", md, err)
	}
	res, err := e.svc.Test(ctx, e.admin, samlsso.Input{MetadataURL: e.idp.srv.URL + "/metadata"})
	if err != nil || !res.OK || res.EntityID == "" || !strings.HasSuffix(res.SSOURL, "/sso") || res.Certs < 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if res, _ := e.svc.Test(ctx, e.admin, samlsso.Input{MetadataXML: "<x/>"}); res.OK {
		t.Fatal("garbage tested fine")
	}
}
