package domains_test

import (
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

func TestWebIncludes(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice", "alice.example")
	primary := firstID(t, e, a.ID)
	alias, err := e.svc.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: store.DomainAlias, Name: "alias.example", ParentID: primary})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, alias.JobID)

	// Admins only.
	if _, err := e.svc.GetWebInclude(ctx, user, store.IncludeAccount, a.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("the customer reads: %v", err)
	}
	if _, err := e.svc.SetWebInclude(ctx, client, user, store.IncludeDomain, primary, "Header set A 1"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("the customer sets: %v", err)
	}
	var ve *validate.Error
	if _, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeAccount, a.ID, "</VirtualHost>"); !errors.As(err, &ve) {
		t.Errorf("a vhost tag: %v", err)
	}
	if _, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, alias.ID, "Header set A 1"); !errors.As(err, &ve) {
		t.Errorf("on an alias: %v", err)
	}
	// Apache refuses them: nothing is saved.
	if _, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeAccount, a.ID, "Bogus on"); !conflict(err, "check_failed") {
		t.Errorf("refused by Apache: %v", err)
	}
	if got, _ := e.svc.GetWebInclude(ctx, e.admin, store.IncludeAccount, a.ID); got.Content != "" {
		t.Errorf("a refused include was saved: %q", got.Content)
	}

	r, err := e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeAccount, a.ID, "Header set X-Account 1\r\n")
	if err != nil || r.Content != "Header set X-Account 1" {
		t.Fatalf("account: %+v %v", r, err)
	}
	e.waitJob(t, r.JobID)
	r, err = e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, primary, "Header set X-Domain 1")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r.JobID)
	site, _ := e.fake.Site("alice")
	vh := e.vhosts(t, "alice")
	if site.Include != "Header set X-Account 1" || vh["alice.example"].Include != "Header set X-Domain 1" || vh["alias.example"].Include != "Header set X-Domain 1" {
		t.Errorf("site: %q, vhosts: %+v", site.Include, vh)
	}
	if got, _ := e.svc.GetWebInclude(ctx, e.admin, store.IncludeDomain, primary); got.Content != "Header set X-Domain 1" {
		t.Errorf("get: %+v", got)
	}

	// Removed.
	r, err = e.svc.SetWebInclude(ctx, client, e.admin, store.IncludeDomain, primary, "  ")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, r.JobID)
	if vh := e.vhosts(t, "alice"); vh["alice.example"].Include != "" {
		t.Errorf("still there: %q", vh["alice.example"].Include)
	}
}
