package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
)

// D1: one customer login reaches the other accounts it linked with their own passwords, and a session works on one at a time.
func TestLinkedAccounts(t *testing.T) {
	e := newEnv(t)
	e.svc.now = time.Now
	if err := store.SaveFeatureList(ctx, e.db.W, &store.FeatureList{ID: "F", Name: "f"}, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePackage(ctx, e.db.W, &store.Package{ID: "P", Name: "p", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
		t.Fatal(err)
	}
	for i, u := range []string{"bakery", "cafe", "shop"} {
		if _, err := e.db.W.Exec(`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at)
			VALUES (?, ?, ?, 'P', ?, '', '', 'active', '', ?, ?)`, "A-"+u, u, 20000+i, u+".example", store.FormatTime(time.Now()), store.FormatTime(time.Now())); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.CreateLogin(ctx, client, nil, NewLogin{Username: u, Password: pw + u, Role: store.RoleUser, AccountID: "A-" + u}); err != nil {
			t.Fatal(err)
		}
	}
	token := e.login(t, "bakery", pw+"bakery").Token
	p := e.principal(t, token)
	if _, err := e.svc.LinkAccount(ctx, client, p, "cafe", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if _, err := e.svc.LinkAccount(ctx, client, p, "nobody", "x"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("an unknown name answered differently:", err)
	}
	if _, err := e.svc.LinkAccount(ctx, client, p, "bakery", pw+"bakery"); err == nil {
		t.Fatal("linked to itself")
	}
	a, err := e.svc.LinkAccount(ctx, client, p, "Cafe", pw+"cafe")
	if err != nil || a.ID != "A-cafe" {
		t.Fatal(a, err)
	}
	// A login with two-factor sign-in cannot be linked.
	if _, err := e.db.W.Exec(`UPDATE logins SET totp_secret_enc = x'01' WHERE username = 'shop'`); err != nil {
		t.Fatal(err)
	}
	var cf *apperr.Conflict
	if _, err := e.svc.LinkAccount(ctx, client, p, "shop", pw+"shop"); !errors.As(err, &cf) || cf.Code != "second_factor" {
		t.Fatal(err)
	}
	list, err := e.svc.MyAccounts(ctx, p)
	if err != nil || len(list) != 2 || !list[0].Own || !list[0].Current || list[1].ID != "A-cafe" {
		t.Fatalf("%+v %v", list, err)
	}
	// Switching: the next request works on the other account; one never linked cannot be chosen.
	if err := e.svc.SwitchAccount(ctx, client, p, "A-shop"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := e.svc.SwitchAccount(ctx, client, p, "A-cafe"); err != nil {
		t.Fatal(err)
	}
	if p2 := e.principal(t, token); p2.Login.AccountID != "A-cafe" {
		t.Fatalf("works on %s", p2.Login.AccountID)
	}
	// Unlinked, the session goes back to its own account.
	p2 := e.principal(t, token)
	if err := e.svc.UnlinkAccount(ctx, client, p2, "A-cafe"); err != nil {
		t.Fatal(err)
	}
	if p3 := e.principal(t, token); p3.Login.AccountID != "A-bakery" {
		t.Fatalf("still on %s", p3.Login.AccountID)
	}
	// Admins have nothing to link.
	e.createAdmin(t, "root9", pw)
	if _, err := e.svc.MyAccounts(ctx, e.principal(t, e.login(t, "root9", pw).Token)); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
}
