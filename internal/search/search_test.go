package search

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/prefs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func TestFind(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := store.FormatTime(time.Now())
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "f"}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "p", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		for i, u := range []string{"alice", "bob"} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u, Username: u, UID: 10001 + i, PackageID: "P", PrimaryDomain: u + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
			if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "d" + u, AccountID: u, Name: u + ".example", Kind: store.DomainPrimary, DocRoot: "public_html"}); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`INSERT INTO mailboxes (id, domain_id, local_part, password_hash, created_at, updated_at) VALUES ('m1', 'dalice', 'sales', 'x', '` + now + `', '` + now + `')`,
			`INSERT INTO mail_forwarders (id, domain_id, local_part, destinations, created_at) VALUES ('f1', 'dalice', 'shop', '["sales@alice.example"]', '` + now + `')`,
			`INSERT INTO mailboxes (id, domain_id, local_part, password_hash, created_at, updated_at) VALUES ('m2', 'dbob', 'sales', 'x', '` + now + `', '` + now + `')`,
			`INSERT INTO databases (id, account_id, name, created_at) VALUES ('db1', 'alice', 'alice_shop', '` + now + `')`,
			`INSERT INTO app_installs (id, account_id, recipe, version, folder, url, status, created_at, updated_at) VALUES ('i1', 'alice', 'opencart', '4', 'public_html/shop', 'https://alice.example/shop', 'ok', '` + now + `', '` + now + `')`,
			`INSERT INTO app_installs (id, account_id, recipe, version, folder, url, status, created_at, updated_at) VALUES ('i2', 'bob', 'opencart', '4', 'public_html/shop', 'https://bob.example/shop', 'ok', '` + now + `', '` + now + `')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE accounts SET owner_id = NULL`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(db)
	alice := &auth.Principal{Login: &store.Login{ID: "la", Role: store.RoleUser, AccountID: "alice"}, Session: &store.Session{}}
	got, err := s.Find(ctx, alice, "shop")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, it := range got {
		kinds[it.Kind] = it.Label + " | " + it.Detail
	}
	if kinds["forwarder"] != "shop@alice.example | sales@alice.example" || kinds["database"] != "alice_shop | " ||
		kinds["app"] != "https://alice.example/shop | opencart" || len(got) != 3 {
		t.Errorf("alice: %+v", got)
	}
	if got, _ := s.Find(ctx, alice, "sales"); len(got) != 1 { // her mailbox, not bob's
		t.Errorf("sales: %+v", got)
	}
	if got, _ := s.Find(ctx, alice, "opencart"); len(got) != 1 || got[0].To != "/installer" { // her install, not bob's
		t.Errorf("by app: %+v", got)
	}
	if got, _ := s.Find(ctx, alice, "%"); len(got) != 0 {
		t.Errorf("a lone %%: %+v", got)
	}
	if got, _ := s.Find(ctx, alice, "b"); len(got) != 0 {
		t.Errorf("one letter: %+v", got)
	}
	admin := &auth.Principal{Login: &store.Login{ID: "a", Role: store.RoleAdmin}, Session: &store.Session{}}
	if got, _ := s.Find(ctx, admin, "bob.exa"); len(got) != 1 || got[0].Kind != "account" || got[0].To != "/accounts/bob" {
		t.Errorf("admin: %+v", got)
	}

	// Preferences.
	if _, err := db.W.ExecContext(ctx, `INSERT INTO logins (id, username, role, password_hash, created_at, updated_at) VALUES ('la', 'alice', 'user', 'x', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	ps := prefs.NewService(db)
	if p, err := ps.Get(ctx, alice); err != nil || p != prefs.Defaults {
		t.Errorf("defaults: %+v %v", p, err)
	}
	var ve *validate.Error
	if _, err := ps.Set(ctx, alice, prefs.Prefs{Language: "xx", DateFormat: "iso", Theme: "dark"}); err == nil || !asValidate(err, &ve) {
		t.Errorf("bad language: %v", err)
	}
	want := prefs.Prefs{Language: "en", DateFormat: "iso", Theme: "dark"}
	if _, err := ps.Set(ctx, alice, want); err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Get(ctx, alice); p != want {
		t.Errorf("saved: %+v", p)
	}
}

func asValidate(err error, ve **validate.Error) bool {
	v, ok := err.(*validate.Error) //nolint:errorlint // returned as is
	*ve = v
	return ok
}
