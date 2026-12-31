// Package sso lets admins sign in through an OpenID Connect identity provider such as Google, Microsoft or
// Keycloak (ADM-SEC-13, ADR-0109). The authorization code flow with PKCE; the ID token is checked against the
// provider's published keys; the person it names is matched to an existing login by email, never made: an admin's, and when allowed a customer's or
// reseller's (ADR-0253).
package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// CallbackPath is where the identity provider sends the browser back; the redirect URI ends with it.
const CallbackPath = "/api/v1/auth/oidc/callback"

const (
	settingKey  = "sso.oidc"
	flowAD      = "sso-flow"
	secretAD    = "sso-client-secret" //nolint:gosec // G101: a label for sealing, not a credential
	flowTTL     = 10 * time.Minute
	cacheTTL    = 10 * time.Minute
	maxReply    = 1 << 20
	scopes      = "openid email profile"
	maxDomains  = 20
	maxLabel    = 40
	maxFieldLen = 400
	// keyRefetch is the shortest time between two fetches of the key set because of an unknown key id.
	keyRefetch = time.Minute
)

// Failure is a sign-in that did not work; Code says why in a word the login page can show.
type Failure struct {
	Code   string
	Detail string
}

func (f *Failure) Error() string { return f.Detail }

func fail(code, detail string, args ...any) *Failure {
	return &Failure{Code: code, Detail: fmt.Sprintf(detail, args...)}
}

// Config is the stored configuration.
type Config struct {
	Enabled              bool     `json:"enabled"`
	Issuer               string   `json:"issuer"`
	ClientID             string   `json:"client_id"`
	SecretSealed         []byte   `json:"secret_sealed"`
	Label                string   `json:"label"`
	RedirectURI          string   `json:"redirect_uri"`
	AllowedDomains       []string `json:"allowed_domains"`
	AllowUnverifiedEmail bool     `json:"allow_unverified_email"`
	Customers            bool     `json:"customers"` // resellers and customers may sign in too (ADR-0253)
}

// View is the configuration as the admin sees it: never the client secret.
type View struct {
	Enabled              bool     `json:"enabled"`
	Issuer               string   `json:"issuer"`
	ClientID             string   `json:"client_id"`
	SecretSet            bool     `json:"secret_set"`
	Label                string   `json:"label"`
	RedirectURI          string   `json:"redirect_uri"`
	AllowedDomains       []string `json:"allowed_domains"`
	AllowUnverifiedEmail bool     `json:"allow_unverified_email"`
	Customers            bool     `json:"customers"` // resellers and customers may sign in too (ADR-0253)
	CallbackPath         string   `json:"callback_path"`
}

// Input saves the configuration. An empty client secret keeps the saved one.
type Input struct {
	Enabled              bool     `json:"enabled"`
	Issuer               string   `json:"issuer"`
	ClientID             string   `json:"client_id"`
	ClientSecret         string   `json:"client_secret"`
	Label                string   `json:"label"`
	RedirectURI          string   `json:"redirect_uri"`
	AllowedDomains       []string `json:"allowed_domains"`
	AllowUnverifiedEmail bool     `json:"allow_unverified_email"`
	Customers            bool     `json:"customers"` // resellers and customers may sign in too (ADR-0253)
}

// Public is what the login page needs.
type Public struct {
	Enabled bool   `json:"enabled"`
	Label   string `json:"label"`
}

// TestResult is what a look at the provider found.
type TestResult struct {
	OK                    bool   `json:"ok"`
	Detail                string `json:"detail"`
	AuthorizationEndpoint string `json:"authorization_endpoint,omitempty"`
	TokenEndpoint         string `json:"token_endpoint,omitempty"`
	Keys                  int    `json:"keys"`
}

type discovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	AuthMethods           []string `json:"token_endpoint_auth_methods_supported"`
}

// Service keeps the configuration and runs the sign-in.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	auth  *auth.Service
	box   *secretbox.Box
	log   *slog.Logger
	http  *http.Client
	Now   func() time.Time

	mu       sync.Mutex
	disc     map[string]cachedDisc
	keys     map[string]cachedKeys
	refetchd map[string]time.Time
}

type cachedDisc struct {
	d  discovery
	at time.Time
}

type cachedKeys struct {
	k  []jwk
	at time.Time
}

// New returns the service.
func New(db *store.DB, rec *audit.Recorder, au *auth.Service, box *secretbox.Box, log *slog.Logger) *Service {
	return &Service{
		db: db, audit: rec, auth: au, box: box, log: log, Now: time.Now, http: newClient(),
		disc: map[string]cachedDisc{}, keys: map[string]cachedKeys{}, refetchd: map[string]time.Time{},
	}
}

func newClient() *http.Client {
	return &http.Client{
		Timeout:       15 * time.Second,
		Transport:     &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func (s *Service) load(ctx context.Context) (Config, error) {
	var c Config
	err := s.db.GetSetting(ctx, settingKey, &c)
	if errors.Is(err, store.ErrNotFound) {
		return Config{AllowedDomains: []string{}}, nil
	}
	return c, err
}

func view(c Config) View {
	d := c.AllowedDomains
	if d == nil {
		d = []string{}
	}
	return View{
		Enabled: c.Enabled, Issuer: c.Issuer, ClientID: c.ClientID, SecretSet: len(c.SecretSealed) > 0, Label: c.Label, RedirectURI: c.RedirectURI,
		AllowedDomains: d, AllowUnverifiedEmail: c.AllowUnverifiedEmail, Customers: c.Customers, CallbackPath: CallbackPath,
	}
}

// Public tells the login page at host whether to offer the button.
func (s *Service) Public(ctx context.Context, host string) Public {
	c, err := s.load(ctx)
	if u, uerr := url.Parse(c.RedirectURI); uerr != nil || !strings.EqualFold(u.Hostname(), hostOnly(host)) { // the provider sends the browser there: under another name the sign-in cannot finish
		return Public{}
	}
	if err != nil || !c.Enabled || c.Issuer == "" || len(c.SecretSealed) == 0 {
		return Public{}
	}
	return Public{Enabled: true, Label: c.Label}
}

// Get returns the configuration to an admin.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (View, error) {
	if err := admin(p); err != nil {
		return View{}, err
	}
	c, err := s.load(ctx)
	return view(c), err
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// secureURL accepts an https address, or an http one on the same machine (a provider such as Keycloak running beside the panel).
func secureURL(field, raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(raw) > maxFieldLen ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return nil, bad(field, "an https address")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname())) {
		return nil, bad(field, "an https address (http only for this machine)")
	}
	return u, nil
}

func (in Input) check() (Config, error) {
	var c Config
	issuer, err := secureURL("issuer", in.Issuer)
	if err != nil {
		return c, err
	}
	if issuer.RawQuery != "" {
		return c, bad("issuer", "the issuer address of the provider, without a query")
	}
	redirect, err := secureURL("redirect_uri", in.RedirectURI)
	if err != nil {
		return c, err
	}
	if redirect.Path != CallbackPath || redirect.RawQuery != "" {
		return c, bad("redirect_uri", "this panel's address ending with "+CallbackPath)
	}
	id := strings.TrimSpace(in.ClientID)
	if id == "" || len(id) > maxFieldLen || strings.ContainsFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return c, bad("client_id", "the client id from the provider")
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "single sign-on"
	}
	if len(label) > maxLabel || strings.ContainsFunc(label, unicode.IsControl) {
		return c, bad("label", "a short name for the button")
	}
	if len(in.AllowedDomains) > maxDomains {
		return c, bad("allowed_domains", fmt.Sprintf("at most %d domains", maxDomains))
	}
	domains := []string{}
	for _, d := range in.AllowedDomains {
		n, err := validate.Domain(strings.TrimSpace(d))
		if err != nil {
			return c, bad("allowed_domains", d+" is not a domain")
		}
		domains = append(domains, n)
	}
	return Config{
		Enabled: in.Enabled, Issuer: strings.TrimSpace(in.Issuer), ClientID: id, Label: label, RedirectURI: strings.TrimSpace(in.RedirectURI),
		AllowedDomains: domains, AllowUnverifiedEmail: in.AllowUnverifiedEmail, Customers: in.Customers,
	}, nil
}

func event(c auth.Client, p *auth.Principal, action string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK, TargetType: "sso", TargetID: "oidc", Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Save stores the configuration. A provider that is switched on needs a client secret.
func (s *Service) Save(ctx context.Context, cl auth.Client, p *auth.Principal, in Input) (View, error) {
	if err := admin(p); err != nil {
		return View{}, err
	}
	cfg, err := in.check()
	if err != nil {
		return View{}, err
	}
	old, err := s.load(ctx)
	if err != nil {
		return View{}, err
	}
	cfg.SecretSealed = old.SecretSealed
	if sec := strings.TrimSpace(in.ClientSecret); sec != "" {
		if len(sec) > maxFieldLen || strings.ContainsFunc(sec, unicode.IsControl) {
			return View{}, bad("client_secret", "the client secret from the provider")
		}
		cfg.SecretSealed = s.box.Seal([]byte(sec), []byte(secretAD))
	}
	if cfg.Enabled && len(cfg.SecretSealed) == 0 {
		return View{}, bad("client_secret", "needed before single sign-on is switched on")
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, settingKey, cfg); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "sso.configure", map[string]any{
			"enabled": cfg.Enabled, "issuer": cfg.Issuer, "client_id": cfg.ClientID, "secret_changed": strings.TrimSpace(in.ClientSecret) != "", "domains": cfg.AllowedDomains, "customers": cfg.Customers,
		}))
	})
	if err != nil {
		return View{}, err
	}
	s.forget()
	return view(cfg), nil
}

func (s *Service) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disc, s.keys = map[string]cachedDisc{}, map[string]cachedKeys{}
}

func (s *Service) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "XCP-sso/1")
	resp, err := s.http.Do(req)
	if err != nil {
		return errors.New("the provider could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the provider answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil || json.Unmarshal(b, out) != nil {
		return errors.New("the provider's answer could not be read")
	}
	return nil
}

// discover reads (or recalls) the provider's configuration document.
func (s *Service) discover(ctx context.Context, issuer string) (discovery, error) {
	s.mu.Lock()
	if c, ok := s.disc[issuer]; ok && s.Now().Sub(c.at) < cacheTTL {
		s.mu.Unlock()
		return c.d, nil
	}
	s.mu.Unlock()
	var d discovery
	if err := s.get(ctx, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		return d, err
	}
	if d.Issuer != issuer {
		return d, fmt.Errorf("the provider says it is %q, not %q", d.Issuer, issuer)
	}
	for _, e := range []string{d.AuthorizationEndpoint, d.TokenEndpoint, d.JWKSURI} {
		if _, err := secureURL("endpoint", e); err != nil {
			return d, errors.New("the provider's endpoints are not https addresses")
		}
	}
	s.mu.Lock()
	s.disc[issuer] = cachedDisc{d, s.Now()}
	s.mu.Unlock()
	return d, nil
}

func (s *Service) keySet(ctx context.Context, d discovery, force bool) ([]jwk, error) {
	s.mu.Lock()
	c, ok := s.keys[d.JWKSURI]
	if ok && !force && s.Now().Sub(c.at) < cacheTTL {
		s.mu.Unlock()
		return c.k, nil
	}
	if force && s.Now().Sub(s.refetchd[d.JWKSURI]) < keyRefetch {
		s.mu.Unlock()
		return c.k, nil
	}
	s.refetchd[d.JWKSURI] = s.Now()
	s.mu.Unlock()
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := s.get(ctx, d.JWKSURI, &set); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.keys[d.JWKSURI] = cachedKeys{set.Keys, s.Now()}
	s.mu.Unlock()
	return set.Keys, nil
}

// Test looks at the provider the input names: its configuration document and its keys.
func (s *Service) Test(ctx context.Context, p *auth.Principal, issuer string) (TestResult, error) {
	if err := admin(p); err != nil {
		return TestResult{}, err
	}
	if issuer == "" {
		c, err := s.load(ctx)
		if err != nil {
			return TestResult{}, err
		}
		issuer = c.Issuer
	}
	u, err := secureURL("issuer", issuer)
	if err != nil {
		return TestResult{}, err
	}
	issuer = strings.TrimSpace(u.String())
	s.mu.Lock()
	delete(s.disc, issuer) // look at it afresh
	s.mu.Unlock()
	d, err := s.discover(ctx, issuer)
	if err != nil {
		return TestResult{Detail: err.Error()}, nil //nolint:nilerr // the answer says what is wrong
	}
	ks, err := s.keySet(ctx, d, false)
	if err != nil {
		return TestResult{Detail: err.Error(), AuthorizationEndpoint: d.AuthorizationEndpoint, TokenEndpoint: d.TokenEndpoint}, nil //nolint:nilerr // the answer says what is wrong
	}
	n := 0
	for _, k := range ks {
		if _, err := k.publicKey(); err == nil {
			n++
		}
	}
	if n == 0 {
		return TestResult{Detail: "the provider publishes no key the panel can use (RSA or P-256)", AuthorizationEndpoint: d.AuthorizationEndpoint, TokenEndpoint: d.TokenEndpoint}, nil
	}
	return TestResult{OK: true, Detail: "the provider answers and publishes its keys", AuthorizationEndpoint: d.AuthorizationEndpoint, TokenEndpoint: d.TokenEndpoint, Keys: n}, nil
}

type flow struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Start begins a sign-in: it returns the address to send the browser to and the value of the cookie that
// remembers the sign-in (state, nonce and PKCE verifier, sealed, for ten minutes).
func (s *Service) Start(ctx context.Context) (redirect, cookie string, err error) {
	c, err := s.load(ctx)
	if err != nil {
		return "", "", err
	}
	if !c.Enabled || len(c.SecretSealed) == 0 {
		return "", "", fail("not_enabled", "single sign-on is not switched on")
	}
	d, err := s.discover(ctx, c.Issuer)
	if err != nil {
		return "", "", fail("provider_unreachable", "%v", err)
	}
	f := flow{State: random(24), Nonce: random(24), Verifier: random(48), Expires: s.Now().Add(flowTTL).Unix()}
	sum := sha256.Sum256([]byte(f.Verifier))
	raw, _ := json.Marshal(f)
	u, _ := url.Parse(d.AuthorizationEndpoint)
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", c.RedirectURI)
	q.Set("scope", scopes)
	q.Set("state", f.State)
	q.Set("nonce", f.Nonce)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), base64.RawURLEncoding.EncodeToString(s.box.Seal(raw, []byte(flowAD))), nil
}

// CallbackInput is what the browser brings back.
type CallbackInput struct {
	Code          string
	State         string
	ProviderError string // the error parameter the provider sent instead of a code
	Cookie        string // the value Start returned
}

// Callback finishes a sign-in and returns the session token of the admin login it names.
func (s *Service) Callback(ctx context.Context, cl auth.Client, in CallbackInput) (string, error) {
	token, who, err := s.callback(ctx, cl, in)
	if err != nil {
		var f *Failure
		code := "failed"
		if errors.As(err, &f) {
			code = f.Code
		}
		s.auth.RecordSSODenied(ctx, cl, code, who)
		return "", err
	}
	return token, nil
}

func (s *Service) callback(ctx context.Context, cl auth.Client, in CallbackInput) (token, who string, err error) {
	c, err := s.load(ctx)
	if err != nil {
		return "", "", err
	}
	if !c.Enabled || len(c.SecretSealed) == 0 {
		return "", "", fail("not_enabled", "single sign-on is not switched on")
	}
	if in.ProviderError != "" {
		return "", "", fail("provider_refused", "the provider did not sign you in (%s)", truncate(in.ProviderError, 60))
	}
	sealed, err := base64.RawURLEncoding.DecodeString(in.Cookie)
	if err != nil || in.Cookie == "" {
		return "", "", fail("bad_state", "this sign-in was not started here, or took too long")
	}
	raw, err := s.box.Open(sealed, []byte(flowAD))
	var f flow
	if err != nil || json.Unmarshal(raw, &f) != nil {
		return "", "", fail("bad_state", "this sign-in was not started here, or took too long")
	}
	if s.Now().Unix() > f.Expires {
		return "", "", fail("expired", "the sign-in took too long: try again")
	}
	if in.State == "" || subtle.ConstantTimeCompare([]byte(in.State), []byte(f.State)) != 1 || in.Code == "" {
		return "", "", fail("bad_state", "this sign-in was not started here, or took too long")
	}
	d, err := s.discover(ctx, c.Issuer)
	if err != nil {
		return "", "", fail("provider_unreachable", "%v", err)
	}
	secret, err := s.box.Open(c.SecretSealed, []byte(secretAD))
	if err != nil {
		return "", "", err
	}
	idToken, err := s.exchange(ctx, c, d, string(secret), in.Code, f.Verifier)
	if err != nil {
		return "", "", err
	}
	cl2, err := s.verify(ctx, d, c, idToken, f.Nonce)
	if err != nil {
		return "", "", err
	}
	who = cl2.Email
	if cl2.Email == "" {
		return "", "", fail("no_email", "the provider did not give an email address")
	}
	if c.Customers && cl2.emailVerified() {
		switch l, err := s.auth.SSOCustomerFor(ctx, cl2.Email); {
		case errors.Is(err, auth.ErrSSOSecondFactor):
			return "", who, fail("second_factor", "this login uses two-step verification: sign in with the password")
		case err == nil:
			token, err = s.auth.StartSSOCustomerSession(ctx, cl, l, c.Issuer)
			return token, who, err
		case !errors.Is(err, auth.ErrNoSSOLogin):
			return "", who, err
		}
	}
	if !cl2.emailVerified() && !c.AllowUnverifiedEmail {
		return "", who, fail("email_unverified", "the provider has not verified this email address")
	}
	if len(c.AllowedDomains) > 0 {
		at := strings.LastIndexByte(cl2.Email, '@')
		dom := ""
		if at >= 0 {
			dom = strings.ToLower(cl2.Email[at+1:])
		}
		allowed := false
		for _, a := range c.AllowedDomains {
			allowed = allowed || a == dom
		}
		if !allowed {
			return "", who, fail("domain_not_allowed", "addresses of %q may not sign in here", dom)
		}
	}
	l, err := s.auth.SSOLoginFor(ctx, cl2.Email)
	if errors.Is(err, auth.ErrNoSSOLogin) {
		return "", who, fail("no_account", "no login has this email address, or more than one has")
	}
	if err != nil {
		return "", who, err
	}
	token, err = s.auth.StartSSOSession(ctx, cl, l, c.Issuer)
	if err != nil {
		return "", who, err
	}
	return token, who, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// exchange trades the code for the ID token.
func (s *Service) exchange(ctx context.Context, c Config, d discovery, secret, code, verifier string) (string, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.RedirectURI}, "code_verifier": {verifier}}
	basic := len(d.AuthMethods) > 0 && !contains(d.AuthMethods, "client_secret_post") && contains(d.AuthMethods, "client_secret_basic")
	if !basic {
		form.Set("client_id", c.ClientID)
		form.Set("client_secret", secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fail("exchange_failed", "the sign-in could not be completed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic {
		req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(secret))
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return "", fail("provider_unreachable", "the provider could not be reached")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	var out struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &out) != nil || out.IDToken == "" {
		return "", fail("exchange_failed", "the provider did not accept the sign-in (%s)", truncate(out.Error, 60))
	}
	return out.IDToken, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// verify checks the ID token's signature against the provider's keys, fetching them again once if its key is new.
func (s *Service) verify(ctx context.Context, d discovery, c Config, raw, nonce string) (*claims, error) {
	keys, err := s.keySet(ctx, d, false)
	if err != nil {
		return nil, fail("provider_unreachable", "%v", err)
	}
	cl, err := verifyToken(raw, keys)
	if err != nil {
		if keys, ferr := s.keySet(ctx, d, true); ferr == nil {
			cl, err = verifyToken(raw, keys)
		}
	}
	if err != nil {
		return nil, fail("bad_token", "%v", err)
	}
	if err := checkClaims(cl, c.Issuer, c.ClientID, nonce, s.Now()); err != nil {
		return nil, fail("bad_token", "%v", err)
	}
	return cl, nil
}

// hostOnly drops the port: cookies ignore it, so the panel is the same with and without one (ADR-0260).
func hostOnly(h string) string {
	if n, _, err := net.SplitHostPort(h); err == nil {
		return n
	}
	return h
}
