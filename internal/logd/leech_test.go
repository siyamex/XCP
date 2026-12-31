package logd

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

func TestParseLogin(t *testing.T) {
	l, ok := ParseLogin([]byte(`Alice.example:443 192.0.2.7 - bob%40x [02/Nov/2026:10:00:00 +0500] "GET /members/a%20b.pdf?x=1 HTTP/1.1" 200 510 "-" "agent"`))
	if !ok || l.Host != "alice.example" || l.User != "bob@x" || l.Path != "/members/a b.pdf" || l.IP != netip.MustParseAddr("192.0.2.7") || l.At.UTC().Hour() != 5 {
		t.Fatalf("%+v %v", l, ok)
	}
	for _, line := range []string{
		`alice.example:443 192.0.2.7 - - [02/Nov/2026:10:00:00 +0500] "GET / HTTP/1.1" 200 5 "-" "-"`,           // nobody signed in
		`alice.example:443 192.0.2.7 - bob [02/Nov/2026:10:00:00 +0500] "GET /members/ HTTP/1.1" 401 5 "-" "-"`, // a wrong password
		`alice.example:443 nonsense - bob [02/Nov/2026:10:00:00 +0500] "GET / HTTP/1.1" 200 5 "-" "-"`,
		`garbage`,
	} {
		if _, ok := ParseLogin([]byte(line)); ok {
			t.Errorf("accepted %s", line)
		}
	}
}

func TestLeech(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash := "$2a$10$" + strings.Repeat("a", 53)
	opts := agent.WebOptions{ProtectedDirs: []agent.ProtectedDir{
		{Path: "/members", Realm: "M", MaxIPs: 2, Users: []agent.HtUser{{Name: "bob", Hash: hash}, {Name: "eve", Hash: hash}}},
		{Path: "/open", Realm: "O", Users: []agent.HtUser{{Name: "bob", Hash: hash}}}, // no leech protection
	}}
	enc, _ := json.Marshal(opts)
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "f"}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "p", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		if err := store.InsertAccount(ctx, tx, &store.Account{ID: "A", Username: "alice", UID: 10001, PackageID: "P", PrimaryDomain: "alice.example", Status: store.AccountActive}); err != nil {
			return err
		}
		if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "D", AccountID: "A", Name: "alice.example", Kind: store.DomainPrimary, DocRoot: "public_html"}); err != nil {
			return err
		}
		return store.SetDomainWeb(ctx, tx, "D", string(enc), time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	q := jobs.NewQueue(db)
	in := &Ingester{DB: db, Queue: q, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	login := func(user, p, ip string, m time.Duration) Login {
		return Login{Host: "alice.example", User: user, Path: p, IP: netip.MustParseAddr(ip), At: at.Add(m)}
	}
	// Two addresses are allowed; the same address again, another folder, another user and an old login do not count.
	if err := in.leech(ctx, []Login{
		login("bob", "/members/a", "192.0.2.1", -3*time.Hour), // outside the window of the later logins
		login("bob", "/members", "192.0.2.2", 0),
		login("bob", "/members/x/y", "192.0.2.3", time.Minute),
		login("bob", "/members/z", "192.0.2.3", 2*time.Minute),
		login("bob", "/open/z", "192.0.2.9", 2*time.Minute),
		login("eve", "/members/z", "192.0.2.8", 2*time.Minute),
		login("bob", "/membersonly", "192.0.2.7", 2*time.Minute), // not below /members
	}, at); err != nil {
		t.Fatal(err)
	}
	if j, _ := q.Claim(ctx, "t", []string{jobSiteApply}, time.Minute); j != nil {
		t.Fatalf("locked too early: %s", j.Payload)
	}
	// A third address within two hours locks bob.
	if err := in.leech(ctx, []Login{login("bob", "/members/", "2001:db8::1", 30*time.Minute)}, at); err != nil {
		t.Fatal(err)
	}
	raw, _ := db.DomainWeb(ctx, "D")
	var got agent.WebOptions
	_ = json.Unmarshal([]byte(raw), &got)
	if !got.ProtectedDirs[0].Users[0].Locked || got.ProtectedDirs[0].Users[1].Locked || got.ProtectedDirs[1].Users[0].Locked {
		t.Fatalf("locks: %+v", got.ProtectedDirs)
	}
	if j, _ := q.Claim(ctx, "t", []string{jobSiteApply}, time.Minute); j == nil || !strings.Contains(string(j.Payload), `"account_id":"A"`) {
		t.Fatalf("no site job: %+v", j)
	}
	if j, _ := q.Claim(ctx, "t", []string{messages.JobNotice}, time.Minute); j == nil || !strings.Contains(string(j.Payload), `"kind":"leech_locked"`) || !strings.Contains(string(j.Payload), `"addresses":"3"`) {
		t.Fatalf("no notice: %+v", j)
	}
	// Locked: more logins do nothing.
	if err := in.leech(ctx, []Login{login("bob", "/members/", "192.0.2.50", 40*time.Minute)}, at); err != nil {
		t.Fatal(err)
	}
	if j, _ := q.Claim(ctx, "t", []string{jobSiteApply}, time.Minute); j != nil {
		t.Errorf("locked twice")
	}
}
