// Package samlsso is single sign-on of admins through SAML 2.0 (ADM-SEC-13, ADR-0150): the panel is a service provider, the admin's company identity provider
// (Keycloak, Entra ID, Okta, ADFS, ...) proves who signed in. Like the OpenID Connect sign-in (internal/sso) it only ever reaches an existing, active admin login
// whose email matches: no account is made, and no other role can sign in this way.
package samlsso

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

const (
	settingKey = "sso.saml"
	keyAD      = "sso.saml.key"
	flowAD     = "sso.saml.flow"
	flowTTL    = 10 * time.Minute
	// ACSPath is the address the provider posts its answer to, MetadataPath where the panel publishes its metadata (both under the panel's address).
	ACSPath = "/api/v1/auth/saml/acs"
	// MetadataPath is where the panel publishes its SAML metadata.
	MetadataPath = "/api/v1/auth/saml/metadata"
)

// Failure is a sign-in that did not work, with a word the login page can show.
type Failure struct {
	Code   string
	Detail string
}

func (f *Failure) Error() string { return f.Detail }

func fail(code, detail string, args ...any) *Failure {
	return &Failure{Code: code, Detail: fmt.Sprintf(detail, args...)}
}

// Config is what is saved.
type Config struct {
	Enabled        bool     `json:"enabled"`
	PanelURL       string   `json:"panel_url"`       // the address the browser reaches the panel at, https://panel.example.com:2443
	MetadataURL    string   `json:"metadata_url"`    // where the provider publishes its metadata
	MetadataXML    string   `json:"metadata_xml"`    // or the metadata pasted
	Label          string   `json:"label"`           // the button's name
	EmailAttribute string   `json:"email_attribute"` // the attribute that holds the email; empty: the NameID, or email, mail
	AllowedDomains []string `json:"allowed_domains"` // empty: any
	KeySealed      []byte   `json:"key_sealed"`      // the panel's own key pair for this
	CertPEM        string   `json:"cert_pem"`
}

// View is the configuration as the admin sees it.
type View struct {
	Enabled        bool     `json:"enabled"`
	PanelURL       string   `json:"panel_url"`
	MetadataURL    string   `json:"metadata_url"`
	MetadataSet    bool     `json:"metadata_pasted"`
	Label          string   `json:"label"`
	EmailAttribute string   `json:"email_attribute"`
	AllowedDomains []string `json:"allowed_domains"`
	EntityID       string   `json:"entity_id"` // what to give the provider
	ACSURL         string   `json:"acs_url"`   // likewise
	SPMetadataURL  string   `json:"sp_metadata_url"`
}

// Input saves the configuration.
type Input struct {
	Enabled        bool     `json:"enabled"`
	PanelURL       string   `json:"panel_url"`
	MetadataURL    string   `json:"metadata_url"`
	MetadataXML    string   `json:"metadata_xml"`
	Label          string   `json:"label"`
	EmailAttribute string   `json:"email_attribute"`
	AllowedDomains []string `json:"allowed_domains"`
}

// Public is what the login page needs.
type Public struct {
	Enabled bool   `json:"enabled"`
	Label   string `json:"label"`
}

// TestResult is what a look at the provider's metadata found.
type TestResult struct {
	OK       bool   `json:"ok"`
	Detail   string `json:"detail"`
	EntityID string `json:"entity_id,omitempty"`
	SSOURL   string `json:"sso_url,omitempty"`
	Certs    int    `json:"certificates"`
}

// Service is the SAML sign-in.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	auth  *auth.Service
	box   *secretbox.Box
	log   *slog.Logger
	hc    *http.Client
	Now   func() time.Time

	mu      sync.Mutex
	used    map[string]time.Time // request ids already answered: an answer is good once (in memory; a restart forgets, the cookie still expires in ten minutes)
	meta    *saml.EntityDescriptor
	metaKey string
	metaAt  time.Time
}

// New returns the service.
func New(db *store.DB, rec *audit.Recorder, au *auth.Service, box *secretbox.Box, log *slog.Logger) *Service {
	return &Service{db: db, audit: rec, auth: au, box: box, log: log, Now: time.Now, hc: &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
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
		return c, nil
	}
	return c, err
}

func isLoopback(h string) bool {
	ip := net.ParseIP(h)
	return h == "localhost" || (ip != nil && ip.IsLoopback())
}

// secureURL accepts an https address, or http only for this machine.
func secureURL(field, raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, bad(field, "an address like https://panel.example.com:2443")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname())) {
		return nil, bad(field, "must be https (http only for this machine)")
	}
	u.Path = ""
	return u, nil
}

func (in Input) check() (Config, error) {
	c := Config{Enabled: in.Enabled, Label: strings.TrimSpace(in.Label), EmailAttribute: strings.TrimSpace(in.EmailAttribute)}
	u, err := secureURL("panel_url", in.PanelURL)
	if err != nil {
		return c, err
	}
	c.PanelURL = u.String()
	if m := strings.TrimSpace(in.MetadataURL); m != "" {
		mu, err := secureURL2("metadata_url", m)
		if err != nil {
			return c, err
		}
		c.MetadataURL = mu.String()
	}
	c.MetadataXML = strings.TrimSpace(in.MetadataXML)
	if len(c.MetadataXML) > 512<<10 {
		return c, bad("metadata_xml", "up to 512 KiB")
	}
	if c.MetadataURL == "" && c.MetadataXML == "" {
		return c, bad("metadata_url", "the provider's metadata address, or its metadata pasted")
	}
	if c.Label == "" {
		c.Label = "Single sign-on"
	}
	if len(c.Label) > 40 || len(c.EmailAttribute) > 200 {
		return c, bad("label", "a short label")
	}
	for _, d := range in.AllowedDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		if strings.ContainsAny(d, " @/") || !strings.Contains(d, ".") {
			return c, bad("allowed_domains", "domains such as example.com")
		}
		c.AllowedDomains = append(c.AllowedDomains, d)
	}
	return c, nil
}

// secureURL2 is secureURL for an address that has a path (the provider's metadata).
func secureURL2(field, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, bad(field, "the https address of the provider's metadata")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname())) {
		return nil, bad(field, "must be https (http only for this machine)")
	}
	return u, nil
}

func view(c Config) View {
	v := View{Enabled: c.Enabled, PanelURL: c.PanelURL, MetadataURL: c.MetadataURL, MetadataSet: c.MetadataXML != "", Label: c.Label, EmailAttribute: c.EmailAttribute, AllowedDomains: c.AllowedDomains}
	if v.AllowedDomains == nil {
		v.AllowedDomains = []string{}
	}
	if c.PanelURL != "" {
		v.EntityID, v.ACSURL, v.SPMetadataURL = c.PanelURL+MetadataPath, c.PanelURL+ACSPath, c.PanelURL+MetadataPath
	}
	return v
}

// Public tells the login page whether to show the button.
func (s *Service) Public(ctx context.Context) Public {
	c, err := s.load(ctx)
	if err != nil || !c.Enabled {
		return Public{}
	}
	return Public{Enabled: true, Label: c.Label}
}

// Get returns the configuration.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (View, error) {
	if err := admin(p); err != nil {
		return View{}, err
	}
	c, err := s.load(ctx)
	return view(c), err
}

func event(c auth.Client, p *auth.Principal, action string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK, TargetType: "sso", TargetID: "saml", Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Save stores the configuration and makes the panel's key pair the first time.
func (s *Service) Save(ctx context.Context, cl auth.Client, p *auth.Principal, in Input) (View, error) {
	if err := admin(p); err != nil {
		return View{}, err
	}
	c, err := in.check()
	if err != nil {
		return View{}, err
	}
	old, err := s.load(ctx)
	if err != nil {
		return View{}, err
	}
	c.KeySealed, c.CertPEM = old.KeySealed, old.CertPEM
	if len(c.KeySealed) == 0 {
		if c.KeySealed, c.CertPEM, err = s.newKeyPair(c.PanelURL); err != nil {
			return View{}, err
		}
	}
	if c.Enabled {
		if _, err := s.metadata(ctx, c, true); err != nil {
			return View{}, bad("metadata_url", "the provider's metadata cannot be used: "+err.Error())
		}
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, settingKey, c); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "sso.saml_save", map[string]any{"enabled": c.Enabled, "metadata_url": c.MetadataURL}))
	}); err != nil {
		return View{}, err
	}
	s.forget()
	return view(c), nil
}

func (s *Service) forget() {
	s.mu.Lock()
	s.meta, s.metaKey = nil, ""
	s.mu.Unlock()
}

// newKeyPair makes the panel's RSA key and a self-signed certificate (the provider verifies requests and encrypts to it only when it wants to).
func (s *Service) newKeyPair(panelURL string) (sealed []byte, certPEM string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	now := s.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "XCP SAML " + strings.TrimPrefix(strings.TrimPrefix(panelURL, "https://"), "http://")},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, "", err
	}
	keyDER := x509.MarshalPKCS1PrivateKey(key)
	return s.box.Seal(keyDER, []byte(keyAD)), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// metadata returns the provider's metadata, fetched or parsed, cached for an hour.
func (s *Service) metadata(ctx context.Context, c Config, force bool) (*saml.EntityDescriptor, error) {
	key := c.MetadataURL + "\x00" + c.MetadataXML
	s.mu.Lock()
	defer s.mu.Unlock()
	if !force && s.meta != nil && s.metaKey == key && s.Now().Sub(s.metaAt) < time.Hour {
		return s.meta, nil
	}
	var raw []byte
	if c.MetadataXML != "" {
		raw = []byte(c.MetadataXML)
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.MetadataURL, nil)
		if err != nil {
			return nil, err
		}
		res, err := s.hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("the provider answered %s", res.Status)
		}
		if raw, err = io.ReadAll(io.LimitReader(res.Body, 1<<20)); err != nil {
			return nil, err
		}
	}
	md, err := samlsp.ParseMetadata(raw)
	if err != nil {
		return nil, fmt.Errorf("not SAML metadata: %w", err)
	}
	if len(md.IDPSSODescriptors) == 0 {
		return nil, errors.New("the metadata describes no identity provider")
	}
	s.meta, s.metaKey, s.metaAt = md, key, s.Now()
	return md, nil
}

// provider builds the service provider from the configuration.
func (s *Service) provider(ctx context.Context, c Config) (*saml.ServiceProvider, error) {
	if !c.Enabled {
		return nil, fail("not_enabled", "SAML sign-in is not switched on")
	}
	md, err := s.metadata(ctx, c, false)
	if err != nil {
		return nil, fail("provider_unreachable", "%v", err)
	}
	der, err := s.box.Open(c.KeySealed, []byte(keyAD))
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS1PrivateKey(der)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode([]byte(c.CertPEM))
	if blk == nil {
		return nil, errors.New("no certificate")
	}
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, err
	}
	meta, _ := url.Parse(c.PanelURL + MetadataPath)
	acs, _ := url.Parse(c.PanelURL + ACSPath)
	return &saml.ServiceProvider{
		EntityID: c.PanelURL + MetadataPath, Key: key, Certificate: cert, MetadataURL: *meta, AcsURL: *acs, IDPMetadata: md,
		AuthnNameIDFormat: saml.UnspecifiedNameIDFormat, AllowIDPInitiated: false, DefaultRedirectURI: "/",
	}, nil
}

// SPMetadata is the panel's metadata, for the provider.
func (s *Service) SPMetadata(ctx context.Context) ([]byte, error) {
	c, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	if c.PanelURL == "" || len(c.KeySealed) == 0 {
		return nil, store.ErrNotFound
	}
	blk, _ := pem.Decode([]byte(c.CertPEM))
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, err
	}
	meta, _ := url.Parse(c.PanelURL + MetadataPath)
	acs, _ := url.Parse(c.PanelURL + ACSPath)
	sp := saml.ServiceProvider{EntityID: c.PanelURL + MetadataPath, Certificate: cert, MetadataURL: *meta, AcsURL: *acs, AuthnNameIDFormat: saml.UnspecifiedNameIDFormat}
	return xml.MarshalIndent(sp.Metadata(), "", "  ")
}

// Test reads the provider's metadata and says what it found.
func (s *Service) Test(ctx context.Context, p *auth.Principal, in Input) (TestResult, error) {
	if err := admin(p); err != nil {
		return TestResult{}, err
	}
	c := Config{MetadataURL: strings.TrimSpace(in.MetadataURL), MetadataXML: strings.TrimSpace(in.MetadataXML)}
	if c.MetadataURL != "" {
		if _, err := secureURL2("metadata_url", c.MetadataURL); err != nil {
			return TestResult{}, err
		}
	}
	if c.MetadataURL == "" && c.MetadataXML == "" {
		return TestResult{}, bad("metadata_url", "the provider's metadata address, or its metadata pasted")
	}
	md, err := s.metadata(ctx, c, true)
	if err != nil {
		return TestResult{Detail: err.Error()}, nil //nolint:nilerr // a provider that cannot be used is the answer of the test, not a failure of it
	}
	s.forget()
	idp := md.IDPSSODescriptors[0]
	r := TestResult{OK: true, Detail: "the metadata can be used", EntityID: md.EntityID}
	for _, e := range idp.SingleSignOnServices {
		if e.Binding == saml.HTTPRedirectBinding {
			r.SSOURL = e.Location
		}
	}
	for _, k := range idp.KeyDescriptors {
		if k.Use == "" || k.Use == "signing" {
			r.Certs++
		}
	}
	if r.SSOURL == "" {
		return TestResult{Detail: "the provider offers no HTTP-Redirect sign-in address", EntityID: md.EntityID}, nil
	}
	if r.Certs == 0 {
		return TestResult{Detail: "the provider publishes no signing certificate", EntityID: md.EntityID, SSOURL: r.SSOURL}, nil
	}
	return r, nil
}

type flow struct {
	ID      string `json:"i"`
	Expires int64  `json:"e"`
}

// Start begins a sign-in: the address to send the browser to, and the cookie that remembers the request's id (sealed, ten minutes).
func (s *Service) Start(ctx context.Context) (redirect, cookie string, err error) {
	c, err := s.load(ctx)
	if err != nil {
		return "", "", err
	}
	sp, err := s.provider(ctx, c)
	if err != nil {
		return "", "", err
	}
	req, err := sp.MakeAuthenticationRequest(sp.GetSSOBindingLocation(saml.HTTPRedirectBinding), saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", fail("failed", "%v", err)
	}
	relay := randomState()
	u, err := req.Redirect(relay, sp)
	if err != nil {
		return "", "", fail("failed", "%v", err)
	}
	raw, _ := json.Marshal(flow{ID: req.ID, Expires: s.Now().Add(flowTTL).Unix()})
	return u.String(), base64.RawURLEncoding.EncodeToString(s.box.Seal(raw, []byte(flowAD))), nil
}

func randomState() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Callback is the provider's answer (the browser posts it): it checks the signed response and signs the admin in.
func (s *Service) Callback(ctx context.Context, cl auth.Client, r *http.Request, cookie string) (token string, err error) {
	who := ""
	defer func() {
		e := event(cl, &auth.Principal{Login: &store.Login{ID: "sso"}, Session: &store.Session{}}, "sso.saml_login", map[string]any{"email": who})
		if err != nil {
			e.Result = audit.ResultDenied
			e.Details["reason"] = err.Error()
		}
		_ = s.audit.Record(context.WithoutCancel(ctx), e)
	}()
	c, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	sp, err := s.provider(ctx, c)
	if err != nil {
		return "", err
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie)
	if err != nil || cookie == "" {
		return "", fail("expired", "the sign-in was not started here, or it took too long")
	}
	plain, err := s.box.Open(raw, []byte(flowAD))
	var f flow
	if err != nil || json.Unmarshal(plain, &f) != nil || s.Now().Unix() > f.Expires {
		return "", fail("expired", "the sign-in was not started here, or it took too long")
	}
	if err := r.ParseForm(); err != nil {
		return "", fail("failed", "unreadable answer")
	}
	if !s.claim(f.ID) {
		return "", fail("bad_response", "this sign-in was already answered")
	}
	as, err := sp.ParseResponse(r, []string{f.ID})
	if err != nil {
		detail := fmt.Sprintf("%v", err)
		var ire *saml.InvalidResponseError
		if errors.As(err, &ire) && ire.PrivateErr != nil {
			detail = ire.PrivateErr.Error() // for the server log only: the browser is told nothing of why
		}
		s.log.Warn("saml response refused", "err", detail)
		return "", fail("bad_response", "the provider's answer was not accepted")
	}
	email := s.emailOf(c, as)
	who = email
	if email == "" || !strings.Contains(email, "@") {
		return "", fail("no_email", "the provider sent no email address (set the attribute that holds it)")
	}
	if len(c.AllowedDomains) > 0 {
		dom := strings.ToLower(email[strings.LastIndexByte(email, '@')+1:])
		if !slices.Contains(c.AllowedDomains, dom) {
			return "", fail("domain_not_allowed", "addresses of %q may not sign in here", dom)
		}
	}
	l, err := s.auth.SSOLoginFor(ctx, email)
	if errors.Is(err, auth.ErrNoSSOLogin) {
		return "", fail("no_account", "no admin login has this email address")
	}
	if err != nil {
		return "", err
	}
	return s.auth.StartSSOSession(ctx, cl, l, "saml:"+sp.IDPMetadata.EntityID)
}

// emailOf finds the email in the assertion: the configured attribute, else the usual names, else a NameID that looks like an address.
func (s *Service) emailOf(c Config, as *saml.Assertion) string {
	names := []string{"email", "mail", "emailaddress", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", "urn:oid:0.9.2342.19200300.100.1.3"}
	if c.EmailAttribute != "" {
		names = []string{strings.ToLower(c.EmailAttribute)}
	}
	for _, st := range as.AttributeStatements {
		for _, a := range st.Attributes {
			if slices.Contains(names, strings.ToLower(a.Name)) || slices.Contains(names, strings.ToLower(a.FriendlyName)) {
				for _, v := range a.Values {
					if v := strings.TrimSpace(v.Value); v != "" {
						return v
					}
				}
			}
		}
	}
	if c.EmailAttribute == "" && as.Subject != nil && as.Subject.NameID != nil {
		return strings.TrimSpace(as.Subject.NameID.Value)
	}
	return ""
}

// claim marks a request id as used and reports whether it was free.
func (s *Service) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	for k, t := range s.used {
		if now.After(t) {
			delete(s.used, k)
		}
	}
	if s.used == nil {
		s.used = map[string]time.Time{}
	}
	if _, taken := s.used[id]; taken {
		return false
	}
	s.used[id] = now.Add(flowTTL)
	return true
}
