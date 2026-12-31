package domains_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agent"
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

type env struct {
	svc   *domains.Service
	accts *accounts.Service
	plans *plans.Service
	db    *store.DB
	q     *jobs.Queue
	fake  *agentrpc.Fake
	txt   domains.StaticTXT
	admin *auth.Principal
	pkgID string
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
	txt := domains.StaticTXT{}
	zs := zones.NewService(db, rec, pl, q, fake, zones.StaticHosts{})
	svc := domains.NewService(db, rec, pl, q, fake, zs, txt, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, svc, zs)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	accts.RegisterJobs(w)
	svc.RegisterJobs(w)
	zs.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return &env{svc: svc, accts: accts, plans: pl, db: db, q: q, fake: fake, txt: txt, admin: admin, pkgID: pkgs[0].ID}
}

// account creates an active account and returns it with its user login.
func (e *env) account(t *testing.T, user, domain string) (accounts.Account, *auth.Principal) {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: domain, PackageID: e.pkgID, Password: pw})
	if err != nil {
		t.Fatalf("create %s: %v", user, err)
	}
	e.waitJob(t, a.JobID)
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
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

// vhosts returns the fake agent's virtual hosts of an account by name.
func (e *env) vhosts(t *testing.T, user string) map[string]agent.Vhost {
	t.Helper()
	site, ok := e.fake.Site(user)
	if !ok {
		t.Fatalf("no site for %s", user)
	}
	m := map[string]agent.Vhost{}
	for _, v := range site.Vhosts {
		m[v.Name] = v
	}
	return m
}

func conflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func field(err error, name string) bool {
	var ve *validate.Error
	return errors.As(err, &ve) && ve.Field == name
}

func TestDomainLifecycle(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "alice", "alice.example")
	list, err := e.svc.List(ctx, e.admin, a.ID)
	if err != nil || len(list) != 1 || list[0].Kind != store.DomainPrimary || list[0].DocRoot != "public_html" {
		t.Fatalf("new account's domains = %+v, %v", list, err)
	}
	primary := list[0]

	add := func(in domains.AddInput) domains.Domain {
		t.Helper()
		d, err := e.svc.Add(ctx, client, e.admin, a.ID, in)
		if err != nil {
			t.Fatalf("add %+v: %v", in, err)
		}
		e.waitJob(t, d.JobID)
		return d
	}
	shop := add(domains.AddInput{Kind: store.DomainAddon, Name: "WWW.Shop.Example"})
	if shop.Name != "shop.example" || shop.DocRoot != "domains/shop.example" {
		t.Fatalf("addon = %+v", shop)
	}
	blog := add(domains.AddInput{Kind: store.DomainSub, Name: "Blog", ParentID: primary.ID, DocRoot: "/public_html/blog/"})
	wild := add(domains.AddInput{Kind: store.DomainSub, Name: "*", ParentID: shop.ID})
	alias := add(domains.AddInput{Kind: store.DomainAlias, Name: "bücher.example", ParentID: shop.ID})
	if blog.Name != "blog.alice.example" || blog.DocRoot != "public_html/blog" || wild.Name != "*.shop.example" ||
		wild.DocRoot != "domains/_wildcard.shop.example" || alias.Name != "xn--bcher-kva.example" ||
		alias.DisplayName != "bücher.example" || alias.DocRoot != "domains/shop.example" || alias.ParentName != "shop.example" {
		t.Fatalf("sub %+v\nwildcard %+v\nalias %+v", blog, wild, alias)
	}

	// The agent gets one virtual host per domain; the alias shows the shop's site.
	vh := e.vhosts(t, "alice")
	if len(vh) != 5 || vh["xn--bcher-kva.example"].DocRoot != "domains/shop.example" || vh["blog.alice.example"].DocRoot != "public_html/blog" {
		t.Fatalf("vhosts = %+v", vh)
	}
	if site, _ := e.fake.Site("alice"); site.Vhosts[0].Name != "alice.example" {
		t.Fatalf("primary domain must come first: %+v", site.Vhosts)
	}

	u, err := e.svc.Update(ctx, client, e.admin, shop.ID, domains.UpdateInput{DocRoot: "sites/shop", Canonical: store.CanonicalWWW})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, u.JobID)
	if v := e.vhosts(t, "alice"); v["shop.example"].DocRoot != "sites/shop" || v["shop.example"].Canonical != agent.CanonicalWWW ||
		v["xn--bcher-kva.example"].DocRoot != "sites/shop" {
		t.Fatalf("after update: %+v", v)
	}

	r, err := e.svc.AddRedirect(ctx, client, e.admin, shop.ID, domains.RedirectInput{Path: "/old/", Target: "https://shop.example/new", Code: 301, KeepPath: true})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r.JobID)
	if rs := e.vhosts(t, "alice")["shop.example"].Redirects; len(rs) != 1 || rs[0] != (agent.Redirect{Path: "/old", Target: "https://shop.example/new", Code: 301, KeepPath: true}) {
		t.Fatalf("redirects = %+v", rs)
	}
	if _, err := e.svc.AddRedirect(ctx, client, e.admin, shop.ID, domains.RedirectInput{Path: "/old", Target: "https://x.example/", Code: 302}); !conflict(err, "redirect_exists") {
		t.Fatalf("duplicate redirect: %v", err)
	}

	if _, err := e.svc.Delete(ctx, client, e.admin, primary.ID); !conflict(err, "primary_domain") {
		t.Fatalf("delete primary: %v", err)
	}
	if _, err := e.svc.Delete(ctx, client, e.admin, shop.ID); !conflict(err, "has_dependents") {
		t.Fatalf("delete domain with an alias and a subdomain: %v", err)
	}
	now := store.FormatTime(time.Now())
	if _, err := e.db.W.ExecContext(ctx, `INSERT INTO app_installs (id, account_id, domain_id, recipe, version, folder, url, status, created_at, updated_at)
		VALUES ('i1', ?, ?, 'wordpress', '7', 'shop', 'http://shop.example', 'ok', ?, ?)`, a.ID, shop.ID, now, now); err != nil {
		t.Fatal(err)
	}
	for _, d := range []domains.Domain{alias, wild, shop} {
		if d.ID == shop.ID {
			if _, err := e.svc.Delete(ctx, client, e.admin, d.ID); !conflict(err, "has_apps") {
				t.Fatalf("delete a domain with an app on it: %v", err)
			}
			if err := store.DeleteAppInstall(ctx, e.db.W, "i1"); err != nil {
				t.Fatal(err)
			}
		}
		jobID, err := e.svc.Delete(ctx, client, e.admin, d.ID)
		if err != nil {
			t.Fatalf("delete %s: %v", d.Name, err)
		}
		e.waitJob(t, jobID)
	}
	if v := e.vhosts(t, "alice"); len(v) != 2 {
		t.Fatalf("after deletes: %+v", v)
	}
	if rs, _ := e.svc.ListRedirects(ctx, e.admin, a.ID); len(rs) != 0 {
		t.Fatalf("redirects of a removed domain remain: %+v", rs)
	}
	// The name is free again, also for another account.
	b, _ := e.account(t, "bob", "bob.example")
	if _, err := e.svc.Add(ctx, client, e.admin, b.ID, domains.AddInput{Kind: store.DomainAddon, Name: "shop.example"}); err != nil {
		t.Fatalf("re-add a removed name elsewhere: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, b.ID, domains.AddInput{Kind: store.DomainAlias, Name: "blog.alice.example", ParentID: firstID(t, e, b.ID)}); !conflict(err, "domain_taken") {
		t.Fatalf("take another account's domain: %v", err)
	}
}

func firstID(t *testing.T, e *env, accountID string) string {
	t.Helper()
	list, err := e.svc.List(ctx, e.admin, accountID)
	if err != nil {
		t.Fatal(err)
	}
	return list[0].ID
}

func TestAddValidation(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "alice", "alice.example")
	primary := firstID(t, e, a.ID)
	alias, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAlias, Name: "other.example", ParentID: primary})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		in    domains.AddInput
		field string
	}{
		"bad kind":         {domains.AddInput{Kind: "primary", Name: "x.example"}, "kind"},
		"bad name":         {domains.AddInput{Kind: store.DomainAddon, Name: "not a domain"}, "name"},
		"public suffix":    {domains.AddInput{Kind: store.DomainAddon, Name: "co.uk"}, "name"},
		"www sub":          {domains.AddInput{Kind: store.DomainSub, Name: "www", ParentID: primary}, "name"},
		"sub of an alias":  {domains.AddInput{Kind: store.DomainSub, Name: "x", ParentID: alias.ID}, "parent_id"},
		"no parent":        {domains.AddInput{Kind: store.DomainAlias, Name: "y.example"}, "parent_id"},
		"tmp docroot":      {domains.AddInput{Kind: store.DomainAddon, Name: "z.example", DocRoot: "tmp"}, "docroot"},
		"escaping docroot": {domains.AddInput{Kind: store.DomainAddon, Name: "z.example", DocRoot: "../bob"}, "docroot"},
	}
	for name, c := range cases {
		if _, err := e.svc.Add(ctx, client, e.admin, a.ID, c.in); !field(err, c.field) {
			t.Errorf("%s: err = %v, want a %s field error", name, err, c.field)
		}
	}
	if _, err := e.svc.Update(ctx, client, e.admin, alias.ID, domains.UpdateInput{DocRoot: "x"}); !field(err, "docroot") {
		t.Errorf("alias with its own docroot: %v", err)
	}
	for _, in := range []domains.RedirectInput{
		{Path: "/", Target: "https://x.example/$1", Code: 301},
		{Path: "/", Target: "https://x.example/?a=1", Code: 301, KeepPath: true},
		{Path: "/a b", Target: "https://x.example/", Code: 301},
		{Path: "/", Target: "https://x.example/", Code: 200},
	} {
		if _, err := e.svc.AddRedirect(ctx, client, e.admin, primary, in); !errors.Is(err, validate.ErrValidation) {
			t.Errorf("redirect %+v: err = %v", in, err)
		}
	}
}

func TestPackageLimits(t *testing.T) {
	e := newEnv(t)
	one := int64(1)
	lim := plans.DefaultLimits()
	lim.AddonDomains, lim.Subdomains = &one, &one
	pkgs, _ := e.plans.ListPackages(ctx, e.admin)
	small, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: "Small", FeatureListID: pkgs[0].FeatureListID, Limits: lim})
	if err != nil {
		t.Fatal(err)
	}
	e.pkgID = small.ID
	a, _ := e.account(t, "alice", "alice.example")
	primary := firstID(t, e, a.ID)
	if _, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "one.example"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "two.example"}); !conflict(err, "limit_reached") {
		t.Fatalf("second addon: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainSub, Name: "a", ParentID: primary}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainSub, Name: "b", ParentID: primary}); !conflict(err, "limit_reached") {
		t.Fatalf("second subdomain: %v", err)
	}
	// Aliases are limited separately (10 in the default limits).
	if _, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAlias, Name: "alias.example", ParentID: primary}); err != nil {
		t.Fatal(err)
	}
}

func TestUserReachesOnlyOwnAccountWithTheFeature(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	b, _ := e.account(t, "bob", "bob.example")
	if list, err := e.svc.List(ctx, alice, a.ID); err != nil || len(list) != 1 {
		t.Fatalf("own domains: %+v, %v", list, err)
	}
	d, err := e.svc.Add(ctx, client, alice, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "alice-shop.example"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, d.JobID)
	if _, err := e.svc.List(ctx, alice, b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other account's domains: %v", err)
	}
	if _, err := e.svc.Delete(ctx, client, alice, firstID(t, e, b.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete other account's domain: %v", err)
	}

	// A package whose feature list lacks "redirects" (and later "domains").
	fl, err := e.plans.SaveFeatureList(ctx, client, e.admin, "", plans.FeatureListInput{Name: "No redirects", Features: []string{"domains"}})
	if err != nil {
		t.Fatal(err)
	}
	pk, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: "Basic", FeatureListID: fl.ID, Limits: plans.DefaultLimits()})
	if err != nil {
		t.Fatal(err)
	}
	up, err := e.accts.Update(ctx, client, e.admin, a.ID, accounts.UpdateInput{PackageID: pk.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, up.JobID)
	if _, err := e.svc.AddRedirect(ctx, client, alice, d.ID, domains.RedirectInput{Path: "/", Target: "https://x.example/", Code: 301}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("redirect without the feature: %v", err)
	}
	if _, err := e.svc.AddRedirect(ctx, client, e.admin, d.ID, domains.RedirectInput{Path: "/", Target: "https://x.example/", Code: 301}); err != nil {
		t.Fatalf("admins are not bound by the feature list: %v", err)
	}
	if _, err := e.plans.SaveFeatureList(ctx, client, e.admin, fl.ID, plans.FeatureListInput{Name: "Nothing", Features: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.List(ctx, alice, a.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("domains without the feature: %v", err)
	}
}

// A reseller lists the domains of its own customers (for the installer, ADR-0174) and of no one else's.
func TestResellerListsOwnCustomersDomains(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "carol", "carol.example")
	b, _ := e.account(t, "dave", "dave.example")
	if err := store.CreateLogin(ctx, e.db.W, &store.Login{ID: "R1", Username: "res1", Role: store.RoleReseller, PasswordHash: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`UPDATE accounts SET owner_id = 'R1' WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	r1 := &auth.Principal{Login: &store.Login{ID: "R1", Role: store.RoleReseller}, Session: &store.Session{}}
	if list, err := e.svc.List(ctx, r1, a.ID); err != nil || len(list) != 1 || list[0].Name != "carol.example" {
		t.Fatalf("own customer's domains: %+v %v", list, err)
	}
	if _, err := e.svc.List(ctx, r1, b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("someone else's customer: %v", err)
	}
}

func TestVerificationStopsTakeover(t *testing.T) {
	e := newEnv(t)
	_, alice := e.account(t, "alice", "example.com")
	b, bob := e.account(t, "bob", "bob.example")

	// Alice may add names below her own domain freely.
	if _, err := e.svc.Add(ctx, client, alice, alice.Login.AccountID, domains.AddInput{Kind: store.DomainAddon, Name: "deep.blog.example.com"}); err != nil {
		t.Fatalf("own subtree: %v", err)
	}
	// Bob may not claim a name under Alice's registered domain without proof.
	in := domains.AddInput{Kind: store.DomainAddon, Name: "shop.example.com"}
	if _, err := e.svc.Add(ctx, client, bob, b.ID, in); !conflict(err, "verification_required") {
		t.Fatalf("takeover attempt: %v", err)
	}
	v, err := e.svc.Verification(ctx, bob, b.ID, "shop.example.com")
	if err != nil || !v.Required || v.Verified || v.Record != "_xcp-verify.shop.example.com" || len(v.Value) < 20 {
		t.Fatalf("verification = %+v, %v", v, err)
	}
	if other, _ := e.svc.Verification(ctx, alice, alice.Login.AccountID, "shop.example.com"); other.Required || other.Value == v.Value {
		t.Fatalf("token must be per account, and Alice needs none: %+v", other)
	}
	e.txt[v.Record] = []string{"unrelated", v.Value}
	if v, _ := e.svc.Verification(ctx, bob, b.ID, "shop.example.com"); !v.Verified {
		t.Fatal("published record not seen")
	}
	if _, err := e.svc.Add(ctx, client, bob, b.ID, in); err != nil {
		t.Fatalf("verified add: %v", err)
	}
	// The verified name gives Bob no claim on the rest of example.com.
	if _, err := e.svc.Add(ctx, client, bob, b.ID, domains.AddInput{Kind: store.DomainAddon, Name: "mail.example.com"}); !conflict(err, "verification_required") {
		t.Fatalf("sibling name: %v", err)
	}
	// An unused registered domain needs no proof; admins never do.
	if _, err := e.svc.Add(ctx, client, bob, b.ID, domains.AddInput{Kind: store.DomainAddon, Name: "fresh.example.net"}); err != nil {
		t.Fatalf("unused domain: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, b.ID, domains.AddInput{Kind: store.DomainAddon, Name: "admin.example.com"}); err != nil {
		t.Fatalf("admin: %v", err)
	}
	list, _ := e.svc.List(ctx, bob, b.ID)
	names := make([]string, len(list))
	for i, d := range list {
		names[i] = d.Name
	}
	if !slices.Contains(names, "shop.example.com") || !slices.Contains(names, "admin.example.com") {
		t.Fatalf("bob's domains = %v", names)
	}
}

func TestDomainPHP(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	_, bob := e.account(t, "bob", "bob.example")
	ds, _ := e.svc.List(ctx, alice, a.ID)
	dom := ds[0].ID
	v, err := e.svc.PHPSettings(ctx, alice, dom)
	if err != nil || v.Version != "" || len(v.Ini) != 0 || !slices.Contains(v.Keys, "memory_limit") || len(v.Versions) == 0 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := e.svc.SetPHPSettings(ctx, client, bob, dom, "", nil); err == nil {
		t.Fatal("bob changed alice's PHP")
	}
	for name, c := range map[string]struct {
		version string
		ini     map[string]string
		field   string
	}{
		"not installed":   {"7.4", nil, "version"},
		"a server value":  {"", map[string]string{"open_basedir": "/"}, "ini"},
		"too much memory": {"", map[string]string{"memory_limit": "9999M"}, "ini"},
	} {
		if _, err := e.svc.SetPHPSettings(ctx, client, alice, dom, c.version, c.ini); !field(err, c.field) {
			t.Errorf("%s: %v", name, err)
		}
	}
	v, err = e.svc.SetPHPSettings(ctx, client, alice, dom, "8.2", map[string]string{"memory_limit": " 512M ", "display_errors": ""})
	if err != nil || v.Effective != "8.2" || len(v.Ini) != 1 || v.Ini["memory_limit"] != "512M" {
		t.Fatalf("%+v %v", v, err)
	}
	e.waitJob(t, v.JobID)
	vh := e.vhosts(t, "alice")["alice.example"]
	if vh.PHPVersion != "8.2" || vh.PHPIni["memory_limit"] != "512M" {
		t.Fatalf("the agent got %+v", vh)
	}
	// Back to the account's: the row goes.
	v, err = e.svc.SetPHPSettings(ctx, client, alice, dom, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, v.JobID)
	if vh := e.vhosts(t, "alice")["alice.example"]; vh.PHPVersion != "" || len(vh.PHPIni) != 0 {
		t.Fatalf("after reset %+v", vh)
	}
}

func TestProtectedDirs(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice", "alice.example")
	list, err := e.svc.List(ctx, user, a.ID)
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	dm := list[0]
	var ws domains.WebSettings
	in := []domains.ProtectedInput{{Path: "/private", Realm: "Staff", Users: []domains.ProtectedUser{{Name: "amy", Password: "a long enough password"}}}}
	ws, err = e.svc.SetProtectedDirs(ctx, client, user, dm.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.ProtectedDirs) != 1 || ws.ProtectedDirs[0].Users[0].Hash != "" {
		t.Errorf("the API shows a hash: %+v", ws.ProtectedDirs)
	}
	raw, _ := e.db.DomainWeb(ctx, dm.ID)
	if !strings.Contains(raw, "$2a$10$") || strings.Contains(raw, "a long enough password") {
		t.Errorf("stored: %s", raw)
	}
	// A user without a password keeps the hash; a new one needs a password.
	in[0].Users[0].Password = ""
	if _, err := e.svc.SetProtectedDirs(ctx, client, user, dm.ID, in); err != nil {
		t.Errorf("keeping a password: %v", err)
	}
	raw2, _ := e.db.DomainWeb(ctx, dm.ID)
	if raw2 != raw {
		t.Error("the hash changed without a new password")
	}
	// Leech protection's lock (set by xcp-logd) stays through a save and goes with unlock.
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.SetDomainWeb(ctx, tx, dm.ID, strings.Replace(raw, `"hash":`, `"locked":true,"hash":`, 1), time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	in[0].MaxIPs = 3
	if ws, err = e.svc.SetProtectedDirs(ctx, client, user, dm.ID, in); err != nil || !ws.ProtectedDirs[0].Users[0].Locked || ws.ProtectedDirs[0].MaxIPs != 3 {
		t.Errorf("lock kept: %+v %v", ws.ProtectedDirs, err)
	}
	in[0].Users[0].Unlock = true
	if ws, err = e.svc.SetProtectedDirs(ctx, client, user, dm.ID, in); err != nil || ws.ProtectedDirs[0].Users[0].Locked {
		t.Errorf("unlock: %+v %v", ws.ProtectedDirs, err)
	}
	in[0].Users[0].Unlock = false
	in[0].Users = append(in[0].Users, domains.ProtectedUser{Name: "bob"})
	if _, err := e.svc.SetProtectedDirs(ctx, client, user, dm.ID, in); err == nil {
		t.Error("a new user without a password")
	}
	// The general form leaves the folders alone.
	if _, err := e.svc.SetWebSettings(ctx, client, user, dm.ID, agent.WebOptions{Compress: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.WebSettings(ctx, user, dm.ID); len(got.ProtectedDirs) != 1 || !got.Compress {
		t.Errorf("after the general form: %+v", got)
	}
	// And the site request carries them to the agent.
	acct, _ := e.db.AccountByID(ctx, a.ID)
	req, err := e.svc.SiteRequest(ctx, acct, plans.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if w := req.GetVhosts()[0].GetWeb(); len(w.GetProtectedDirs()) != 1 || w.GetProtectedDirs()[0].GetUsers()[0].GetHash() == "" {
		t.Errorf("request: %+v", w)
	}
}

func TestMaintenance(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	_, bob := e.account(t, "bob", "bob.example")
	list, err := e.svc.List(ctx, alice, a.ID)
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	dm := list[0]

	// On, with the default texts and an address that may still see the site.
	ws, err := e.svc.SetMaintenance(ctx, client, alice, dm.ID, agent.Maintenance{Enabled: true, Allow: []string{"203.0.113.9"}})
	if err != nil || !ws.Maintenance.Enabled || ws.Maintenance.Title != agent.DefaultMaintenanceTitle || ws.Maintenance.RetryMinutes != agent.DefaultRetryMinutes || ws.JobID == "" {
		t.Fatalf("%+v %v", ws, err)
	}
	e.waitJob(t, ws.JobID)
	if m := e.vhosts(t, "alice")["alice.example"].Web.Maintenance; !m.Enabled || m.Title != agent.DefaultMaintenanceTitle || len(m.Allow) != 1 || m.RetryMinutes != 60 {
		t.Fatalf("the agent got %+v", m)
	}
	got, err := e.svc.WebSettings(ctx, alice, dm.ID)
	if err != nil || !got.Maintenance.Enabled {
		t.Fatalf("%+v %v", got, err)
	}

	// Saving other web settings leaves the switch alone, both ways.
	if _, err := e.svc.SetWebSettings(ctx, client, alice, dm.ID, agent.WebOptions{Compress: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.WebSettings(ctx, alice, dm.ID); !got.Maintenance.Enabled || !got.Compress {
		t.Errorf("the general form changed the maintenance: %+v", got.Maintenance)
	}
	if _, err := e.svc.SetWebSettings(ctx, client, alice, dm.ID, agent.WebOptions{Compress: true, Maintenance: agent.Maintenance{Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.WebSettings(ctx, alice, dm.ID); !got.Maintenance.Enabled {
		t.Error("the general form turned it off")
	}
	ws, err = e.svc.SetMaintenance(ctx, client, alice, dm.ID, agent.Maintenance{Enabled: true, Title: "Updating", Message: "Back at ten."})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.WebSettings(ctx, alice, dm.ID); !got.Compress || got.Maintenance.Title != "Updating" {
		t.Errorf("changing the text lost the other settings: %+v", got)
	}

	// Bad input is refused, and nothing of another account is reachable.
	for name, in := range map[string]agent.Maintenance{
		"everyone": {Enabled: true, Allow: []string{"0.0.0.0/0"}},
		"retry":    {Enabled: true, RetryMinutes: 99999},
		"title":    {Enabled: true, Title: strings.Repeat("x", 200)},
	} {
		if _, err := e.svc.SetMaintenance(ctx, client, alice, dm.ID, in); !field(err, "maintenance") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.SetMaintenance(ctx, client, bob, dm.ID, agent.Maintenance{Enabled: true}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}

	// Off.
	// A page of its own and a window reach the agent (ADR-0241).
	ws, err = e.svc.SetMaintenance(ctx, client, alice, dm.ID, agent.Maintenance{Enabled: true, HTML: "<h1>Moving</h1>", From: "2026-12-30T22:00:00Z", Until: "2026-12-31T02:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, ws.JobID)
	if m := e.vhosts(t, "alice")["alice.example"].Web.Maintenance; m.HTML != "<h1>Moving</h1>" || m.From != "2026-12-30T22:00:00Z" || m.Until != "2026-12-31T02:00:00Z" {
		t.Fatalf("the agent got %+v", m)
	}
	ws, err = e.svc.SetMaintenance(ctx, client, alice, dm.ID, agent.Maintenance{})
	if err != nil || ws.Maintenance.Enabled {
		t.Fatalf("%+v %v", ws, err)
	}
	e.waitJob(t, ws.JobID)
	if m := e.vhosts(t, "alice")["alice.example"].Web.Maintenance; m.Enabled {
		t.Errorf("still on at the agent: %+v", m)
	}
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'domain.maintenance'`).Scan(&n); err != nil || n < 3 {
		t.Errorf("audited changes: %d %v", n, err)
	}
}

func TestEnvVars(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	_, bob := e.account(t, "bob", "bob.example")
	list, err := e.svc.List(ctx, alice, a.ID)
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	dm := list[0]
	ws, err := e.svc.SetEnv(ctx, client, alice, dm.ID, []agent.EnvVar{{Name: "DB_PASSWORD", Value: "s3cret-value"}, {Name: "APP_ENV", Value: "production"}})
	if err != nil || len(ws.Env) != 2 || ws.Env[0].Name != "APP_ENV" || ws.JobID == "" {
		t.Fatalf("%+v %v", ws, err)
	}
	e.waitJob(t, ws.JobID)
	if env := e.vhosts(t, "alice")["alice.example"].Web.Env; len(env) != 2 || env[1].Value != "s3cret-value" {
		t.Fatalf("the agent got %+v", env)
	}
	// The other forms leave them alone.
	if _, err := e.svc.SetWebSettings(ctx, client, alice, dm.ID, agent.WebOptions{Compress: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetMaintenance(ctx, client, alice, dm.ID, agent.Maintenance{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.WebSettings(ctx, alice, dm.ID); len(got.Env) != 2 || !got.Compress {
		t.Errorf("another form changed them: %+v", got)
	}
	// Refused, and not reachable by another account.
	if _, err := e.svc.SetEnv(ctx, client, alice, dm.ID, []agent.EnvVar{{Name: "LD_PRELOAD", Value: "x"}}); !field(err, "env") {
		t.Errorf("a reserved name: %v", err)
	}
	if _, err := e.svc.SetEnv(ctx, client, bob, dm.ID, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	// The values are never in the audit log.
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%s3cret%'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a value is in the audit log: %d %v", n, err)
	}
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'domain.env' AND details LIKE '%DB_PASSWORD%'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("the names are audited: %d %v", n, err)
	}
	// Taking them all away.
	ws, err = e.svc.SetEnv(ctx, client, alice, dm.ID, nil)
	if err != nil || len(ws.Env) != 0 {
		t.Fatalf("%+v %v", ws, err)
	}
}

func TestUserDirectives(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	_, bob := e.account(t, "bob", "bob.example")
	list, err := e.svc.List(ctx, alice, a.ID)
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	dm := list[0]
	setFeature := func(on bool) {
		t.Helper()
		lists, err := e.plans.ListFeatureLists(ctx, e.admin)
		if err != nil || len(lists) == 0 {
			t.Fatal(lists, err)
		}
		var feats []string
		for _, f := range lists[0].Features {
			if f != domains.FeatureDirectives {
				feats = append(feats, f)
			}
		}
		if on {
			feats = append(feats, domains.FeatureDirectives)
		}
		if _, err := e.plans.SaveFeatureList(ctx, client, e.admin, lists[0].ID, plans.FeatureListInput{Name: lists[0].Name, Features: feats}); err != nil {
			t.Fatal(err)
		}
	}

	// Without the feature in the package: refused, for the read too.
	if _, err := e.svc.SetUserDirectives(ctx, client, alice, dm.ID, "Header set X-A 1"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	if _, err := e.svc.UserDirectives(ctx, alice, dm.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("read without the feature: %v", err)
	}
	setFeature(true)

	// The admin's directives and the customer's both reach the agent, the admin's first.
	if _, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, dm.ID, "Header set X-Admin 1"); err != nil {
		t.Fatal(err)
	}
	r, err := e.svc.SetUserDirectives(ctx, client, alice, dm.ID, "Header set X-User 2\nExpiresActive On")
	if err != nil || r.JobID == "" {
		t.Fatalf("%+v %v", r, err)
	}
	e.waitJob(t, r.JobID)
	inc := e.vhosts(t, "alice")["alice.example"].Include
	if i, j := strings.Index(inc, "X-Admin"), strings.Index(inc, "X-User"); i < 0 || j < i || !strings.Contains(inc, "ExpiresActive On") {
		t.Errorf("what the agent got: %q", inc)
	}
	if got, err := e.svc.UserDirectives(ctx, alice, dm.ID); err != nil || got.Content != "Header set X-User 2\nExpiresActive On" {
		t.Errorf("read back: %+v %v", got, err)
	}
	// The admin's own copy is not changed by the customer's, and the customer cannot read it.
	if got, _ := e.svc.GetWebInclude(ctx, e.admin, store.IncludeDomain, dm.ID); got.Content != "Header set X-Admin 1" {
		t.Errorf("the admin's: %+v", got)
	}
	if _, err := e.svc.GetWebInclude(ctx, alice, store.IncludeDomain, dm.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("the customer read the admin's: %v", err)
	}

	// Refused: anything outside the list, an alias, another account's domain.
	var ve *validate.Error
	for _, bad := range []string{"SetHandler server-status", "Include /etc/passwd", "RewriteEngine On", "Header set A \"expr=%{file:/etc/passwd}\"", "<Directory />\n</Directory>"} {
		if _, err := e.svc.SetUserDirectives(ctx, client, alice, dm.ID, bad); !errors.As(err, &ve) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if got, _ := e.svc.UserDirectives(ctx, alice, dm.ID); got.Content != "Header set X-User 2\nExpiresActive On" {
		t.Errorf("a refused save changed them: %q", got.Content)
	}
	if _, err := e.svc.SetUserDirectives(ctx, client, bob, dm.ID, "Header set A b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}

	// The feature taken away: they stop applying, and come back with it.
	setFeature(false)
	r2, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, dm.ID, "Header set X-Admin 1")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r2.JobID)
	if inc := e.vhosts(t, "alice")["alice.example"].Include; strings.Contains(inc, "X-User") {
		t.Errorf("without the feature they still apply: %q", inc)
	}
	setFeature(true)
	r3, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, dm.ID, "Header set X-Admin 1")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r3.JobID)
	if inc := e.vhosts(t, "alice")["alice.example"].Include; !strings.Contains(inc, "X-User") {
		t.Errorf("with the feature again: %q", inc)
	}
	// Taking them away.
	r4, err := e.svc.SetUserDirectives(ctx, client, alice, dm.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r4.JobID)
	if inc := e.vhosts(t, "alice")["alice.example"].Include; strings.Contains(inc, "X-User") || !strings.Contains(inc, "X-Admin") {
		t.Errorf("removed: %q", inc)
	}
}

func TestPreviewName(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	_, bob := e.account(t, "bob", "bob.example")
	list, err := e.svc.List(ctx, alice, a.ID)
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	dm := list[0]

	// Without a preview domain on the server: refused, and the settings say it is not available.
	if _, err := e.svc.SetPreview(ctx, client, alice, dm.ID, true); !conflict(err, "no_preview_domain") {
		t.Errorf("no preview domain: %v", err)
	}
	if w, _ := e.svc.WebSettings(ctx, alice, dm.ID); w.PreviewAvailable {
		t.Error("available without a preview domain")
	}
	pd := "preview.host.example"
	e.svc.SetPreviewDomain(func(context.Context) string { return pd })
	if w, _ := e.svc.WebSettings(ctx, alice, dm.ID); !w.PreviewAvailable || w.Preview || w.PreviewHost != "" {
		t.Errorf("before: %+v", w)
	}

	w, err := e.svc.SetPreview(ctx, client, alice, dm.ID, true)
	if err != nil || !w.Preview || w.JobID == "" {
		t.Fatalf("%+v %v", w, err)
	}
	host := w.PreviewHost
	tail := strings.ToLower(dm.ID[len(dm.ID)-6:])
	if host != "alice-example-"+tail+"."+pd {
		t.Errorf("the name: %q", host)
	}
	e.waitJob(t, w.JobID)
	if got := e.vhosts(t, "alice")["alice.example"].PreviewHost; got != host {
		t.Errorf("the agent got %q, want %q", got, host)
	}
	// Other web settings keep it; the preview domain changing renames it.
	if _, err := e.svc.SetWebSettings(ctx, client, alice, dm.ID, agent.WebOptions{Compress: true}); err != nil {
		t.Fatal(err)
	}
	if w, _ := e.svc.WebSettings(ctx, alice, dm.ID); !w.Preview || w.PreviewHost != host || !w.Compress {
		t.Errorf("another form changed it: %+v", w)
	}
	e.svc.SetPreviewDomain(func(context.Context) string { return "p2.example.net" })
	if w, _ := e.svc.WebSettings(ctx, alice, dm.ID); w.PreviewHost != "alice-example-"+tail+".p2.example.net" {
		t.Errorf("renamed: %q", w.PreviewHost)
	}
	e.svc.SetPreviewDomain(func(context.Context) string { return "" })
	if w, _ := e.svc.WebSettings(ctx, alice, dm.ID); w.PreviewAvailable || w.PreviewHost != "" {
		t.Errorf("without the domain: %+v", w)
	}
	e.svc.SetPreviewDomain(func(context.Context) string { return pd })

	// Another account, an alias, and off.
	if _, err := e.svc.SetPreview(ctx, client, bob, dm.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	al, err := e.svc.Add(ctx, client, alice, a.ID, domains.AddInput{Kind: store.DomainAlias, Name: "alias.example", ParentID: dm.ID})
	if err != nil {
		t.Fatal(err)
	}
	var ve *validate.Error
	if _, err := e.svc.SetPreview(ctx, client, alice, al.ID, true); !errors.As(err, &ve) {
		t.Errorf("an alias: %v", err)
	}
	off, err := e.svc.SetPreview(ctx, client, alice, dm.ID, false)
	if err != nil || off.Preview || off.PreviewHost != "" {
		t.Fatalf("%+v %v", off, err)
	}
	e.waitJob(t, off.JobID)
	if got := e.vhosts(t, "alice")["alice.example"].PreviewHost; got != "" {
		t.Errorf("still on at the agent: %q", got)
	}
}

func TestPHPExtensionsOfAnAccount(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	_, bob := e.account(t, "bob", "bob.example")
	e.svc.SetPHPExtensionList(func(context.Context) []string { return []string{"imagick", "calendar", "redis", "notinstalled"} })
	setFeature := func(on bool) {
		t.Helper()
		lists, _ := e.plans.ListFeatureLists(ctx, e.admin)
		var feats []string
		for _, f := range lists[0].Features {
			if f != domains.FeaturePHPExt {
				feats = append(feats, f)
			}
		}
		if on {
			feats = append(feats, domains.FeaturePHPExt)
		}
		if _, err := e.plans.SaveFeatureList(ctx, client, e.admin, lists[0].ID, plans.FeatureListInput{Name: lists[0].Name, Features: feats}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.PHPExtensions(ctx, alice, a.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	setFeature(true)

	v, err := e.svc.PHPExtensions(ctx, alice, a.ID)
	if err != nil || len(v.Extensions) != 3 {
		t.Fatalf("the page: %+v %v", v, err)
	}
	by := map[string]domains.PHPExtension{}
	for _, x := range v.Extensions {
		by[x.Name] = x
	}
	if !by["calendar"].DefaultOn || !by["calendar"].On || by["imagick"].DefaultOn || by["imagick"].On {
		t.Errorf("defaults: %+v", by)
	}
	if _, ok := by["notinstalled"]; ok {
		t.Error("an extension that is not installed is offered")
	}

	// Choosing: reaches the agent, is kept, and shows.
	r, err := e.svc.SetPHPExtensions(ctx, client, alice, a.ID, []string{"imagick", "redis", "imagick"}, []string{"calendar"})
	if err != nil || r.JobID == "" {
		t.Fatalf("%+v %v", r, err)
	}
	e.waitJob(t, r.JobID)
	site, _ := e.fake.Site("alice")
	if !slices.Equal(site.PHPEnable, []string{"imagick", "redis"}) || !slices.Equal(site.PHPDisable, []string{"calendar"}) {
		t.Errorf("the agent got: on %v off %v", site.PHPEnable, site.PHPDisable)
	}
	got, _ := e.svc.PHPExtensions(ctx, alice, a.ID)
	on := map[string]bool{}
	for _, x := range got.Extensions {
		on[x.Name] = x.On
	}
	if !on["imagick"] || !on["redis"] || on["calendar"] {
		t.Errorf("as the account sees it: %v", on)
	}
	// Refused: not on the list, both ways, bad names, another account.
	for name, in := range map[string][2][]string{
		"not on the list": {{"opcache"}, nil}, "both ways": {{"imagick"}, {"imagick"}}, "a bad name": {{"../x"}, nil}, "upper case": {{"Imagick"}, nil},
	} {
		if _, err := e.svc.SetPHPExtensions(ctx, client, alice, a.ID, in[0], in[1]); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := e.svc.SetPHPExtensions(ctx, client, bob, a.ID, []string{"imagick"}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	// An extension the admin takes off the list stops applying; the choice is kept.
	e.svc.SetPHPExtensionList(func(context.Context) []string { return []string{"calendar"} })
	r2, _ := e.svc.SetPHPExtensions(ctx, client, alice, a.ID, nil, []string{"calendar"})
	e.waitJob(t, r2.JobID)
	if site, _ := e.fake.Site("alice"); len(site.PHPEnable) != 0 || !slices.Equal(site.PHPDisable, []string{"calendar"}) {
		t.Errorf("after the list shrank: on %v off %v", site.PHPEnable, site.PHPDisable)
	}
	// The feature taken away: they stop applying. Clearing both goes back to the shared PHP-FPM.
	setFeature(false)
	r3, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, mustPrimary(t, e, a.ID), "Header set X-A 1")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r3.JobID)
	if site, _ := e.fake.Site("alice"); len(site.PHPEnable)+len(site.PHPDisable) != 0 {
		t.Errorf("without the feature: on %v off %v", site.PHPEnable, site.PHPDisable)
	}
}

func mustPrimary(t *testing.T, e *env, accountID string) string {
	t.Helper()
	ds, _ := e.db.ListDomains(ctx, accountID)
	for _, d := range ds {
		if d.Kind == store.DomainPrimary {
			return d.ID
		}
	}
	t.Fatal("no primary domain")
	return ""
}
