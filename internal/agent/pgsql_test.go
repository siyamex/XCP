package agent

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestScramVerifier(t *testing.T) {
	salt := []byte("0123456789abcdef")
	v := scramVerifier("pencil", salt, 4096)
	if !pgVerifierRe.MatchString(v) {
		t.Fatalf("bad format: %s", v)
	}
	// Recompute StoredKey and ServerKey as RFC 5802 defines them.
	salted, _ := pbkdf2.Key(sha256.New, "pencil", salt, 4096, 32)
	h := hmac.New(sha256.New, salted)
	h.Write([]byte("Client Key"))
	stored := sha256.Sum256(h.Sum(nil))
	h = hmac.New(sha256.New, salted)
	h.Write([]byte("Server Key"))
	want := "SCRAM-SHA-256$4096:" + base64.StdEncoding.EncodeToString(salt) + "$" +
		base64.StdEncoding.EncodeToString(stored[:]) + ":" + base64.StdEncoding.EncodeToString(h.Sum(nil))
	if v != want {
		t.Fatalf("got %s\nwant %s", v, want)
	}
	if a, b := ScramVerifier("x"), ScramVerifier("x"); a == b {
		t.Fatal("verifiers must be salted")
	}
}

func TestCheckPGAccount(t *testing.T) {
	v := ScramVerifier("pw")
	ok := PGAccount{Username: "alice", Databases: []string{"alice_shop"}, Users: []PGUser{{Name: "alice_app", Verifier: v, Grants: []PGGrant{{Database: "alice_shop"}}}}}
	if err := CheckPGAccount(ok); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]PGAccount{
		"other prefix":  {Username: "alice", Databases: []string{"bob_shop"}},
		"bad username":  {Username: "a_b"},
		"quote in name": {Username: "alice", Databases: []string{`alice_x"`}},
		"bad verifier":  {Username: "alice", Users: []PGUser{{Name: "alice_app", Verifier: "md5abc'"}}},
		"foreign grant": {Username: "alice", Users: []PGUser{{Name: "alice_app", Verifier: v, Grants: []PGGrant{{Database: "alice_other"}}}}},
		"too long":      {Username: "alice", Databases: []string{"alice_" + strings.Repeat("x", 60)}},
	} {
		if CheckPGAccount(a) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// fakePG records scripts and answers the state query from a fixed state.
type fakePG struct {
	state   string
	scripts []string // "db: script"
}

func (f *fakePG) run(_ context.Context, db, script string) (string, error) {
	if strings.HasPrefix(script, "SELECT 'u', rolname") {
		return f.state, nil
	}
	if strings.HasPrefix(script, "SELECT r.rolname") { // sign-on roles: none
		return "", nil
	}
	f.scripts = append(f.scripts, db+": "+script)
	return "", nil
}

func TestPGApplyAccount(t *testing.T) {
	f := &fakePG{state: "u\talice_old\nu\talice_app\nd\talice_shop\no\txcp:alice_shop\n"}
	p := &PostgreSQL{SQL: f.run}
	v := ScramVerifier("pw")
	err := p.ApplyAccount(context.Background(), PGAccount{
		Username:  "alice",
		Databases: []string{"alice_shop", "alice_new"},
		Users: []PGUser{
			{Name: "alice_app", Verifier: v, Grants: []PGGrant{{Database: "alice_shop"}}},
			{Name: "alice_ro", Verifier: v, Grants: []PGGrant{{Database: "alice_shop", ReadOnly: true}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.scripts) != 4 {
		t.Fatalf("want global, two databases, drop; got %d:\n%s", len(f.scripts), strings.Join(f.scripts, "\n---\n"))
	}
	global := f.scripts[0]
	for _, want := range []string{
		`CREATE ROLE "xcp:alice_new" NOLOGIN;`,
		`CREATE DATABASE "alice_new" OWNER "xcp:alice_new";`,
		`ALTER DATABASE "alice_shop" OWNER TO "xcp:alice_shop";`,
		`REVOKE ALL ON DATABASE "alice_new" FROM PUBLIC;`,
		`ALTER ROLE "alice_app" WITH LOGIN`,
		`CREATE ROLE "alice_ro" WITH LOGIN`,
		`GRANT "xcp:alice_shop" TO "alice_app";`,
		`ALTER ROLE "alice_app" IN DATABASE "alice_shop" SET role = 'xcp:alice_shop';`,
		`REVOKE "xcp:alice_shop" FROM "alice_ro";`,
		`GRANT CONNECT ON DATABASE "alice_shop" TO "alice_ro";`,
		`REVOKE CONNECT ON DATABASE "alice_new" FROM "alice_app";`,
	} {
		if !strings.Contains(global, want) {
			t.Errorf("global script lacks %s\n%s", want, global)
		}
	}
	if strings.Contains(global, `CREATE ROLE "xcp:alice_shop"`) || strings.Contains(global, `CREATE DATABASE "alice_shop"`) {
		t.Errorf("made what exists:\n%s", global)
	}
	shop := f.scripts[2] // databases in name order: alice_new, alice_shop
	if !strings.HasPrefix(shop, "alice_shop: ") ||
		!strings.Contains(shop, `ALTER DEFAULT PRIVILEGES FOR ROLE "xcp:alice_shop" IN SCHEMA public GRANT SELECT ON TABLES TO "alice_ro";`) ||
		!strings.Contains(shop, `REVOKE SELECT ON ALL TABLES IN SCHEMA public FROM "alice_app";`) ||
		!strings.Contains(shop, `DROP OWNED BY "alice_old";`) {
		t.Errorf("per-database script:\n%s", shop)
	}
	if drop := f.scripts[3]; drop != "postgres: DROP OWNED BY \"alice_old\";\nDROP ROLE \"alice_old\";\n" {
		t.Errorf("drop script: %q", drop)
	}
}

func TestPGApplyLocked(t *testing.T) {
	f := &fakePG{}
	p := &PostgreSQL{SQL: f.run}
	err := p.ApplyAccount(context.Background(), PGAccount{Username: "bob", Locked: true, Users: []PGUser{{Name: "bob_x", Verifier: ScramVerifier("pw")}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.scripts) != 1 || !strings.Contains(f.scripts[0], `CREATE ROLE "bob_x" WITH NOLOGIN`) {
		t.Fatalf("%q", f.scripts)
	}
}

func TestPGRemoveAccount(t *testing.T) {
	f := &fakePG{state: "u\tcarol_a\nd\tcarol_db\no\tcarol_db\no\tcarol_gone\n"}
	f.state = strings.ReplaceAll(f.state, "o\tcarol", "o\txcp:carol")
	p := &PostgreSQL{SQL: f.run}
	dbs, users, err := p.RemoveAccount(context.Background(), "carol")
	if err != nil || dbs != 1 || users != 1 {
		t.Fatal(dbs, users, err)
	}
	want := "postgres: DROP DATABASE IF EXISTS \"carol_db\" WITH (FORCE);\nDROP ROLE IF EXISTS \"xcp:carol_db\";\n" +
		"DROP ROLE IF EXISTS \"xcp:carol_gone\";\nDROP OWNED BY \"carol_a\";\nDROP ROLE \"carol_a\";\n"
	if len(f.scripts) != 1 || f.scripts[0] != want {
		t.Fatalf("%q", f.scripts)
	}
}

func TestPGRenameAndDrop(t *testing.T) {
	f := &fakePG{state: "d\tdan_a\no\txcp:dan_a\nd\tdan_b\n"}
	p := &PostgreSQL{SQL: f.run}
	if err := p.RenameDatabase(context.Background(), "dan", "dan_a", "dan_b"); err == nil {
		t.Fatal("renamed onto an existing database")
	}
	if err := p.RenameDatabase(context.Background(), "dan", "dan_a", "dan_c"); err != nil {
		t.Fatal(err)
	}
	if s := f.scripts[0]; !strings.Contains(s, `ALTER DATABASE "dan_a" RENAME TO "dan_c";`) || !strings.Contains(s, `ALTER ROLE "xcp:dan_a" RENAME TO "xcp:dan_c";`) {
		t.Fatal(s)
	}
	if dropped, err := p.DropDatabase(context.Background(), "dan", "dan_x"); dropped || err != nil {
		t.Fatal("dropped a missing database", err)
	}
	if dropped, err := p.DropDatabase(context.Background(), "dan", "dan_b"); !dropped || err != nil {
		t.Fatal(dropped, err)
	}
}

func TestPGApplyRefusesLeftovers(t *testing.T) {
	// A former account "erin" left erin_shop (marked with its own ID) and erin_old.
	f := &fakePG{state: "d\terin_shop\txcp:OLDID\no\txcp:erin_shop\nd\terin_old\txcp:X\no\txcp:erin_old\n"}
	p := &PostgreSQL{SQL: f.run}
	v := ScramVerifier("pw")
	err := p.ApplyAccount(context.Background(), PGAccount{
		Username: "erin", Databases: []string{"erin_shop"}, IDs: map[string]string{"erin_shop": "NEWID"},
		Users: []PGUser{{Name: "erin_app", Verifier: v, Grants: []PGGrant{{Database: "erin_shop"}}}},
	})
	if err == nil || !strings.Contains(err.Error(), "not made for this account") || len(f.scripts) != 0 {
		t.Fatalf("took over a former account's database: %v %q", err, f.scripts)
	}

	// Its own database is kept; the leftover one keeps no member and no CONNECT.
	f = &fakePG{state: "d\terin_shop\txcp:NEWID\no\txcp:erin_shop\nd\terin_old\txcp:X\no\txcp:erin_old\n"}
	p = &PostgreSQL{SQL: f.run}
	err = p.ApplyAccount(context.Background(), PGAccount{
		Username: "erin", Databases: []string{"erin_shop"}, IDs: map[string]string{"erin_shop": "NEWID"},
		Users: []PGUser{{Name: "erin_app", Verifier: v, Grants: []PGGrant{{Database: "erin_shop"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	g := f.scripts[0]
	for _, want := range []string{`REVOKE "xcp:erin_old" FROM "erin_app";`, `REVOKE CONNECT ON DATABASE "erin_old" FROM "erin_app";`, `GRANT "xcp:erin_shop" TO "erin_app";`} {
		if !strings.Contains(g, want) {
			t.Errorf("lacks %s:\n%s", want, g)
		}
	}

	// A new database is marked.
	f = &fakePG{}
	p = &PostgreSQL{SQL: f.run}
	if err := p.ApplyAccount(context.Background(), PGAccount{Username: "erin", Databases: []string{"erin_new"}, IDs: map[string]string{"erin_new": "ID1"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.scripts[0], `COMMENT ON DATABASE "erin_new" IS 'xcp:ID1';`) {
		t.Fatal(f.scripts[0])
	}
}

func TestDumpEntry(t *testing.T) {
	for name, want := range map[string]string{
		"mysql/alice_shop.sql": "mysql alice_shop alice_shop",
		"pgsql/alice_shop.sql": "pgsql alice_shop pgsql:alice_shop",
	} {
		key, engine, db, ok := dumpEntry(name)
		if !ok || engine+" "+db+" "+key != want {
			t.Errorf("%s: %s %s %s %v", name, engine, db, key, ok)
		}
	}
	for _, name := range []string{"mysql/.sql", "pgsql/x.txt", "homedir/pgsql/x.sql", "other/x.sql"} {
		if _, _, _, ok := dumpEntry(name); ok {
			t.Errorf("%s taken for a dump", name)
		}
	}
}

func TestPGSignon(t *testing.T) {
	now := time.Now()
	s := pgSignonScript("xcp_sso_alice_x_y", "secret", now, []string{"alice_shop"})
	for _, want := range []string{
		`CREATE ROLE "xcp_sso_alice_x_y" WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION`,
		`VALID UNTIL '` + now.UTC().Format(time.RFC3339) + `'`,
		`GRANT "xcp:alice_shop" TO "xcp_sso_alice_x_y";`,
		`ALTER ROLE "xcp_sso_alice_x_y" IN DATABASE "alice_shop" SET role = 'xcp:alice_shop';`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %s\n%s", want, s)
		}
	}
	if strings.Contains(s, "secret") {
		t.Error("the script has the password in the clear")
	}
	p := &PostgreSQL{SQL: (&fakePG{}).run}
	if _, err := p.Signon(context.Background(), "alice", []string{"bob_shop"}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("another account's database: %v", err)
	}

	// Expired roles go, what they own goes to the owner role; one still valid and one XCP did not make stay.
	old, fresh := signonName("alice", now.Add(-time.Minute), "aaaaaa"), signonName("bob", now.Add(time.Hour), "bbbbbb")
	var scripts []string
	p.SQL = func(_ context.Context, db, script string) (string, error) {
		if strings.HasPrefix(script, "SELECT r.rolname") {
			return old + "\talice_a\n" + old + "\talice_b\n" + fresh + "\tbob_x\nxcp_sso_other\t\n", nil
		}
		scripts = append(scripts, db+": "+script)
		return "", nil
	}
	n, err := p.ExpireSignons(context.Background())
	all := strings.Join(scripts, "")
	if err != nil || n != 1 || len(scripts) != 4 || strings.Contains(all, "bob") || strings.Contains(all, "other") ||
		scripts[1] != `alice_a: REASSIGN OWNED BY "`+old+`" TO "xcp:alice_a";`+"\n"+`DROP OWNED BY "`+old+`";`+"\n" ||
		scripts[3] != `postgres: DROP ROLE "`+old+`";`+"\n" {
		t.Errorf("expire: %d %v\n%s", n, err, all)
	}
}
