package sso_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/sso"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7", UserAgent: "test"}
)

const (
	clientID = "xcp-panel"
	secret   = "client-secret-ABC123"
	redirect = "https://panel.example.com:2443/api/v1/auth/oidc/callback"
	pw       = "correct horse battery"
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// idp is a fake OpenID Connect provider.
type idp struct {
	srv     *httptest.Server
	rsa     *rsa.PrivateKey
	ec      *ecdsa.PrivateKey
	kid     string
	mu      sync.Mutex
	jwksHit int
	codes   map[string]codeInfo // issued by the test
	// claims the next token carries; the test changes them.
	claims   map[string]any
	alg      string // RS256 (default), ES256, none or HS256
	signWith *rsa.PrivateKey
	// authMethods are advertised for the token endpoint.
	authMethods []string
	tokenCalls  []url.Values
	tokenAuth   []string
	extraKeys   []map[string]any
}

type codeInfo struct{ challenge, nonce string }

func newIDP(t *testing.T) *idp {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p := &idp{rsa: k, ec: e, kid: "key-1", codes: map[string]codeInfo{}, alg: "RS256"}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *idp) issuer() string { return p.srv.URL }

func (p *idp) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		d := map[string]any{"issuer": p.srv.URL, "authorization_endpoint": p.srv.URL + "/authorize", "token_endpoint": p.srv.URL + "/token", "jwks_uri": p.srv.URL + "/jwks"}
		if p.authMethods != nil {
			d["token_endpoint_auth_methods_supported"] = p.authMethods
		}
		json.NewEncoder(w).Encode(d)
	case "/jwks":
		p.mu.Lock()
		p.jwksHit++
		p.mu.Unlock()
		keys := []map[string]any{
			{"kty": "RSA", "kid": p.kid, "use": "sig", "alg": "RS256", "n": b64(p.rsa.N.Bytes()), "e": b64(big.NewInt(int64(p.rsa.E)).Bytes())},
			{"kty": "EC", "kid": "ec-1", "use": "sig", "alg": "ES256", "crv": "P-256", "x": b64(p.ec.X.Bytes()), "y": b64(p.ec.Y.Bytes())},
		}
		keys = append(keys, p.extraKeys...)
		json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	case "/token":
		_ = r.ParseForm()
		p.mu.Lock()
		p.tokenCalls = append(p.tokenCalls, r.PostForm)
		p.tokenAuth = append(p.tokenAuth, r.Header.Get("Authorization"))
		info, ok := p.codes[r.PostForm.Get("code")]
		p.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if b64(sum[:]) != info.challenge {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id_token": p.token(info.nonce), "token_type": "Bearer"})
	default:
		http.NotFound(w, r)
	}
}

// token signs an ID token with the current claims, filling in what the test left out.
func (p *idp) token(nonce string) string {
	c := map[string]any{
		"iss": p.srv.URL, "sub": "user-1", "aud": clientID, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"nonce": nonce, "email": "root@example.com", "email_verified": true,
	}
	for k, v := range p.claims {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	hdr := map[string]any{"alg": p.alg, "typ": "JWT", "kid": p.kid}
	hb, _ := json.Marshal(hdr)
	cb, _ := json.Marshal(c)
	in := b64(hb) + "." + b64(cb)
	sum := sha256.Sum256([]byte(in))
	switch p.alg {
	case "ES256":
		hdr["kid"] = "ec-1"
		hb, _ = json.Marshal(hdr)
		in = b64(hb) + "." + b64(cb)
		sum = sha256.Sum256([]byte(in))
		r, s, _ := ecdsa.Sign(rand.Reader, p.ec, sum[:])
		sig := make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		return in + "." + b64(sig)
	case "none":
		return in + "."
	case "HS256": // signed with the public modulus as the secret: the confusion attack
		m := hmac.New(sha256.New, p.rsa.N.Bytes())
		m.Write([]byte(in))
		return in + "." + b64(m.Sum(nil))
	}
	key := p.rsa
	if p.signWith != nil {
		key = p.signWith
	}
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return in + "." + b64(sig)
}

type env struct {
	svc   *sso.Service
	au    *auth.Service
	db    *store.DB
	idp   *idp
	admin *auth.Principal
	now   time.Time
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
	au, err := auth.NewService(db, rec, box, auth.Options{
		SessionIdle: time.Hour, SessionMax: 100 * time.Hour,
		Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	root, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "root", Password: pw, Role: store.RoleAdmin, Email: "Root@Example.com"})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{svc: sso.New(db, rec, au, box, log), au: au, db: db, idp: newIDP(t), admin: &auth.Principal{Login: root, Session: &store.Session{}}, now: time.Now()}
	e.svc.Now = func() time.Time { return e.now }
	return e
}

func (e *env) configure(t *testing.T, mutate ...func(*sso.Input)) {
	t.Helper()
	in := sso.Input{Enabled: true, Issuer: e.idp.issuer(), ClientID: clientID, ClientSecret: secret, Label: "Keycloak", RedirectURI: redirect}
	for _, m := range mutate {
		m(&in)
	}
	if _, err := e.svc.Save(ctx, client, e.admin, in); err != nil {
		t.Fatal(err)
	}
}

// signIn runs a sign-in as a browser would, with what the test wants the provider to say, and returns the result.
func (e *env) signIn(t *testing.T, claims map[string]any) (string, error) {
	t.Helper()
	to, cookie, err := e.svc.Start(ctx)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(to)
	q := u.Query()
	code := "code-" + q.Get("state")[:8]
	e.idp.mu.Lock()
	e.idp.codes[code] = codeInfo{challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
	e.idp.claims = claims
	e.idp.mu.Unlock()
	return e.svc.Callback(ctx, client, sso.CallbackInput{Code: code, State: q.Get("state"), Cookie: cookie})
}

func code(err error) string {
	var f *sso.Failure
	if errors.As(err, &f) {
		return f.Code
	}
	if err == nil {
		return "ok"
	}
	return "other: " + err.Error()
}

func TestConfigurationIsCheckedAndTheSecretKept(t *testing.T) {
	e := newEnv(t)
	if p := e.svc.Public(ctx, host); p.Enabled {
		t.Errorf("enabled before it is set up: %+v", p)
	}
	base := sso.Input{Enabled: true, Issuer: "https://idp.example.com", ClientID: clientID, ClientSecret: secret, RedirectURI: redirect}
	for name, mutate := range map[string]func(*sso.Input){
		"http issuer":    func(i *sso.Input) { i.Issuer = "http://idp.example.com" },
		"issuer query":   func(i *sso.Input) { i.Issuer = "https://idp.example.com/?x=1" },
		"issuer login":   func(i *sso.Input) { i.Issuer = "https://u:p@idp.example.com" },
		"no client id":   func(i *sso.Input) { i.ClientID = "" },
		"redirect path":  func(i *sso.Input) { i.RedirectURI = "https://panel.example.com/login" },
		"redirect http":  func(i *sso.Input) { i.RedirectURI = "http://panel.example.com/api/v1/auth/oidc/callback" },
		"redirect query": func(i *sso.Input) { i.RedirectURI = redirect + "?a=b" },
		"long label":     func(i *sso.Input) { i.Label = strings.Repeat("x", 41) },
		"bad domain":     func(i *sso.Input) { i.AllowedDomains = []string{"not a domain"} },
		"no secret":      func(i *sso.Input) { i.ClientSecret = "" },
		"control secret": func(i *sso.Input) { i.ClientSecret = "a\x00b" },
		"many domains":   func(i *sso.Input) { i.AllowedDomains = strings.Split(strings.Repeat("a.example,", 21), ",")[:21] },
	} {
		in := base
		mutate(&in)
		var ve *validate.Error
		if _, err := e.svc.Save(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	// http is fine for a provider on this machine.
	loop := base
	loop.Issuer = "http://127.0.0.1:8080/realms/xcp"
	if _, err := e.svc.Save(ctx, client, e.admin, loop); err != nil {
		t.Errorf("a loopback provider: %v", err)
	}
	e.configure(t, func(i *sso.Input) { i.AllowedDomains = []string{"Example.COM"} })
	v, _ := e.svc.Get(ctx, e.admin)
	if !v.Enabled || !v.SecretSet || v.Issuer != e.idp.issuer() || len(v.AllowedDomains) != 1 || v.AllowedDomains[0] != "example.com" || v.CallbackPath != sso.CallbackPath {
		t.Fatalf("view: %+v", v)
	}
	if b, _ := json.Marshal(v); strings.Contains(string(b), secret) {
		t.Errorf("the secret is in the view: %s", b)
	}
	if p := e.svc.Public(ctx, host); !p.Enabled || p.Label != "Keycloak" {
		t.Errorf("public: %+v", p)
	}
	// An empty secret keeps the saved one; the audit log names the change and not the secret.
	if _, err := e.svc.Save(ctx, client, e.admin, sso.Input{Enabled: true, Issuer: e.idp.issuer(), ClientID: clientID, Label: "K", RedirectURI: redirect}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.signIn(t, nil); err != nil {
		t.Errorf("sign-in with the kept secret: %v", err)
	}
	var n, saves int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE ?`, "%"+secret+"%").Scan(&n)
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'sso.configure'`).Scan(&saves)
	if n != 0 || saves < 3 {
		t.Errorf("audit: %d with the secret, %d saves", n, saves)
	}
	// Off: nothing starts.
	e.configure(t, func(i *sso.Input) { i.Enabled = false })
	if p := e.svc.Public(ctx, host); p.Enabled {
		t.Error("still offered when off")
	}
	if _, _, err := e.svc.Start(ctx); code(err) != "not_enabled" {
		t.Errorf("start while off: %v", err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := e.svc.Get(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer reads it: %v", err)
	}
	if _, err := e.svc.Save(ctx, client, user, base); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer saves it: %v", err)
	}
}

func TestSignInWithPKCEAndASession(t *testing.T) {
	e := newEnv(t)
	e.configure(t)
	to, cookie, err := e.svc.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	q := u.Query()
	if !strings.HasPrefix(to, e.idp.issuer()+"/authorize?") || q.Get("response_type") != "code" || q.Get("client_id") != clientID || q.Get("redirect_uri") != redirect ||
		q.Get("scope") != "openid email profile" || q.Get("code_challenge_method") != "S256" || len(q.Get("state")) < 20 || len(q.Get("nonce")) < 20 || len(q.Get("code_challenge")) != 43 {
		t.Fatalf("authorization request: %s", to)
	}
	if strings.Contains(cookie, q.Get("state")) || strings.Contains(cookie, q.Get("nonce")) {
		t.Error("the flow cookie is not sealed")
	}
	e.idp.codes["the-code"] = codeInfo{challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
	token, err := e.svc.Callback(ctx, client, sso.CallbackInput{Code: "the-code", State: q.Get("state"), Cookie: cookie})
	if err != nil || token == "" {
		t.Fatalf("callback: %q %v", token, err)
	}
	p, err := e.au.Authenticate(ctx, token)
	if err != nil || p.Login.Username != "root" || !p.Session.MFAPassed || p.Session.IP != client.IP {
		t.Fatalf("the session: %+v %v", p, err)
	}
	// What the panel sent the provider.
	tc := e.idp.tokenCalls[0]
	if tc.Get("grant_type") != "authorization_code" || tc.Get("code") != "the-code" || tc.Get("redirect_uri") != redirect || tc.Get("client_id") != clientID || tc.Get("client_secret") != secret || len(tc.Get("code_verifier")) < 43 {
		t.Errorf("token request: %v", tc)
	}
	var ok, denied int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'auth.login' AND details LIKE '%sso%'`).Scan(&ok)
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'auth.sso'`).Scan(&denied)
	if ok != 1 || denied != 0 {
		t.Errorf("audit: %d sign-ins, %d denials", ok, denied)
	}
	// ES256 works too, with an uppercase email in the token.
	e.idp.alg = "ES256"
	if _, err := e.signIn(t, map[string]any{"email": "ROOT@example.COM"}); err != nil {
		t.Errorf("ES256: %v", err)
	}
	// A provider that only wants basic authentication gets it, and no secret in the body.
	e.idp.alg, e.idp.authMethods = "RS256", []string{"client_secret_basic"}
	e.svc.Now = func() time.Time { return e.now.Add(time.Hour) } // discovery is looked at again
	e.configure(t, func(i *sso.Input) { i.ClientID = "xcp-panel" })
	if _, err := e.signIn(t, nil); err != nil {
		t.Fatalf("basic: %v", err)
	}
	last := e.idp.tokenCalls[len(e.idp.tokenCalls)-1]
	if last.Get("client_secret") != "" || !strings.HasPrefix(e.idp.tokenAuth[len(e.idp.tokenAuth)-1], "Basic ") {
		t.Errorf("basic auth: %v %v", last, e.idp.tokenAuth)
	}
}

func TestSignInRefusals(t *testing.T) {
	e := newEnv(t)
	// Other logins that share or lack an address.
	for _, l := range []auth.NewLogin{
		{Username: "twin1", Password: pw, Role: store.RoleAdmin, Email: "twin@example.com"},
		{Username: "twin2", Password: pw, Role: store.RoleAdmin, Email: "twin@example.com"},
		{Username: "customer", Password: pw, Role: store.RoleUser, Email: "customer@example.com", AccountID: ""},
		{Username: "staffer", Password: pw, Role: store.RoleAdmin, Email: "staff@example.com", StaffAreas: []string{"dns"}},
		{Username: "locked1", Password: pw, Role: store.RoleAdmin, Email: "locked@example.com"},
	} {
		if _, err := e.au.CreateLogin(ctx, client, nil, l); err != nil {
			t.Fatalf("%s: %v", l.Username, err)
		}
	}
	lk, _ := e.db.LoginByUsername(ctx, "locked1")
	if err := store.SetLoginStatus(ctx, e.db.W, lk.ID, store.LoginLocked); err != nil {
		t.Fatal(err)
	}
	e.configure(t, func(i *sso.Input) { i.AllowedDomains = []string{"example.com"} })
	for name, c := range map[string]struct {
		claims map[string]any
		want   string
		alg    string
	}{
		"wrong nonce":       {map[string]any{"nonce": "another"}, "bad_token", ""},
		"wrong issuer":      {map[string]any{"iss": "https://evil.example"}, "bad_token", ""},
		"wrong audience":    {map[string]any{"aud": "someone-else"}, "bad_token", ""},
		"many audiences":    {map[string]any{"aud": []string{clientID, "other"}}, "bad_token", ""},
		"expired":           {map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}, "bad_token", ""},
		"not valid yet":     {map[string]any{"nbf": time.Now().Add(time.Hour).Unix()}, "bad_token", ""},
		"no expiry":         {map[string]any{"exp": nil}, "bad_token", ""},
		"unsigned":          {nil, "bad_token", "none"},
		"keyed hash":        {nil, "bad_token", "HS256"},
		"no email":          {map[string]any{"email": nil}, "no_email", ""},
		"unverified":        {map[string]any{"email_verified": false}, "email_unverified", ""},
		"no verified claim": {map[string]any{"email_verified": nil}, "email_unverified", ""},
		"other domain":      {map[string]any{"email": "root@other.org"}, "domain_not_allowed", ""},
		"unknown address":   {map[string]any{"email": "nobody@example.com"}, "no_account", ""},
		"two logins":        {map[string]any{"email": "twin@example.com"}, "no_account", ""},
		"a customer":        {map[string]any{"email": "customer@example.com"}, "no_account", ""},
		"a locked admin":    {map[string]any{"email": "locked@example.com"}, "no_account", ""},
	} {
		e.idp.alg = "RS256"
		if c.alg != "" {
			e.idp.alg = c.alg
		}
		tok, err := e.signIn(t, c.claims)
		if tok != "" || code(err) != c.want {
			t.Errorf("%s: token %q, %v (want %s)", name, tok, err, c.want)
		}
	}
	e.idp.alg = "RS256"
	// A string "true" counts as verified; a staff login may sign in.
	if _, err := e.signIn(t, map[string]any{"email_verified": "true", "email": "staff@example.com"}); err != nil {
		t.Errorf("staff with a string claim: %v", err)
	}
	// Signed by another key.
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	e.idp.signWith = other
	if tok, err := e.signIn(t, nil); tok != "" || code(err) != "bad_token" {
		t.Errorf("a forged signature: %q %v", tok, err)
	}
	e.idp.signWith = nil
	// A provider that does not verify addresses may be allowed to say so.
	e.configure(t, func(i *sso.Input) { i.AllowUnverifiedEmail = true })
	if _, err := e.signIn(t, map[string]any{"email_verified": nil}); err != nil {
		t.Errorf("unverified allowed: %v", err)
	}
	var denied int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'auth.sso' AND result = 'denied'`).Scan(&denied)
	if denied < 17 {
		t.Errorf("%d denials in the audit log", denied)
	}
	// No session was made for any refusal: only the two sign-ins and the one with the option.
	var sessions int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	if sessions != 2 {
		t.Errorf("%d sessions", sessions)
	}
}

func TestSupportHelpersAndNonAdminsCannotSignIn(t *testing.T) {
	e := newEnv(t)
	e.configure(t)
	helper, err := e.au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "support0123abcd", Password: pw, Role: store.RoleAdmin, Email: "helper@example.com", Temporary: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = helper
	if _, err := e.signIn(t, map[string]any{"email": "helper@example.com"}); code(err) != "no_account" {
		t.Errorf("a support helper: %v", err)
	}
	user, _ := e.au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "plainuser", Password: pw, Role: store.RoleUser, Email: "plain@example.com"})
	if _, err := e.au.StartSSOSession(ctx, client, user, "x"); err == nil {
		t.Error("a session was started for a customer")
	}
}

var host = strings.TrimSuffix(strings.TrimPrefix(redirect, "https://"), sso.CallbackPath)

func TestCustomersSignInWhenAllowed(t *testing.T) {
	e := newEnv(t)
	mk := func(name, email, role string) *store.Login {
		l, err := e.au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: name, Password: pw, Role: role, Email: email})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	alice := mk("alice", "alice@example.org", store.RoleUser)
	mk("res", "res@example.org", store.RoleReseller)
	mk("two1", "two@example.org", store.RoleUser)
	mk("two2", "Two@example.org", store.RoleReseller)
	mk("imposter", "root@example.com", store.RoleUser) // a customer who took the admin's address
	e.configure(t, func(i *sso.Input) { i.AllowedDomains = []string{"example.com"} })
	if _, err := e.signIn(t, map[string]any{"email": "alice@example.org"}); code(err) != "domain_not_allowed" {
		t.Errorf("a customer while not allowed: %v", err)
	}
	e.configure(t, func(i *sso.Input) {
		i.Customers, i.AllowedDomains, i.AllowUnverifiedEmail = true, []string{"example.com"}, true
	})
	for _, who := range []string{"alice", "res"} {
		token, err := e.signIn(t, map[string]any{"email": who + "@example.org"})
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		if p, err := e.au.Authenticate(ctx, token); err != nil || p.Login.Username != who {
			t.Errorf("%s got %+v %v", who, p, err)
		}
	}
	token, err := e.signIn(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := e.au.Authenticate(ctx, token); p.Login.Username != "root" {
		t.Errorf("the admin's address signs in %s", p.Login.Username)
	}
	if _, err := e.signIn(t, map[string]any{"email": "two@example.org"}); err == nil {
		t.Error("an address two logins share")
	}
	if _, err := e.signIn(t, map[string]any{"email": "alice@example.org", "email_verified": false}); err == nil {
		t.Error("an unverified address of a customer")
	}
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error { return store.SetLoginTOTP(ctx, tx, alice.ID, []byte("x"), nil) }); err != nil {
		t.Fatal(err)
	}
	if _, err := e.signIn(t, map[string]any{"email": "alice@example.org"}); code(err) != "second_factor" {
		t.Errorf("a second factor was skipped: %v", err)
	}
	if !e.svc.Public(ctx, strings.ToUpper(host)).Enabled || e.svc.Public(ctx, "other.example.com").Enabled {
		t.Error("the button belongs to the redirect address's name only")
	}
}

func TestFlowStateIsChecked(t *testing.T) {
	e := newEnv(t)
	e.configure(t)
	to, cookie, _ := e.svc.Start(ctx)
	u, _ := url.Parse(to)
	q := u.Query()
	e.idp.codes["c1"] = codeInfo{challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
	for name, in := range map[string]sso.CallbackInput{
		"no cookie":        {Code: "c1", State: q.Get("state")},
		"garbled cookie":   {Code: "c1", State: q.Get("state"), Cookie: "!!!"},
		"another cookie":   {Code: "c1", State: q.Get("state"), Cookie: "AAAA" + cookie},
		"wrong state":      {Code: "c1", State: "x" + q.Get("state"), Cookie: cookie},
		"no state":         {Code: "c1", Cookie: cookie},
		"no code":          {State: q.Get("state"), Cookie: cookie},
		"a provider error": {Code: "c1", State: q.Get("state"), Cookie: cookie, ProviderError: "access_denied"},
	} {
		want := "bad_state"
		if name == "a provider error" {
			want = "provider_refused"
		}
		if tok, err := e.svc.Callback(ctx, client, in); tok != "" || code(err) != want {
			t.Errorf("%s: %q %v (want %s)", name, tok, err, want)
		}
	}
	// A code the provider does not know, or one tried with another verifier.
	if _, err := e.svc.Callback(ctx, client, sso.CallbackInput{Code: "unknown", State: q.Get("state"), Cookie: cookie}); code(err) != "exchange_failed" {
		t.Errorf("an unknown code: %v", err)
	}
	e.idp.codes["c2"] = codeInfo{challenge: "something-else", nonce: q.Get("nonce")}
	if _, err := e.svc.Callback(ctx, client, sso.CallbackInput{Code: "c2", State: q.Get("state"), Cookie: cookie}); code(err) != "exchange_failed" {
		t.Errorf("a wrong challenge: %v", err)
	}
	// Too late.
	e.now = e.now.Add(11 * time.Minute)
	if _, err := e.svc.Callback(ctx, client, sso.CallbackInput{Code: "c1", State: q.Get("state"), Cookie: cookie}); code(err) != "expired" {
		t.Errorf("an old sign-in: %v", err)
	}
	// The cookie of one sign-in does not serve another's state.
	_, cookie2, _ := e.svc.Start(ctx)
	if _, err := e.svc.Callback(ctx, client, sso.CallbackInput{Code: "c1", State: q.Get("state"), Cookie: cookie2}); code(err) != "bad_state" {
		t.Errorf("mixed sign-ins: %v", err)
	}
}

func TestKeyRotationAndProviderChecks(t *testing.T) {
	e := newEnv(t)
	e.configure(t)
	if _, err := e.signIn(t, nil); err != nil {
		t.Fatal(err)
	}
	hits := e.idp.jwksHit
	// The provider rotates: a token with a new key id is read after one more fetch of the keys, once the
	// keys held are over a minute old (a set fetched a moment ago cannot have what a refetch would bring).
	e.idp.kid = "key-2"
	if _, err := e.signIn(t, nil); code(err) != "bad_token" {
		t.Errorf("a new key id right after fetching the keys: %v", err)
	}
	e.now = e.now.Add(2 * time.Minute)
	if _, err := e.signIn(t, nil); err != nil {
		t.Fatalf("after rotation: %v", err)
	}
	if e.idp.jwksHit <= hits {
		t.Error("the key set was not fetched again")
	}
	// An unknown key id is refetched at most once a minute, however often it comes.
	e.idp.signWith = nil
	e.idp.kid = "unknown"
	e.idp.extraKeys = nil
	e.now = e.now.Add(2 * time.Minute)
	before := e.idp.jwksHit
	for i := 0; i < 3; i++ {
		e.signIn(t, nil)
	}
	if e.idp.jwksHit-before > 2 {
		t.Errorf("the key set was fetched %d times for repeated sign-ins with a key that is not there", e.idp.jwksHit-before)
	}
	// Test: the provider's document and keys.
	e.idp.kid = "key-1"
	r, err := e.svc.Test(ctx, e.admin, "")
	if err != nil || !r.OK || r.Keys != 2 || !strings.HasSuffix(r.TokenEndpoint, "/token") {
		t.Errorf("test: %+v %v", r, err)
	}
	if r, _ := e.svc.Test(ctx, e.admin, "http://127.0.0.1:1"); r.OK || r.Detail == "" {
		t.Errorf("test of nothing: %+v", r)
	}
	if _, err := e.svc.Test(ctx, e.admin, "http://example.com"); err == nil {
		t.Error("a plain http provider off this machine was looked at")
	}
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"issuer":"https://other.example","authorization_endpoint":"https://a.example/a","token_endpoint":"https://a.example/t","jwks_uri":"https://a.example/k"}`)
	}))
	defer liar.Close()
	if r, _ := e.svc.Test(ctx, e.admin, liar.URL); r.OK || !strings.Contains(r.Detail, "says it is") {
		t.Errorf("a provider that names another issuer: %+v", r)
	}
	if _, err := e.svc.Test(ctx, &auth.Principal{Login: &store.Login{Role: store.RoleUser}, Session: &store.Session{}}, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
}
