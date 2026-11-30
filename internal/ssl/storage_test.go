package ssl

import (
	"errors"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

func TestNamesCover(t *testing.T) {
	names := []string{"*.example.com", "shop.example"}
	for d, want := range map[string]bool{
		"a.example.com": true, "A.Example.COM": true, "example.com": false, "a.b.example.com": false,
		"shop.example": true, "www.shop.example": false, "xexample.com": false,
	} {
		if got := namesCover(names, d); got != want {
			t.Errorf("%s: %v", d, got)
		}
	}
}

func TestSSLStorage(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example.com")
	b, _ := e.account(t, "bob", "bob.example.com")
	e.account(t, "carol", "carol.example")
	cert, key := e.ca.pair(t, "*.example.com", "example.com")
	_, otherKey := e.ca.pair(t, "*.example.com")

	if _, err := e.svc.StoreCert(ctx, client, alice, StoreInput{Label: "x", Certificate: cert, Key: key}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer stores: %v", err)
	}
	if _, err := e.svc.StoredCerts(ctx, alice); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer lists: %v", err)
	}
	var ve *validate.Error
	if _, err := e.svc.StoreCert(ctx, client, e.admin, StoreInput{Label: "wild", Certificate: cert, Key: otherKey}); !errors.As(err, &ve) {
		t.Errorf("another key: %v", err)
	}
	if _, err := e.svc.StoreCert(ctx, client, e.admin, StoreInput{Label: " ", Certificate: cert, Key: key}); !errors.As(err, &ve) || ve.Field != "label" {
		t.Errorf("no label: %v", err)
	}
	sv, err := e.svc.StoreCert(ctx, client, e.admin, StoreInput{Label: "Wildcard", Certificate: cert, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	var matched []string
	for _, m := range sv.Matches {
		matched = append(matched, m.Domain+"/"+m.Account)
	}
	slices.Sort(matched)
	if !slices.Equal(matched, []string{"alice.example.com/alice", "bob.example.com/bob"}) || sv.Label != "Wildcard" {
		t.Errorf("stored: %+v", sv)
	}
	list, _ := e.svc.StoredCerts(ctx, e.admin)
	if len(list) != 1 || list[0].ID != sv.ID {
		t.Fatalf("list: %+v", list)
	}

	ad := e.ssl(t, e.admin, a.ID)["alice.example.com"]
	bd := e.ssl(t, e.admin, b.ID)["bob.example.com"]
	carolDoms, _ := store.ServerDomains(ctx, e.db.R)
	var carol string
	for _, d := range carolDoms {
		if d.Name == "carol.example" {
			carol = d.ID
		}
	}
	if _, err := e.svc.InstallStored(ctx, client, e.admin, sv.ID, []string{ad.DomainID, carol}); !errors.As(err, &ve) {
		t.Errorf("a domain it does not cover: %v", err)
	}
	if got := e.ssl(t, e.admin, a.ID)["alice.example.com"]; got.Certificate != nil {
		t.Error("a refused install was half done")
	}
	res, err := e.svc.InstallStored(ctx, client, e.admin, sv.ID, []string{ad.DomainID, bd.DomainID})
	if err != nil || len(res.Installed) != 2 {
		t.Fatalf("install: %+v %v", res, err)
	}
	for _, v := range res.Installed {
		e.waitJob(t, v.JobID)
	}
	e.served(t, "alice", func(m map[string]bool) bool { return m["alice.example.com"] })
	e.served(t, "bob", func(m map[string]bool) bool { return m["bob.example.com"] })
	if got := e.ssl(t, alice, a.ID)["alice.example.com"]; got.Certificate == nil || got.Certificate.Source != store.CertUpload {
		t.Errorf("alice sees: %+v", got)
	}

	// Removing it from the storage leaves the domains their copy.
	if err := e.svc.DeleteStoredCert(ctx, client, e.admin, sv.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteStoredCert(ctx, client, e.admin, sv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("again: %v", err)
	}
	if got := e.ssl(t, e.admin, b.ID)["bob.example.com"]; got.Certificate == nil {
		t.Error("bob lost his certificate")
	}
}
