package ips_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/ips"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
	pw     = "a long enough test password"
)

type env struct {
	svc   *ips.Service
	accts *accounts.Service
	doms  *domains.Service
	db    *store.DB
	q     *jobs.Queue
	fake  *agentrpc.Fake
	admin *auth.Principal
	pkg   string
	au    *auth.Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	au, err := auth.NewService(db, rec, box, auth.Options{SessionIdle: time.Hour, SessionMax: time.Hour, Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: log})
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
	zs := zones.NewService(db, rec, pl, q, fake, zones.StaticHosts{})
	if err := db.SetSetting(ctx, "dns", zones.Settings{
		Nameservers: []string{"ns1.host.example", "ns2.host.example"}, IPv4: "192.0.2.10", IPv6: "2001:db8::10",
		TTL: 3600, Template: zones.DefaultTemplate(),
	}); err != nil {
		t.Fatal(err)
	}
	doms := domains.NewService(db, rec, pl, q, fake, zs, domains.StaticTXT{}, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, doms, zs)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	accts.RegisterJobs(w)
	doms.RegisterJobs(w)
	zs.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	svc := ips.NewService(db, rec, zs, doms)
	// 10.0.0.5 is the main (behind NAT: public 192.0.2.10); 10.0.0.6,
	// 10.0.0.7 and 2001:db8::20 are extra; 10.0.0.9 is not registered.
	svc.Interfaces = func() []string { return []string{"10.0.0.5", "10.0.0.6", "10.0.0.7", "10.0.0.9", "2001:db8::20"} }
	svc.Primary = func() []string { return []string{"10.0.0.5"} }
	return &env{svc: svc, accts: accts, doms: doms, db: db, q: q, fake: fake, admin: admin, pkg: pkgs[0].ID, au: au}
}

func (e *env) account(t *testing.T, user string) accounts.Account {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: user + ".example", PackageID: e.pkg, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, func() bool { got, _ := e.accts.Get(ctx, e.admin, a.ID); return got.Status == store.AccountActive })
	return a
}

func (e *env) waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *env) waitJob(t *testing.T, id string) {
	t.Helper()
	e.waitFor(t, func() bool {
		j, err := e.q.Get(ctx, id)
		return err == nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed)
	})
	if j, _ := e.q.Get(ctx, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("job %s failed: %s", id, j.Error)
	}
}

// addr returns the content of the zone's record of a name and type.
func (e *env) addr(t *testing.T, zone, name, typ string) string {
	t.Helper()
	z, err := store.ZoneByName(ctx, e.db.R, zone)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := store.ZoneRecords(ctx, e.db.R, z.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Name == name && r.Type == typ {
			return r.Content
		}
	}
	return ""
}

func field(err error) string {
	var ve *validate.Error
	if errors.As(err, &ve) {
		return ve.Field + ":" + ve.Code
	}
	return ""
}

func TestAdd(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		in   ips.AddInput
		want string
	}{
		{ips.AddInput{Address: "nope"}, "address:" + validate.CodeFormat},
		{ips.AddInput{Address: "127.0.0.1"}, "address:" + validate.CodeFormat},
		{ips.AddInput{Address: "10.0.0.8"}, "address:not_on_server"},
		{ips.AddInput{Address: "10.0.0.5"}, "address:main_address"},
		{ips.AddInput{Address: "10.0.0.6", Public: "192.0.2.10"}, "address:main_address"},
		{ips.AddInput{Address: "10.0.0.6", Public: "10.1.1.1"}, "public:" + validate.CodeFormat},
		{ips.AddInput{Address: "10.0.0.6", Public: "2001:db8::99"}, "public:" + validate.CodeFormat},
	} {
		if _, err := e.svc.Add(ctx, client, e.admin, c.in); field(err) != c.want {
			t.Errorf("%+v: %v, want %s", c.in, err, c.want)
		}
	}
	ip, err := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "10.0.0.6", Public: "198.51.100.6", Note: "shop"})
	if err != nil || ip.Family != 4 || !ip.OnServer {
		t.Fatal(ip, err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "10.0.0.6"}); field(err) != "address:exists" {
		t.Errorf("twice: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "2001:db8::20"}); err != nil {
		t.Fatal(err)
	}
	o, err := e.svc.List(ctx, e.admin)
	if err != nil || len(o.Items) != 2 || o.Items[0].Address != "10.0.0.6" || o.Items[1].Family != 6 {
		t.Fatalf("%+v %v", o, err)
	}
	if !slices.Equal(o.Unused, []string{"10.0.0.7", "10.0.0.9"}) || o.Main.IPv4 != "192.0.2.10" {
		t.Errorf("unused %v main %+v", o.Unused, o.Main)
	}
	if _, err := e.svc.List(ctx, nil); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
}

func TestAssign(t *testing.T) {
	e := newEnv(t)
	a := e.account(t, "ded1")
	b := e.account(t, "ded2")
	v4, err := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "10.0.0.6", Public: "198.51.100.6"})
	if err != nil {
		t.Fatal(err)
	}
	v6, err := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "2001:db8::20"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.addr(t, "ded1.example", "ded1.example", "A"); got != "192.0.2.10" {
		t.Fatalf("before: %q", got)
	}

	if _, err := e.svc.Assign(ctx, client, e.admin, a.ID, ips.AssignInput{IPv4: v6.ID}); field(err) != "ipv4:"+validate.CodeFormat {
		t.Errorf("wrong family: %v", err)
	}
	res, err := e.svc.Assign(ctx, client, e.admin, a.ID, ips.AssignInput{IPv4: v4.ID, IPv6: v6.ID})
	if err != nil || res.JobID == "" || res.RecordsMoved != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	e.waitJob(t, res.JobID)
	if site, _ := e.fake.Site("ded1"); !slices.Equal(site.Addresses, []string{"10.0.0.6", "2001:db8::20"}) {
		t.Errorf("site addresses %v", site.Addresses)
	}
	for _, c := range []struct{ name, typ, want string }{
		{"ded1.example", "A", "198.51.100.6"},
		{"ded1.example", "AAAA", "2001:db8::20"},
		{"mail.ded1.example", "A", "192.0.2.10"}, // mail stays on the main address
		{"mail.ded1.example", "AAAA", "2001:db8::10"},
	} {
		if got := e.addr(t, "ded1.example", c.name, c.typ); got != c.want {
			t.Errorf("%s %s = %q, want %q", c.name, c.typ, got, c.want)
		}
	}
	if got := e.addr(t, "ded2.example", "ded2.example", "A"); got != "192.0.2.10" {
		t.Errorf("another account moved: %q", got)
	}

	// The same again changes nothing; another account cannot have it.
	if res, err := e.svc.Assign(ctx, client, e.admin, a.ID, ips.AssignInput{IPv4: v4.ID, IPv6: v6.ID}); err != nil || res.JobID != "" {
		t.Errorf("again: %+v %v", res, err)
	}
	if _, err := e.svc.Assign(ctx, client, e.admin, b.ID, ips.AssignInput{IPv4: v4.ID}); field(err) != "ipv4:taken" {
		t.Errorf("taken: %v", err)
	}
	var c *apperr.Conflict
	if err := e.svc.Remove(ctx, client, e.admin, v4.ID); !errors.As(err, &c) || c.Code != "in_use" {
		t.Errorf("remove in use: %v", err)
	}

	// A new domain of the account points to its address from the start.
	d, err := e.doms.Add(ctx, client, e.admin, a.ID, domains.AddInput{Kind: "addon", Name: "shop.example"})
	if err != nil {
		t.Fatal(err)
	}
	_ = d
	e.waitFor(t, func() bool { return e.addr(t, "shop.example", "shop.example", "A") != "" })
	if got := e.addr(t, "shop.example", "shop.example", "A"); got != "198.51.100.6" {
		t.Errorf("new domain: %q", got)
	}
	if got := e.addr(t, "shop.example", "mail.shop.example", "A"); got != "192.0.2.10" {
		t.Errorf("new domain's mail: %q", got)
	}

	// Back to the shared addresses.
	res, err = e.svc.Assign(ctx, client, e.admin, a.ID, ips.AssignInput{})
	if err != nil || res.RecordsMoved != 4 {
		t.Fatalf("back: %+v %v", res, err)
	}
	e.waitJob(t, res.JobID)
	if got := e.addr(t, "ded1.example", "ded1.example", "A"); got != "192.0.2.10" {
		t.Errorf("back: %q", got)
	}
	if site, _ := e.fake.Site("ded1"); len(site.Addresses) != 0 {
		t.Errorf("site addresses %v", site.Addresses)
	}
	if err := e.svc.Remove(ctx, client, e.admin, v4.ID); err != nil {
		t.Errorf("remove: %v", err)
	}
}

func TestDelegation(t *testing.T) {
	e := newEnv(t)
	rl, err := e.au.CreateLogin(ctx, client, e.admin, auth.NewLogin{Username: "resell", Password: pw, Role: store.RoleReseller})
	if err != nil {
		t.Fatal(err)
	}
	res := &auth.Principal{Login: rl, Session: &store.Session{}}
	mine, other := e.account(t, "mine"), e.account(t, "other")
	if _, err := e.db.W.ExecContext(ctx, `UPDATE accounts SET owner_id = ? WHERE id = ?`, rl.ID, mine.ID); err != nil {
		t.Fatal(err)
	}
	a6, _ := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "10.0.0.6", Public: "198.51.100.6"})
	a7, _ := e.svc.Add(ctx, client, e.admin, ips.AddInput{Address: "10.0.0.7", Public: "198.51.100.7"})

	// Not the reseller's yet: they see nothing and cannot use it.
	if o, err := e.svc.List(ctx, res); err != nil || len(o.Items) != 0 || len(o.Unused) != 0 {
		t.Errorf("before: %+v %v", o, err)
	}
	var ve *validate.Error
	if _, err := e.svc.Assign(ctx, client, res, mine.ID, ips.AssignInput{IPv4: a6.ID}); !errors.As(err, &ve) {
		t.Errorf("an address not delegated: %v", err)
	}
	if _, err := e.svc.Delegate(ctx, client, res, a6.ID, rl.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller delegates: %v", err)
	}
	if _, err := e.svc.Delegate(ctx, client, e.admin, a6.ID, e.admin.Login.ID); !errors.As(err, &ve) {
		t.Errorf("to an admin: %v", err)
	}
	v, err := e.svc.Delegate(ctx, client, e.admin, a6.ID, rl.ID)
	if err != nil || v.Reseller == nil || v.Reseller.Username != "resell" {
		t.Fatalf("delegate: %+v %v", v, err)
	}
	o, _ := e.svc.List(ctx, res)
	if len(o.Items) != 1 || o.Items[0].ID != a6.ID || o.Main.Accounts != 1 {
		t.Errorf("the reseller's list: %+v", o)
	}
	// The reseller dedicates it to their customer; not to someone else's, nor another address.
	if _, err := e.svc.Assign(ctx, client, res, other.ID, ips.AssignInput{IPv4: a6.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another's account: %v", err)
	}
	if _, err := e.svc.Assign(ctx, client, res, mine.ID, ips.AssignInput{IPv4: a7.ID}); !errors.As(err, &ve) {
		t.Errorf("an address not theirs: %v", err)
	}
	r, err := e.svc.Assign(ctx, client, res, mine.ID, ips.AssignInput{IPv4: a6.ID})
	if err != nil || r.JobID == "" {
		t.Fatalf("assign: %+v %v", r, err)
	}
	// The admin cannot give a delegated address to another reseller's (or their own) account.
	if _, err := e.svc.Assign(ctx, client, e.admin, other.ID, ips.AssignInput{IPv4: a6.ID}); !errors.As(err, &ve) {
		t.Errorf("admin, delegated to another: %v", err)
	}
	// Taking it back while a customer of the reseller has it: refused unless it stays theirs.
	if _, err := e.svc.Delegate(ctx, client, e.admin, a6.ID, ""); !conflict(err, "in_use") {
		t.Errorf("take back in use: %v", err)
	}
	if _, err := e.svc.Assign(ctx, client, res, mine.ID, ips.AssignInput{}); err != nil {
		t.Fatal(err)
	}
	if v, err := e.svc.Delegate(ctx, client, e.admin, a6.ID, ""); err != nil || v.Reseller != nil {
		t.Errorf("take back: %+v %v", v, err)
	}
}

func conflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}
