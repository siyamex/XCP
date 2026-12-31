package ssl

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

const pw = "correct horse battery"

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
)

// testCA signs whatever names it is asked for, like a permissive ACME CA.
type testCA struct {
	key    *ecdsa.PrivateKey
	cert   *x509.Certificate
	mu     sync.Mutex
	issued [][]string
	fail   string   // names containing this fail
	nodes  []string // "names@node" of every issue
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return &testCA{key: key, cert: c}
}

func (ca *testCA) sign(names []string, pub crypto.PublicKey, notAfter time.Time) (string, error) {
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Minute), NotAfter: notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, pub, ca.key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})), nil
}

// setFail makes issuing fail for names containing s ("" = never).
func (ca *testCA) setFail(s string) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	ca.fail = s
}

// issuedNames returns the names of every certificate issued so far.
func (ca *testCA) issuedNames() [][]string {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	return slices.Clone(ca.issued)
}

func (ca *testCA) Issue(ctx context.Context, names []string, key crypto.Signer) (string, error) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	n, _ := store.NodeFrom(ctx)
	ca.nodes = append(ca.nodes, strings.Join(names, " ")+"@"+n)
	if ca.fail != "" && strings.Contains(strings.Join(names, " "), ca.fail) {
		return "", errors.New("urn:ietf:params:acme:error:unauthorized: invalid response from the server")
	}
	ca.issued = append(ca.issued, slices.Clone(names))
	return ca.sign(names, key.Public(), time.Now().Add(90*24*time.Hour))
}

// pair is a certificate for names signed by the test CA, and its key, as PEM.
func (ca *testCA) pair(t *testing.T, names ...string) (string, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cert, err := ca.sign(names, &key.PublicKey, time.Now().Add(200*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	return cert, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

type env struct {
	svc   *Service
	doms  *domains.Service
	accts *accounts.Service
	plans *plans.Service
	db    *store.DB
	q     *jobs.Queue
	fake  *agentrpc.Fake
	ca    *testCA
	admin *auth.Principal
	pkgID string
	hosts zones.StaticHosts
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
		SessionIdle: time.Hour, SessionMax: time.Hour,
		Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	pl := plans.NewService(db, rec)
	if err := pl.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	l, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "root", Password: pw, Role: store.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	admin := &auth.Principal{Login: l, Session: &store.Session{}}
	pkgs, _ := pl.ListPackages(ctx, admin)
	fake := agentrpc.NewFake()
	q := jobs.NewQueue(db)
	// Everything below points to this server, except other.net and www.shop.net.
	hosts := zones.StaticHosts{}
	for _, n := range []string{"example.com", "www.example.com", "shop.net", "panel.example.com", "bob.example"} {
		hosts[n] = []string{"192.0.2.10"}
	}
	hosts["other.net"] = []string{"198.51.100.99"}
	zs := zones.NewService(db, rec, pl, q, fake, hosts)
	if err := db.SetSetting(ctx, "dns", zones.Settings{IPv4: "192.0.2.10", TTL: 3600, Template: zones.DefaultTemplate()}); err != nil {
		t.Fatal(err)
	}
	doms := domains.NewService(db, rec, pl, q, fake, zs, domains.StaticTXT{}, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, doms, zs)
	svc := NewService(db, rec, pl, q, fake, doms, zs, box, hosts, Options{ChallengeDir: t.TempDir()})
	ca := newTestCA(t)
	svc.newIssuer = func(context.Context, Settings) (issuer, error) { return ca, nil }
	if _, err := svc.SaveSettings(ctx, client, admin, SettingsInput{Enabled: true, Provider: ProviderLetsEncryptStaging, Hostname: "panel.example.com"}); err != nil {
		t.Fatal(err)
	}
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	accts.RegisterJobs(w)
	doms.RegisterJobs(w)
	zs.RegisterJobs(w)
	svc.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return &env{svc: svc, doms: doms, accts: accts, plans: pl, db: db, q: q, fake: fake, ca: ca, admin: admin, pkgID: pkgs[0].ID, hosts: hosts}
}

func (e *env) waitJob(t *testing.T, id string) *jobs.Job {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		j, err := e.q.Get(ctx, id)
		if err == nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			if j.Status == jobs.StatusFailed {
				t.Fatalf("job %s (%s) failed: %s", id, j.Kind, j.Error)
			}
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *env) account(t *testing.T, user, domain string) (accounts.Account, *auth.Principal) {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: domain, PackageID: e.pkgID, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, a.JobID)
	l, _ := e.db.AccountLogin(ctx, a.ID)
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
}

func (e *env) run(t *testing.T, p *auth.Principal, accountID string) result {
	t.Helper()
	id, err := e.svc.Run(ctx, client, p, accountID)
	if err != nil {
		t.Fatal(err)
	}
	var res result
	if err := json.Unmarshal(e.waitJob(t, id).Result, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func (e *env) ssl(t *testing.T, p *auth.Principal, accountID string) map[string]DomainSSL {
	t.Helper()
	list, err := e.svc.AccountSSL(ctx, p, accountID)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]DomainSSL{}
	for _, d := range list {
		m[d.Domain] = d
	}
	return m
}

// served waits until the fake agent's site of user satisfies cond.
func (e *env) served(t *testing.T, user string, cond func(map[string]bool) bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		tls := map[string]bool{}
		if site, ok := e.fake.Site(user); ok {
			for _, v := range site.Vhosts {
				tls[v.Name] = v.TLS != nil
				tls[v.Name+" force"] = v.ForceHTTPS
			}
		}
		if cond(tls) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("site of %s: %v", user, tls)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAutoSSL(t *testing.T) {
	e := newEnv(t)
	// Debian and Ubuntu have the server's own name in /etc/hosts.
	e.svc.resolver.(zones.StaticHosts)["panel.example.com"] = []string{"127.0.1.1"}
	a, _ := e.account(t, "alice", "example.com")
	e.doms.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "shop.net"})
	e.doms.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "other.net"})

	res := e.run(t, e.admin, "")
	if res.Issued != 2 || res.Skipped != 1 || !strings.HasPrefix(res.Hostname, "ok") {
		t.Fatalf("first run = %+v", res)
	}
	issued := e.ca.issuedNames()
	if !slices.ContainsFunc(issued, func(n []string) bool { return slices.Equal(n, []string{"example.com", "www.example.com"}) }) ||
		!slices.ContainsFunc(issued, func(n []string) bool { return slices.Equal(n, []string{"shop.net"}) }) {
		t.Fatalf("issued %v (www only where it points here)", issued)
	}
	st := e.ssl(t, e.admin, a.ID)
	if st["other.net"].Status != store.SSLSkipped || !strings.Contains(st["other.net"].Detail, "198.51.100.99") || st["example.com"].Certificate == nil {
		t.Fatalf("status = %+v", st)
	}
	e.served(t, "alice", func(m map[string]bool) bool { return m["example.com"] && m["shop.net"] && !m["other.net"] })
	if host, cert := e.fake.HostCertificate(); host != "panel.example.com" || cert == "" {
		t.Fatal("the host name certificate was not installed for the panel")
	}

	// Nothing to do the second time; a failure is recorded with its reason.
	if res := e.run(t, e.admin, a.ID); res.Issued != 0 || res.OK != 2 {
		t.Fatalf("second run = %+v", res)
	}
	if _, err := e.db.W.ExecContext(ctx, `DELETE FROM certificates WHERE domain_id IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	e.ca.setFail("shop.net")
	if res := e.run(t, e.admin, a.ID); res.Failed != 1 {
		t.Fatalf("run with a failing CA = %+v", res)
	}
	if d := e.ssl(t, e.admin, a.ID)["shop.net"]; d.Status != store.SSLFailed || !strings.Contains(d.Detail, "unauthorized") {
		t.Fatalf("failure not recorded: %+v", d)
	}

	// Left out of AutoSSL; force HTTPS needs a certificate.
	sh := e.ssl(t, e.admin, a.ID)["shop.net"]
	if _, err := e.svc.SetOptions(ctx, client, e.admin, sh.DomainID, OptionsInput{AutoSSL: false}); err != nil {
		t.Fatal(err)
	}
	e.ca.setFail("")
	e.run(t, e.admin, a.ID)
	if d := e.ssl(t, e.admin, a.ID)["shop.net"]; d.Status != store.SSLSkipped || d.Certificate != nil {
		t.Fatalf("excluded domain = %+v", d)
	}
	var c *apperr.Conflict
	if _, err := e.svc.SetOptions(ctx, client, e.admin, sh.DomainID, OptionsInput{ForceHTTPS: true}); !errors.As(err, &c) || c.Code != "needs_certificate" {
		t.Fatalf("force HTTPS without a certificate: %v", err)
	}
	ex := e.ssl(t, e.admin, a.ID)["example.com"]
	if _, err := e.svc.SetOptions(ctx, client, e.admin, ex.DomainID, OptionsInput{AutoSSL: true, ForceHTTPS: true}); err != nil {
		t.Fatal(err)
	}
	e.served(t, "alice", func(m map[string]bool) bool { return m["example.com force"] })
}

func TestUploadAndDashboard(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	b, bob := e.account(t, "bob", "bob.example")
	d := e.ssl(t, alice, a.ID)["example.com"]
	cert, key := e.ca.pair(t, "example.com", "www.example.com")
	_, otherKey := e.ca.pair(t, "example.com")
	wrong, wrongKey := e.ca.pair(t, "elsewhere.example")

	var ve *validate.Error
	for name, in := range map[string]UploadInput{
		"key of another certificate": {Certificate: cert, Key: otherKey},
		"another name":               {Certificate: wrong, Key: wrongKey},
		"not PEM":                    {Certificate: "hello", Key: key},
	} {
		if _, err := e.svc.Upload(ctx, client, alice, d.DomainID, in); !errors.As(err, &ve) || ve.Field != "certificate" {
			t.Errorf("%s: %v", name, err)
		}
	}
	up, err := e.svc.Upload(ctx, client, alice, d.DomainID, UploadInput{Certificate: cert, Key: key})
	if err != nil || up.Certificate == nil || up.Certificate.Source != store.CertUpload || up.Certificate.DaysLeft < 190 {
		t.Fatalf("upload = %+v, %v", up, err)
	}
	e.waitJob(t, up.JobID)
	e.served(t, "alice", func(m map[string]bool) bool { return m["example.com"] })
	if res := e.run(t, alice, a.ID); res.Issued != 0 {
		t.Fatalf("AutoSSL replaced a valid uploaded certificate: %+v", res)
	}
	if got := e.ssl(t, alice, a.ID)["example.com"]; !strings.HasPrefix(got.Detail, "uploaded certificate") {
		t.Fatalf("status = %+v", got)
	}

	// Bob sees nothing of Alice's; the admin sees all, soonest to expire first.
	if _, err := e.svc.Upload(ctx, client, bob, d.DomainID, UploadInput{Certificate: cert, Key: key}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob uploads to alice's domain: %v", err)
	}
	e.run(t, bob, b.ID)
	mine, err := e.svc.Certificates(ctx, bob)
	if err != nil || len(mine) != 1 || mine[0].Domain != "bob.example" {
		t.Fatalf("bob's certificates = %+v, %v", mine, err)
	}
	all, _ := e.svc.Certificates(ctx, e.admin)
	if len(all) != 2 || all[0].Domain != "bob.example" || all[1].Account != "alice" {
		t.Fatalf("dashboard = %+v", all)
	}
	if raw, _ := json.Marshal(all); strings.Contains(string(raw), "PRIVATE KEY") || strings.Contains(string(raw), "key_enc") {
		t.Fatal("a private key reached the API")
	}

	jobID, err := e.svc.DeleteCertificate(ctx, client, alice, d.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	e.served(t, "alice", func(m map[string]bool) bool { return !m["example.com"] })
}

func TestSettingsAndReservedHostname(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	if _, err := e.svc.GetSettings(ctx, alice); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("settings as a user: %v", err)
	}
	var ve *validate.Error
	for field, in := range map[string]SettingsInput{
		"provider":      {Provider: "acme-of-doom"},
		"directory_url": {Provider: ProviderCustom, DirectoryURL: "http://insecure.example/dir"},
		"ca_bundle":     {Provider: ProviderCustom, DirectoryURL: "https://ca.example/dir", CABundle: "not pem"},
		"eab_key":       {Provider: ProviderCustom, DirectoryURL: "https://ca.example/dir", EABKeyID: "kid"},
		"email":         {Provider: ProviderLetsEncrypt, Email: "not an email"},
	} {
		if _, err := e.svc.SaveSettings(ctx, client, e.admin, in); !errors.As(err, &ve) || ve.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	v, err := e.svc.SaveSettings(ctx, client, e.admin, SettingsInput{
		Enabled: true, Provider: ProviderCustom, DirectoryURL: "https://ca.example/dir", EABKeyID: "kid",
		EABKey: "c2VjcmV0LWhtYWMta2V5LWZyb20tY2E", Hostname: "Panel.Example.com",
	})
	if err != nil || !v.HasEABKey || v.Hostname != "panel.example.com" {
		t.Fatalf("save = %+v, %v", v, err)
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), "c2VjcmV0") {
		t.Fatal("the EAB key came back")
	}
	// The server's own name and names below it are not for accounts.
	for _, in := range []domains.AddInput{
		{Kind: store.DomainAddon, Name: "panel.example.com"},
		{Kind: store.DomainAddon, Name: "x.panel.example.com"},
	} {
		if _, err := e.doms.Add(ctx, client, e.admin, a.ID, in); !errors.As(err, &ve) || ve.Code != validate.CodeReserved {
			t.Errorf("%s: %v", in.Name, err)
		}
	}
}

func TestCSRAndSelfSigned(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	_, bob := e.account(t, "bob", "bob.example")
	d := e.ssl(t, alice, a.ID)["example.com"]
	var ve *validate.Error
	for name, in := range map[string]CSRInput{"country": {Country: "Germany"}, "key_type": {KeyType: "dsa"}, "city": {City: "<script>"}} {
		if _, err := e.svc.MakeCSR(ctx, client, alice, d.DomainID, in); !errors.As(err, &ve) || ve.Field != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	csr, err := e.svc.MakeCSR(ctx, client, alice, d.DomainID, CSRInput{Organization: "Example Ltd", Country: "de", City: "Berlin"})
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode([]byte(csr.CSR))
	req, err := x509.ParseCertificateRequest(blk.Bytes)
	if err != nil || req.CheckSignature() != nil || req.Subject.CommonName != "example.com" || len(req.DNSNames) != 2 || req.Subject.Country[0] != "DE" {
		t.Fatalf("csr: %+v %v", req, err)
	}
	if _, err := e.svc.MakeCSR(ctx, client, bob, d.DomainID, CSRInput{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob: %v", err)
	}
	// The CA signs it; the upload needs only the certificate.
	cert, err := e.ca.sign(req.DNSNames, req.PublicKey, time.Now().Add(90*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	up, err := e.svc.Upload(ctx, client, alice, d.DomainID, UploadInput{Certificate: cert})
	if err != nil {
		t.Fatalf("upload with the kept key: %v", err)
	}
	e.waitJob(t, up.JobID)
	if _, err := store.PendingKey(ctx, e.db.R, d.DomainID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the kept key stays: %v", err)
	}
	if _, err := e.svc.Upload(ctx, client, alice, d.DomainID, UploadInput{Certificate: cert}); err == nil {
		t.Error("a second upload without a key")
	}

	// Self-signed.
	if _, err := e.svc.SelfSigned(ctx, client, alice, d.DomainID, 900); !errors.As(err, &ve) || ve.Field != "days" {
		t.Errorf("900 days: %v", err)
	}
	ss, err := e.svc.SelfSigned(ctx, client, alice, d.DomainID, 30)
	if err != nil || ss.JobID == "" {
		t.Fatalf("self-signed: %+v %v", ss, err)
	}
	e.waitJob(t, ss.JobID)
	got := e.ssl(t, alice, a.ID)["example.com"]
	if c := got.Certificate; c == nil || c.Source != store.CertUpload || c.Issuer != "example.com" || time.Until(c.NotAfter) > 31*24*time.Hour {
		t.Errorf("installed: %+v", got)
	}
}

func TestPanelHostCertificates(t *testing.T) {
	e := newEnv(t)
	put := func(owner, host string) {
		t.Helper()
		if err := store.PutBranding(ctx, e.db.W, &store.Branding{OwnerID: owner, PanelHost: host, UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	put("res-one", "bob.example")
	put("res-two", "other.net") // points elsewhere

	res := e.run(t, e.admin, "")
	if res.PanelHosts != 1 {
		t.Fatalf("panel hosts ready: %+v", res)
	}
	one, _ := store.BrandingOf(ctx, e.db.R, "res-one")
	two, _ := store.BrandingOf(ctx, e.db.R, "res-two")
	if one.PanelStatus != store.SSLOK || !strings.Contains(one.PanelDetail, "valid until") {
		t.Errorf("the first: %+v", one)
	}
	if two.PanelStatus != store.SSLSkipped || !strings.Contains(two.PanelDetail, "198.51.100.99") {
		t.Errorf("the second: %+v", two)
	}
	if !slices.ContainsFunc(e.ca.issuedNames(), func(n []string) bool { return slices.Equal(n, []string{"bob.example"}) }) {
		t.Errorf("issued %v (only the host, no www)", e.ca.issuedNames())
	}
	for _, n := range e.ca.issuedNames() {
		if slices.Contains(n, "other.net") {
			t.Error("a name that does not point here was issued")
		}
	}

	// The panel's listener gets it by name; the key is sealed in the database.
	c, err := e.svc.PanelHostTLS(ctx, "Bob.Example")
	if err != nil || c.Leaf == nil || c.Leaf.VerifyHostname("bob.example") != nil {
		t.Fatalf("the certificate: %v %v", c, err)
	}
	if _, err := e.svc.PanelHostTLS(ctx, "other.net"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a name without a certificate: %v", err)
	}
	raw, _ := store.PanelHostCertOf(ctx, e.db.R, "res-one")
	if strings.Contains(string(raw.KeyEnc), "PRIVATE KEY") {
		t.Error("the key is stored in the open")
	}

	// A second run keeps the certificate; a changed name gets a new one.
	before := len(e.ca.issuedNames())
	e.run(t, e.admin, "")
	if len(e.ca.issuedNames()) != before {
		t.Error("a valid certificate was issued again")
	}
	put("res-one", "panel.example.com")
	if err := store.DeletePanelHostCert(ctx, e.db.W, "res-one"); err != nil {
		t.Fatal(err)
	}
	e.run(t, e.admin, "")
	if _, err := e.svc.PanelHostTLS(ctx, "panel.example.com"); err != nil {
		t.Errorf("the new name: %v", err)
	}
	if _, err := e.svc.PanelHostTLS(ctx, "bob.example"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the old name still has one: %v", err)
	}
}

func TestAutoSSLOnANode(t *testing.T) {
	e := newEnv(t)
	e.hosts["nodeshop.net"] = []string{"203.0.113.50"} // the node's address
	a, _ := e.account(t, "alice", "example.com")
	if _, err := e.doms.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "nodeshop.net"}); err != nil {
		t.Fatal(err)
	}
	n := &store.Node{ID: "N1", Name: "node1", Address: "10.0.0.2:2444", PublicIP: "203.0.113.50"}
	if err := store.InsertNode(ctx, e.db.W, n); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountNode(ctx, e.db.W, a.ID, n.ID); err != nil {
		t.Fatal(err)
	}
	e.run(t, e.admin, a.ID)
	got := strings.Join(e.ca.nodes, "; ")
	if !strings.Contains(got, "nodeshop.net@N1") {
		t.Fatalf("a domain on a node must be issued with the node in the context: %q", got)
	}
	if strings.Contains(got, "example.com") {
		t.Fatalf("example.com points to the controller, not the node: %q", got)
	}
	st := e.ssl(t, e.admin, a.ID)
	if st["nodeshop.net"].Certificate == nil || st["example.com"].Status != store.SSLSkipped || !strings.Contains(st["example.com"].Detail, "203.0.113.50") {
		t.Fatalf("%+v", st)
	}
}

func TestCheckPointing(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	_, bob := e.account(t, "bob", "bob.example")
	for _, n := range []string{"other.net", "nowhere.net"} {
		if _, err := e.doms.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := e.db.ListDomains(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"example.com": "", "other.net": "198.51.100.99", "nowhere.net": "does not resolve"}
	for _, d := range list {
		got, err := e.svc.CheckPointing(ctx, alice, d.ID)
		if err != nil || got.Here != (want[d.Name] == "") || !strings.Contains(got.Detail, want[d.Name]) {
			t.Errorf("%s: %+v %v", d.Name, got, err)
		}
		if _, err := e.svc.CheckPointing(ctx, bob, d.ID); err == nil {
			t.Errorf("%s: another customer may not ask", d.Name)
		}
	}
	if len(list) != len(want) {
		t.Errorf("%d domains", len(list))
	}
}

// A node's host name gets its own certificate through the node (ADR-0159); one behind NAT is skipped.
func TestNodeHostCertificates(t *testing.T) {
	e := newEnv(t)
	e.hosts["node1.example.net"] = []string{"203.0.113.60"}
	for _, n := range []*store.Node{
		{ID: "N1", Name: "node1", Address: "10.0.0.2:2444", PublicIP: "203.0.113.60", Hostname: "node1.example.net"},
		{ID: "N2", Name: "nat", Address: "panel:2445", PublicIP: "198.51.100.9", Hostname: "nat.example.net", Outbound: true},
	} {
		if err := store.InsertNode(ctx, e.db.W, n); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.W.ExecContext(ctx, `UPDATE nodes SET status = 'online', hostname = ? WHERE id = ?`, n.Hostname, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	res := e.run(t, e.admin, "")
	if !strings.HasPrefix(res.Nodes["node1"], "ok") || !strings.Contains(res.Nodes["nat"], "NAT") {
		t.Fatalf("%+v", res.Nodes)
	}
	if got := strings.Join(e.ca.nodes, "; "); !strings.Contains(got, "node1.example.net@N1") || strings.Contains(got, "nat.example.net") {
		t.Fatalf("issued: %q", got)
	}
	if host, cert := e.fake.HostCertificate(); host != "node1.example.net" || cert == "" {
		t.Fatalf("not installed on the node: %q", host)
	}
	issued := len(e.ca.nodes)
	if res := e.run(t, e.admin, ""); !strings.HasPrefix(res.Nodes["node1"], "ok") || len(e.ca.nodes) != issued {
		t.Fatalf("a valid certificate is issued again: %+v, %d issues", res.Nodes, len(e.ca.nodes)-issued)
	}
	if c, err := e.db.NodeHostCertificate(ctx, "N1"); err != nil || c.Hostname != "node1.example.net" {
		t.Fatalf("stored: %+v %v", c, err)
	}
}
