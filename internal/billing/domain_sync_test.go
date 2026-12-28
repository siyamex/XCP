package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestDomainSyncProtectionAndContact(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	srv, calls := fakeNamecheap(t)
	r.s.UseRegistrarAPI(srv.URL)
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Registrar: &RegistrarInput{Kind: "namecheap", APIUser: "shop", ClientIP: "203.0.113.5", APIKey: "k"}}); err != nil {
		t.Fatal(err)
	}
	old := store.FormatTime(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	for _, d := range []string{"synced.com", "gone.com"} {
		if _, err := r.db.W.Exec(`INSERT INTO domain_registrations (domain, email, account_id, registrar, status, registered_at, expires_at) VALUES (?, 'ann@example.com', 'ACC1', 'namecheap', 'expired', ?, ?)`, d, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// The daily check: renewed elsewhere until 2031 and locked; the other domain's failure is noted on it alone.
	if err := r.s.domainSync(ctx, nopReporter{}); err != nil {
		t.Fatal(err)
	}
	regs, err := r.s.DomainRegistrations(ctx, r.admin)
	if err != nil || len(regs) != 2 {
		t.Fatal(regs, err)
	}
	gone, synced := regs[0], regs[1]
	if synced.Domain != "synced.com" || !synced.ExpiresAt.Equal(time.Date(2031, 6, 30, 0, 0, 0, 0, time.UTC)) || synced.Status != "active" || !synced.Locked || synced.Privacy || synced.RegStatus != "Ok" || synced.SyncedAt == nil {
		t.Fatalf("synced: %+v", synced)
	}
	if gone.SyncError == "" || gone.Status != "expired" {
		t.Fatalf("gone: %+v", gone)
	}
	n := len(calls())
	if err := r.s.domainSync(ctx, nopReporter{}); err != nil || len(calls()) != n {
		t.Fatal("checked again the same day", err)
	}

	// The owner unlocks it and hides the holder; anyone else does not find it.
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "ACC1"}, Session: &store.Session{}}
	stranger := &auth.Principal{Login: &store.Login{ID: "V", Role: store.RoleUser, AccountID: "ACC2"}, Session: &store.Session{}}
	no, yes := false, true
	if _, err := r.s.SetDomainProtection(ctx, c, stranger, "synced.com", DomainProtection{Locked: &no}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a stranger: %v", err)
	}
	got, err := r.s.SetDomainProtection(ctx, c, me, "Synced.com", DomainProtection{Locked: &no, Privacy: &yes})
	if err != nil || got.Locked || !got.Privacy {
		t.Fatalf("%+v %v", got, err)
	}
	cs := calls()
	lock, guard := cs[len(cs)-3], cs[len(cs)-1] // the lock, then the domain's WhoisGuard id, then privacy on
	if lock.Get("Command") != "namecheap.domains.setRegistrarLock" || lock.Get("LockAction") != "UNLOCK" ||
		guard.Get("Command") != "namecheap.whoisguard.enable" || guard.Get("WhoisguardID") != "77" || guard.Get("ForwardedToEmail") != "ann@example.com" {
		t.Fatalf("calls: %v", cs[len(cs)-3:])
	}

	// Namecheap gives no transfer code through its API.
	if _, err := r.s.DomainAuthCode(ctx, c, me, "synced.com"); !isConflict(err, "by_hand") {
		t.Fatalf("auth code: %v", err)
	}

	// A new holder, checked as a registrar checks it.
	holder := Profile{Name: "Ann New", Address: "2 High St", City: "Leeds", Postcode: "LS1 1AA", Country: "GB", Phone: "+44.1130000000"}
	bad := holder
	bad.Phone = "0113"
	if err := r.s.SetDomainContact(ctx, c, me, "synced.com", bad, "ann@example.com"); err == nil {
		t.Fatal("a phone the registrar refuses")
	}
	if err := r.s.SetDomainContact(ctx, c, me, "synced.com", holder, "ann.new@example.com"); err != nil {
		t.Fatal(err)
	}
	cs = calls()
	if f := cs[len(cs)-1]; f.Get("Command") != "namecheap.domains.setContacts" || f.Get("RegistrantLastName") != "New" || f.Get("TechEmailAddress") != "ann.new@example.com" {
		t.Fatalf("contacts: %v", f)
	}
}
