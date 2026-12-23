package accounts

import (
	"errors"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/store"
)

func addDomain(t *testing.T, e *env, accountID string, in domains.AddInput) string {
	t.Helper()
	d, err := e.doms.Add(ctx, client, e.admin, accountID, in)
	if err != nil {
		t.Fatalf("add %s: %v", in.Name, err)
	}
	e.waitJob(t, d.JobID)
	return d.ID
}

func TestConvertAnAddonDomainIntoAnAccount(t *testing.T) {
	e := newEnv(t)
	old := e.create(t, "olduser", "old.example")
	e.waitStatus(t, old.ID, store.AccountActive)
	shop := addDomain(t, e, old.ID, domains.AddInput{Kind: "addon", Name: "shop.example"})
	blog := addDomain(t, e, old.ID, domains.AddInput{Kind: "sub", Name: "blog", ParentID: shop, DocRoot: "domains/shop.example/blog"})
	docs := addDomain(t, e, old.ID, domains.AddInput{Kind: "sub", Name: "docs", ParentID: shop, DocRoot: "elsewhere/docs"})
	alias := addDomain(t, e, old.ID, domains.AddInput{Kind: "alias", Name: "shop-alias.example", ParentID: shop})
	keep := addDomain(t, e, old.ID, domains.AddInput{Kind: "addon", Name: "keep.example"})

	// Refusals first: nothing may change.
	bad := map[string]struct {
		id string
		in ConvertInput
	}{
		"the primary domain": {primaryOf(t, e, old.ID), ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: pw}},
		"a subdomain":        {blog, ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: pw}},
		"a bad name":         {shop, ConvertInput{Username: "No Good", PackageID: e.pkgID, Password: pw}},
		"a taken name":       {shop, ConvertInput{Username: "olduser", PackageID: e.pkgID, Password: pw}},
		"a weak password":    {shop, ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: "x"}},
		"no package":         {shop, ConvertInput{Username: "newuser", PackageID: "nope", Password: pw}},
	}
	for name, c := range bad {
		if _, err := e.svc.ConvertDomain(ctx, client, e.admin, c.id, c.in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if taken, _ := store.UsernameTaken(ctx, e.db.R, "newuser"); taken {
		t.Fatal("a refused conversion left an account behind")
	}
	// An app on its subdomain would lose its database and record: refused until it is removed.
	if _, err := e.db.W.ExecContext(ctx, `INSERT INTO app_installs (id, account_id, domain_id, recipe, version, folder, url, status, created_at, updated_at)
		VALUES ('i1', ?, ?, 'wordpress', '7', 'domains/shop.example/blog', 'http://blog.shop.example', 'ok', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, old.ID, blog); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ConvertDomain(ctx, client, e.admin, shop, ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: pw}); !isConflict(err, "has_apps") {
		t.Fatalf("a domain with an app: %v", err)
	}
	if err := store.DeleteAppInstall(ctx, e.db.W, "i1"); err != nil {
		t.Fatal(err)
	}

	a, err := e.svc.ConvertDomain(ctx, client, e.admin, shop, ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: pw, Email: "new@shop.example"})
	if err != nil {
		t.Fatal(err)
	}
	if a.PrimaryDomain != "shop.example" || a.OwnerID != "" || a.Status != store.AccountCreating {
		t.Errorf("the new account: %+v", a)
	}
	e.waitStatus(t, a.ID, store.AccountActive)

	// The domain, its subdomains and its alias moved; the rest stayed.
	ds, _ := e.db.ListDomains(ctx, a.ID)
	got := map[string]store.Domain{}
	for _, d := range ds {
		got[d.Name] = d
	}
	if len(ds) != 4 || got["shop.example"].Kind != store.DomainPrimary || got["shop.example"].DocRoot != "public_html" || got["shop.example"].ParentID != "" {
		t.Errorf("the new account's domains: %+v", ds)
	}
	if got["blog.shop.example"].DocRoot != "public_html/blog" || got["docs.shop.example"].DocRoot != "elsewhere/docs" || got["shop-alias.example"].Kind != store.DomainAlias || got["shop-alias.example"].ParentID != shop {
		t.Errorf("the subdomains and alias: %+v", got)
	}
	_ = docs
	_ = alias
	oldDomains, _ := e.db.ListDomains(ctx, old.ID)
	names := []string{}
	for _, d := range oldDomains {
		names = append(names, d.Name)
	}
	if len(oldDomains) != 2 || strings.Contains(strings.Join(names, ","), "shop") {
		t.Errorf("the old account's domains: %v", names)
	}
	if zs, _ := store.DomainZones(ctx, e.db.R, shop); len(zs) != 1 || zs[0].AccountID != a.ID {
		t.Errorf("the zone: %+v", zs)
	}
	if zs, _ := store.DomainZones(ctx, e.db.R, keep); len(zs) != 1 || zs[0].AccountID != old.ID {
		t.Errorf("the other domain's zone: %+v", zs)
	}

	// The files and mail are copied by the job that follows, and the old account is applied again.
	waitFor(t, func() bool {
		n := 0
		for _, c := range e.fake.Calls() {
			if strings.HasPrefix(c, "AccountTreeCopy olduser:") {
				n++
			}
		}
		return n >= 6
	})
	calls := strings.Join(e.fake.Calls(), "\n")
	for _, want := range []string{
		"AccountTreeCopy olduser:domains/shop.example -> newuser:public_html",
		"AccountTreeCopy olduser:elsewhere/docs -> newuser:elsewhere/docs",
		"AccountTreeCopy olduser:mail/shop.example -> newuser:mail/shop.example",
		"AccountTreeCopy olduser:mail/blog.shop.example -> newuser:mail/blog.shop.example",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %q in\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "AccountTreeRemove") {
		t.Error("the originals were removed without being asked")
	}
	if strings.Contains(calls, "olduser:domains/keep.example") {
		t.Error("another domain's folder was copied")
	}

	// A second conversion of the same domain is no longer an addon of the old account.
	if _, err := e.svc.ConvertDomain(ctx, client, e.admin, shop, ConvertInput{Username: "third", PackageID: e.pkgID, Password: pw}); err == nil {
		t.Error("the new primary domain was converted again")
	}
}

func primaryOf(t *testing.T, e *env, accountID string) string {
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

func TestConvertRefusesSharedFoldersAndKeepsOriginalsOnlyIfAsked(t *testing.T) {
	e := newEnv(t)
	old := e.create(t, "olduser", "old.example")
	e.waitStatus(t, old.ID, store.AccountActive)
	// An addon that lives in the primary domain's folder, and one whose folder holds another domain's.
	inPrimary := addDomain(t, e, old.ID, domains.AddInput{Kind: "addon", Name: "inside.example", DocRoot: "public_html"})
	holder := addDomain(t, e, old.ID, domains.AddInput{Kind: "addon", Name: "holder.example", DocRoot: "sites"})
	addDomain(t, e, old.ID, domains.AddInput{Kind: "addon", Name: "nested.example", DocRoot: "sites/nested"})
	for name, id := range map[string]string{"an addon in the primary's folder": inPrimary, "an addon whose folder holds another's": holder} {
		_, err := e.svc.ConvertDomain(ctx, client, e.admin, id, ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: pw})
		var c interface{ Error() string }
		if err == nil || !errors.As(err, &c) || !strings.Contains(err.Error(), "folder") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if taken, _ := store.UsernameTaken(ctx, e.db.R, "newuser"); taken {
		t.Fatal("a refused conversion left an account behind")
	}

	// The nested one may go (its folder is inside another's, which stays).
	nested := ""
	ds, _ := e.db.ListDomains(ctx, old.ID)
	for _, d := range ds {
		if d.Name == "nested.example" {
			nested = d.ID
		}
	}
	a, err := e.svc.ConvertDomain(ctx, client, e.admin, nested, ConvertInput{Username: "newuser", PackageID: e.pkgID, Password: pw, RemoveOriginals: true})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, a.ID, store.AccountActive)
	waitFor(t, func() bool {
		return strings.Contains(strings.Join(e.fake.Calls(), "\n"), "AccountTreeRemove olduser:sites/nested")
	})
	if !strings.Contains(strings.Join(e.fake.Calls(), "\n"), "AccountTreeCopy olduser:sites/nested -> newuser:public_html") {
		t.Error("the folder was not copied before it was removed")
	}
}

func TestConvertStaysWithinTheOwner(t *testing.T) {
	e := newEnv(t)
	r1 := e.reseller(t, "reseller1", store.ResellerLimits{})
	r2 := e.reseller(t, "reseller2", store.ResellerLimits{})
	pk := e.resellerPackage(t, r1, "Small", nil)
	a, err := e.svc.Create(ctx, client, r1, CreateInput{Username: "cust1", Domain: "cust1.example", PackageID: pk, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, a.ID, store.AccountActive)
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	cust := &auth.Principal{Login: l, Session: &store.Session{}}
	d, err := e.doms.Add(ctx, client, cust, a.ID, domains.AddInput{Kind: "addon", Name: "side.example"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, d.JobID)
	in := ConvertInput{Username: "side1", PackageID: pk, Password: pw}
	if _, err := e.svc.ConvertDomain(ctx, client, r2, d.ID, in); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another reseller converts it: %v", err)
	}
	if _, err := e.svc.ConvertDomain(ctx, client, e.admin, d.ID, in); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin converts a reseller's customer's domain: %v", err)
	}
	conv, err := e.svc.ConvertDomain(ctx, client, r1, d.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if conv.OwnerID != r1.Login.ID {
		t.Errorf("the new account's owner is %q, not the reseller", conv.OwnerID)
	}
}
