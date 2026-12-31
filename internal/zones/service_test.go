package zones_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/dnsrr"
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
	svc   *zones.Service
	doms  *domains.Service
	accts *accounts.Service
	plans *plans.Service
	db    *store.DB
	fake  *agentrpc.Fake
	q     *jobs.Queue
	hosts zones.StaticHosts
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
	hosts := zones.StaticHosts{}
	svc := zones.NewService(db, rec, pl, q, fake, hosts)
	// Fixed settings, not the test machine's addresses.
	if err := db.SetSetting(ctx, "dns", zones.Settings{
		Nameservers: []string{"ns1.host.example", "ns2.host.example"}, IPv4: "192.0.2.10", IPv6: "2001:db8::10",
		TTL: 3600, Template: zones.DefaultTemplate(),
	}); err != nil {
		t.Fatal(err)
	}
	doms := domains.NewService(db, rec, pl, q, fake, svc, domains.StaticTXT{}, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, doms, svc)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	accts.RegisterJobs(w)
	doms.RegisterJobs(w)
	svc.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return &env{svc: svc, doms: doms, accts: accts, plans: pl, db: db, fake: fake, q: q, hosts: hosts, admin: admin, pkgID: pkgs[0].ID}
}

func (e *env) account(t *testing.T, user, domain string) (accounts.Account, *auth.Principal) {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: domain, PackageID: e.pkgID, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { got, _ := e.accts.Get(ctx, e.admin, a.ID); return got.Status == store.AccountActive })
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// served returns the "name type content" lines the fake DNS server holds for a zone.
func (e *env) served(zone string) []string {
	z, ok := e.fake.Zone(zone)
	if !ok {
		return nil
	}
	var out []string
	for _, r := range z.Records {
		out = append(out, dnsrr.Relative(r.Name, zone)+" "+r.Type+" "+r.Content)
	}
	slices.Sort(out)
	return out
}

func (e *env) waitServed(t *testing.T, zone string, cond func([]string) bool) []string {
	t.Helper()
	var got []string
	deadline := time.Now().Add(60 * time.Second)
	for {
		if got = e.served(zone); cond(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("zone %s: served %q", zone, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func has(lines ...string) func([]string) bool {
	return func(got []string) bool {
		for _, l := range lines {
			if !slices.Contains(got, l) {
				return false
			}
		}
		return true
	}
}

func lacks(lines ...string) func([]string) bool {
	return func(got []string) bool {
		for _, l := range lines {
			if slices.Contains(got, l) {
				return false
			}
		}
		return got != nil
	}
}

func (e *env) add(t *testing.T, accountID string, in domains.AddInput) domains.Domain {
	t.Helper()
	d, err := e.doms.Add(ctx, client, e.admin, accountID, in)
	if err != nil {
		t.Fatalf("add %+v: %v", in, err)
	}
	return d
}

func TestZonesFollowDomains(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "alice", "example.com")
	got := e.waitServed(t, "example.com", func(s []string) bool { return len(s) > 0 })
	want := []string{
		`@ A 192.0.2.10`, `@ AAAA 2001:db8::10`, `@ MX 10 mail.example.com.`, `@ TXT "v=spf1 a mx ~all"`,
		`_dmarc TXT "v=DMARC1; p=none"`, `mail A 192.0.2.10`, `mail AAAA 2001:db8::10`, `www CNAME example.com.`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("new zone =\n%q\nwant\n%q", got, want)
	}
	if z, _ := e.fake.Zone("example.com"); !slices.Equal(z.Nameservers, []string{"ns1.host.example", "ns2.host.example"}) || z.Hostmaster != "hostmaster.example.com" {
		t.Fatalf("zone NS/SOA = %+v", z)
	}

	primary := e.mustDomains(t, a.ID)[0]
	blog := e.add(t, a.ID, domains.AddInput{Kind: store.DomainSub, Name: "blog", ParentID: primary.ID})
	deep := e.add(t, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "deep.example.com"})
	e.waitServed(t, "example.com", has("blog A 192.0.2.10", "blog AAAA 2001:db8::10", "deep A 192.0.2.10", "www.deep CNAME deep.example.com."))
	shop := e.add(t, a.ID, domains.AddInput{Kind: store.DomainAddon, Name: "shop.net"})
	wild := e.add(t, a.ID, domains.AddInput{Kind: store.DomainSub, Name: "*", ParentID: shop.ID})
	e.waitServed(t, "shop.net", has("@ A 192.0.2.10", "* A 192.0.2.10", "www CNAME shop.net."))
	if _, ok := e.fake.Zone("deep.example.com"); ok {
		t.Fatal("a domain inside the account's zone got a zone of its own")
	}

	for _, d := range []domains.Domain{blog, deep} {
		if _, err := e.doms.Delete(ctx, client, e.admin, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	e.waitServed(t, "example.com", lacks("blog A 192.0.2.10", "deep A 192.0.2.10", "www.deep CNAME deep.example.com."))
	if _, err := e.doms.Delete(ctx, client, e.admin, wild.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.doms.Delete(ctx, client, e.admin, shop.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := e.fake.Zone("shop.net"); return !ok })

	tr, err := e.accts.Terminate(ctx, client, e.admin, a.ID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_ = tr
	waitFor(t, func() bool { _, ok := e.fake.Zone("example.com"); return !ok })
	waitFor(t, func() bool { zs, _ := e.db.AllZones(ctx); return len(zs) == 0 })
}

func (e *env) mustDomains(t *testing.T, accountID string) []domains.Domain {
	t.Helper()
	ds, err := e.doms.List(ctx, e.admin, accountID)
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

func (e *env) zone(t *testing.T, p *auth.Principal, accountID string) zones.Zone {
	t.Helper()
	zs, err := e.svc.List(ctx, p, accountID, "")
	if err != nil || len(zs) == 0 {
		t.Fatalf("zones: %+v, %v", zs, err)
	}
	z, err := e.svc.Get(ctx, p, zs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func conflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func TestRecordEditor(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	z := e.zone(t, alice, a.ID)
	if z.MailRoutingEffective != store.MailLocal {
		t.Fatalf("template MX points here: routing = %q", z.MailRoutingEffective)
	}

	api, err := e.svc.AddRecord(ctx, client, alice, z.ID, zones.RecordInput{Name: "API", Type: "a", Content: "192.0.2.50"})
	if err != nil || api.Name != "api" || api.TTL != 3600 || api.JobID == "" {
		t.Fatalf("add = %+v, %v", api, err)
	}
	txt, err := e.svc.AddRecord(ctx, client, alice, z.ID, zones.RecordInput{Name: "_x", Type: "TXT", Content: `say "hi"`, TTL: 300})
	if err != nil || txt.Content != `say "hi"` {
		t.Fatalf("TXT = %+v, %v", txt, err)
	}
	e.waitServed(t, "example.com", has(`api A 192.0.2.50`, `_x TXT "say \"hi\""`))

	for name, in := range map[string]zones.RecordInput{
		"CNAME next to an A": {Name: "api", Type: "CNAME", Content: "other.net"},
		"CNAME at the top":   {Name: "@", Type: "CNAME", Content: "other.net"},
		"NS at the top":      {Name: "@", Type: "NS", Content: "ns.other.net"},
	} {
		if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, in); !conflict(err, "record_conflict") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, zones.RecordInput{Name: "api", Type: "A", Content: "192.0.2.50"}); !conflict(err, "record_exists") {
		t.Errorf("duplicate: %v", err)
	}
	for _, in := range []zones.RecordInput{
		{Name: "a b", Type: "A", Content: "192.0.2.1"},
		{Name: "x", Type: "A", Content: "not an ip"},
		{Name: "x", Type: "SOA", Content: "a. b. 1 2 3 4 5"},
		{Name: "x", Type: "A", Content: "192.0.2.1", TTL: 5},
	} {
		if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, in); !errors.Is(err, validate.ErrValidation) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	// Sub-delegation is fine below the top.
	if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, zones.RecordInput{Name: "lab", Type: "NS", Content: "ns.other.net"}); err != nil {
		t.Fatal(err)
	}

	up, err := e.svc.UpdateRecord(ctx, client, alice, api.ID, zones.RecordInput{Name: "api", Type: "CNAME", Content: "example.net"})
	if err != nil || up.Content != "example.net." {
		t.Fatalf("update = %+v, %v", up, err)
	}
	e.waitServed(t, "example.com", has("api CNAME example.net."))
	jobID, err := e.svc.DeleteRecord(ctx, client, alice, api.ID)
	if err != nil || jobID == "" {
		t.Fatal(err)
	}
	e.waitServed(t, "example.com", lacks("api CNAME example.net."))

	// Mail at another provider: the routing follows the MX records.
	var mx zones.Record
	for _, r := range e.zone(t, alice, a.ID).Records {
		if r.Type == "MX" {
			mx = r
		}
	}
	if _, err := e.svc.UpdateRecord(ctx, client, alice, mx.ID, zones.RecordInput{Name: "@", Type: "MX", Content: "1 smtp.google.com"}); err != nil {
		t.Fatal(err)
	}
	if z := e.zone(t, alice, a.ID); z.MailRouting != store.MailAuto || z.MailRoutingEffective != store.MailRemote {
		t.Fatalf("routing = %q/%q", z.MailRouting, z.MailRoutingEffective)
	}
	if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, zones.RecordInput{Name: "@", Type: "MX", Content: "20 mail"}); err != nil {
		t.Fatal(err)
	}
	if z := e.zone(t, alice, a.ID); z.MailRoutingEffective != store.MailBackup {
		t.Fatalf("lower-priority MX here: routing = %q", z.MailRoutingEffective)
	}
	if z, err := e.svc.SetMailRouting(ctx, client, alice, z.ID, store.MailLocal); err != nil || z.MailRoutingEffective != store.MailLocal {
		t.Fatalf("set routing: %+v, %v", z, err)
	}
	if _, err := e.svc.SetMailRouting(ctx, client, alice, z.ID, "elsewhere"); !errors.Is(err, validate.ErrValidation) {
		t.Fatalf("bad routing: %v", err)
	}
}

func TestZoneAccess(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "alice.example")
	b, bob := e.account(t, "bob", "bob.example")
	bz := e.zone(t, bob, b.ID)
	if _, err := e.svc.Get(ctx, alice, bz.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other account's zone: %v", err)
	}
	if zs, _ := e.svc.List(ctx, alice, b.ID, ""); len(zs) != 1 || zs[0].Name != "alice.example" {
		t.Fatalf("a user lists only their own zones: %+v", zs)
	}
	if all, _ := e.svc.List(ctx, e.admin, "", ""); len(all) != 2 {
		t.Fatalf("admin list = %+v", all)
	}
	if _, err := e.svc.GetSettings(ctx, alice); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("settings as a user: %v", err)
	}
	// Without the zone editor in the feature list.
	fl, _ := e.plans.SaveFeatureList(ctx, client, e.admin, "", plans.FeatureListInput{Name: "No DNS", Features: []string{"domains"}})
	pk, _ := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: "No DNS", FeatureListID: fl.ID, Limits: plans.DefaultLimits()})
	if _, err := e.accts.Update(ctx, client, e.admin, a.ID, accounts.UpdateInput{PackageID: pk.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.List(ctx, alice, a.ID, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("zone editor without the feature: %v", err)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	e.account(t, "alice", "example.com")
	e.waitServed(t, "example.com", func(s []string) bool { return len(s) > 0 })
	e.hosts["ns1.host.example"] = []string{"192.0.2.10"}
	e.hosts["ns2.host.example"] = []string{"198.51.100.7"}
	v, err := e.svc.GetSettings(ctx, e.admin)
	if err != nil || len(v.Report) != 2 || !v.Report[0].OK || v.Report[1].OK || v.Report[1].Problem == "" {
		t.Fatalf("report = %+v, %v", v.Report, err)
	}

	bad := map[string]zones.Settings{
		"ipv4":        {IPv4: "2001:db8::1", TTL: 3600},
		"ipv6":        {IPv6: "192.0.2.1", TTL: 3600},
		"ttl":         {TTL: 1},
		"nameservers": {Nameservers: []string{"not a host"}, TTL: 3600},
		"template":    {TTL: 3600, Template: []zones.TemplateRecord{{Name: "@", Type: "CNAME", Content: "other.net"}}},
	}
	for name, s := range bad {
		var ve *validate.Error
		if _, _, err := e.svc.SaveSettings(ctx, client, e.admin, s); !errors.As(err, &ve) || ve.Field != name {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	set := v.Settings
	set.Nameservers = []string{"NS1.New.Example", "ns2.new.example", "ns1.new.example"}
	saved, queued, err := e.svc.SaveSettings(ctx, client, e.admin, set)
	if err != nil || queued != 1 || !slices.Equal(saved.Nameservers, []string{"ns1.new.example", "ns2.new.example"}) {
		t.Fatalf("save = %+v, %d, %v", saved, queued, err)
	}
	waitFor(t, func() bool { z, _ := e.fake.Zone("example.com"); return slices.Equal(z.Nameservers, saved.Nameservers) })

	// A new server address: the records pointing to the old one follow.
	set.IPv4 = "198.51.100.20"
	if _, _, err := e.svc.SaveSettings(ctx, client, e.admin, set); err != nil {
		t.Fatal(err)
	}
	e.waitServed(t, "example.com", has("@ A 198.51.100.20", "mail A 198.51.100.20", "@ AAAA 2001:db8::10"))
	e.waitServed(t, "example.com", lacks("@ A 192.0.2.10"))
	if pt, err := e.svc.Pointing(ctx, ""); err != nil || !slices.Equal(pt.Nameservers, saved.Nameservers) || pt.IPv4 != "198.51.100.20" {
		t.Fatalf("pointing = %+v, %v", pt, err)
	}

	// No name servers set: each zone uses its own ns1 and ns2, and the order form has none to name.
	set.Nameservers = nil
	if _, _, err := e.svc.SaveSettings(ctx, client, e.admin, set); err != nil {
		t.Fatal(err)
	}
	if pt, err := e.svc.Pointing(ctx, ""); err != nil || pt.Nameservers == nil || len(pt.Nameservers) != 0 {
		t.Fatalf("pointing without name servers = %+v, %v", pt, err)
	}
	waitFor(t, func() bool {
		z, _ := e.fake.Zone("example.com")
		return slices.Equal(z.Nameservers, []string{"ns1.example.com", "ns2.example.com"})
	})
}

func TestEnsureDomainsGivesOldDomainsDNS(t *testing.T) {
	e := newEnv(t)
	a, _ := e.account(t, "alice", "example.com")
	primary := e.mustDomains(t, a.ID)[0]
	e.add(t, a.ID, domains.AddInput{Kind: store.DomainSub, Name: "blog", ParentID: primary.ID})
	waitFor(t, func() bool { return slices.Contains(e.served("example.com"), "blog A 192.0.2.10") })
	// As before DNS existed: no zones at all.
	if _, err := e.db.W.ExecContext(ctx, `DELETE FROM dns_zones`); err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.EnsureDomains(ctx)
	if err != nil || n != 2 {
		t.Fatalf("EnsureDomains = %d, %v", n, err)
	}
	if n, _ := e.svc.EnsureDomains(ctx); n != 0 {
		t.Fatalf("second run set up %d domains again", n)
	}
	zs, _ := e.db.AllZones(ctx)
	if len(zs) != 1 {
		t.Fatalf("zones = %+v", zs)
	}
	recs, _ := store.ZoneRecords(ctx, e.db.R, zs[0].ID)
	if !slices.ContainsFunc(recs, func(r store.ZoneRecord) bool { return r.Name == "blog.example.com" && r.Type == "A" }) {
		t.Fatalf("subdomain records missing: %+v", recs)
	}
	var _ agent.Zone // the fake agent's zones are agent.Zone values
}

func (e *env) runJob(t *testing.T, kind string) *jobs.Job {
	t.Helper()
	id, err := e.q.Enqueue(ctx, kind, struct{}{}, jobs.EnqueueOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var j *jobs.Job
	waitFor(t, func() bool {
		j, _ = e.q.Get(ctx, id)
		return j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed
	})
	return j
}

func TestSyncAppliesZonesTheServerLacks(t *testing.T) {
	e := newEnv(t)
	e.account(t, "alice", "example.com")
	waitFor(t, func() bool { zs, _ := e.db.AllZones(ctx); return len(zs) == 1 && zs[0].Serving })
	// As if PowerDNS had not been there when the zone was made.
	if _, err := e.db.W.ExecContext(ctx, `UPDATE dns_zones SET serving = 0`); err != nil {
		t.Fatal(err)
	}
	e.fake.DNSZoneDelete(ctx, &agentv1.DNSZoneDeleteRequest{Zone: "example.com"})
	action := func(a agentv1.ServiceActionKind) {
		if _, err := e.fake.ServiceAction(ctx, &agentv1.ServiceActionRequest{Service: "dns", Action: a}); err != nil {
			t.Fatal(err)
		}
	}

	action(agentv1.ServiceActionKind_SERVICE_ACTION_KIND_STOP)
	if j := e.runJob(t, zones.JobSync); j.Status != jobs.StatusSucceeded || !strings.Contains(string(j.Result), "not running") {
		t.Fatalf("sync with the DNS server stopped: %s %s", j.Status, j.Result)
	}
	if _, ok := e.fake.Zone("example.com"); ok {
		t.Fatal("zone applied while the DNS server is stopped")
	}

	action(agentv1.ServiceActionKind_SERVICE_ACTION_KIND_START)
	if j := e.runJob(t, zones.JobSync); !strings.Contains(string(j.Result), `"queued":1`) {
		t.Fatalf("sync = %s", j.Result)
	}
	waitFor(t, func() bool { _, ok := e.fake.Zone("example.com"); return ok })
	waitFor(t, func() bool { zs, _ := e.db.AllZones(ctx); return zs[0].Serving })
	if j := e.runJob(t, zones.JobSync); !strings.Contains(string(j.Result), `"queued":0`) {
		t.Fatalf("nothing left to sync, got %s", j.Result)
	}
}

func TestZoneFileExportImport(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	z := e.zone(t, alice, a.ID)
	name, text, err := e.svc.Export(ctx, alice, z.ID)
	if err != nil || name != "example.com.zone" || !strings.Contains(text, "$ORIGIN example.com.") || strings.Contains(text, "\tSOA\t") {
		t.Fatalf("export: %q %q %v", name, text, err)
	}
	// What was exported is in the zone already.
	res, err := e.svc.Import(ctx, client, alice, z.ID, text)
	if err != nil || res.Added != 0 || res.Existing == 0 || res.JobID != "" {
		t.Fatalf("re-import: %+v %v", res, err)
	}

	file := `$TTL 600
@ IN SOA ns1.old.example. hostmaster.old.example. 1 2 3 4 5
@ IN MX 5 mail.example.com.
blog IN A 192.0.2.77
shop 300 IN CNAME blog
_dmarc IN TXT "v=DMARC1; p=none; rua=mailto:d@example.com"
@ IN DNSKEY 257 3 13 AAAA
`
	res, err = e.svc.Import(ctx, client, alice, z.ID, file)
	if err != nil || res.Added != 4 || res.JobID == "" || !slices.Equal(res.Unsupported, []string{"DNSKEY"}) {
		t.Fatalf("import: %+v %v", res, err)
	}
	e.waitServed(t, "example.com", has("blog A 192.0.2.77", "shop CNAME blog.example.com.", `_dmarc TXT "v=DMARC1; p=none; rua=mailto:d@example.com"`))
	for _, r := range e.zone(t, alice, a.ID).Records {
		if r.Name == "blog" && r.TTL != 600 {
			t.Errorf("the $TTL was not used: %+v", r)
		}
		if r.Name == "shop" && r.TTL != 300 {
			t.Errorf("own TTL: %+v", r)
		}
	}
	// A second import adds nothing.
	if res, err = e.svc.Import(ctx, client, alice, z.ID, file); err != nil || res.Added != 0 {
		t.Errorf("again: %+v %v", res, err)
	}

	// All or nothing.
	for name, bad := range map[string]string{
		"another zone": "x.other.org. 300 IN A 192.0.2.1\nok 300 IN A 192.0.2.2\n",
		"bad address":  "ok2 300 IN A 192.0.2.2\nbad IN A 999.1.1.1\n",
		"syntax":       "this is not a zone file\n",
		"conflict":     "blog IN CNAME other.net.\n",
		"CNAME at top": "@ IN CNAME other.net.\n",
		"low TTL":      "low 5 IN A 192.0.2.3\n",
	} {
		_, err := e.svc.Import(ctx, client, alice, z.ID, bad)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, r := range e.zone(t, alice, a.ID).Records {
		if r.Name == "ok" || r.Name == "ok2" {
			t.Errorf("a refused file left %s behind", r.Name)
		}
	}
	if _, err := e.svc.Import(ctx, client, alice, z.ID, strings.Repeat("#", zones.MaxZoneFile+1)); !conflict(err, "too_large") {
		t.Errorf("large: %v", err)
	}
	// Someone else's zone.
	_, bob := e.account(t, "bob", "example.org")
	if _, _, err := e.svc.Export(ctx, bob, z.ID); err == nil {
		t.Error("bob exported alice's zone")
	}
	if _, err := e.svc.Import(ctx, client, bob, z.ID, file); err == nil {
		t.Error("bob imported into alice's zone")
	}
}

func TestBulkTTL(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	root := &auth.Principal{Login: &store.Login{ID: "admin", Role: store.RoleAdmin}, Session: &store.Session{}}
	if _, err := e.svc.SetAllTTL(ctx, client, alice, 300); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("a customer: %v", err)
	}
	for _, bad := range []uint32{0, 59, 700000} {
		if _, err := e.svc.SetAllTTL(ctx, client, root, bad); !errors.Is(err, validate.ErrValidation) {
			t.Errorf("%d: %v", bad, err)
		}
	}
	res, err := e.svc.SetAllTTL(ctx, client, root, 300)
	if err != nil || res.Records == 0 || res.Zones != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	for _, r := range e.zone(t, alice, a.ID).Records {
		if r.TTL != 300 {
			t.Errorf("%+v", r)
		}
	}
	if res, _ := e.svc.SetAllTTL(ctx, client, root, 300); res.Records != 0 || res.Zones != 0 {
		t.Errorf("again: %+v", res)
	}
}

func TestBulkMailRouting(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	b, bob := e.account(t, "bob", "example.net")
	root := &auth.Principal{Login: &store.Login{ID: "admin", Role: store.RoleAdmin}, Session: &store.Session{}}
	if _, err := e.svc.SetAllMailRouting(ctx, client, alice, store.MailRemote); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("a customer: %v", err)
	}
	if _, err := e.svc.SetAllMailRouting(ctx, client, root, "elsewhere"); !errors.Is(err, validate.ErrValidation) {
		t.Fatalf("bad routing: %v", err)
	}
	var heard []string
	e.svc.SetMailHook(func(_ context.Context, _ *sql.Tx, _, accountID string) error {
		heard = append(heard, accountID)
		return nil
	})
	res, err := e.svc.SetAllMailRouting(ctx, client, root, store.MailRemote)
	if err != nil || res.Zones != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	for _, c := range []struct {
		id string
		p  *auth.Principal
	}{{a.ID, alice}, {b.ID, bob}} {
		if z := e.zone(t, c.p, c.id); z.MailRouting != store.MailRemote || z.MailRoutingEffective != store.MailRemote {
			t.Errorf("%s: %q/%q", z.Name, z.MailRouting, z.MailRoutingEffective)
		}
	}
	slices.Sort(heard)
	want := []string{a.ID, b.ID}
	slices.Sort(want)
	if !slices.Equal(heard, want) {
		t.Errorf("mail heard %v", heard)
	}
	if res, _ := e.svc.SetAllMailRouting(ctx, client, root, store.MailRemote); res.Zones != 0 {
		t.Errorf("again: %+v", res)
	}
}

func TestResetZone(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice", "example.com")
	_, bob := e.account(t, "bob", "example.net")
	fresh := e.waitServed(t, "example.com", func(s []string) bool { return len(s) > 0 })
	primary := e.mustDomains(t, a.ID)[0]
	e.add(t, a.ID, domains.AddInput{Kind: store.DomainSub, Name: "blog", ParentID: primary.ID})
	z := e.zone(t, alice, a.ID)
	for _, in := range []zones.RecordInput{
		{Name: "api", Type: "A", Content: "192.0.2.77"},
		{Name: "xcp._domainkey", Type: "TXT", Content: "v=DKIM1; k=rsa; p=abc"},
	} {
		if _, err := e.svc.AddRecord(ctx, client, alice, z.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range z.Records {
		if r.Type == "MX" || (r.Type == "A" && r.Name == "blog") {
			if _, err := e.svc.DeleteRecord(ctx, client, alice, r.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.waitServed(t, "example.com", lacks("@ MX 10 mail.example.com.", "blog A 192.0.2.10"))

	if _, err := e.svc.Reset(ctx, client, alice, z.ID, "example.org"); !errors.Is(err, validate.ErrValidation) {
		t.Fatalf("wrong confirmation: %v", err)
	}
	if _, err := e.svc.Reset(ctx, client, bob, z.ID, "example.com"); err == nil {
		t.Fatal("bob reset alice's zone")
	}
	res, err := e.svc.Reset(ctx, client, alice, z.ID, "Example.com ")
	if err != nil || res.Kept != 1 || res.JobID == "" || res.Added != len(fresh)+2 {
		t.Fatalf("%+v %v (a new zone has %d records)", res, err, len(fresh))
	}
	want := append(slices.Clone(fresh), "blog A 192.0.2.10", "blog AAAA 2001:db8::10", `xcp._domainkey TXT "v=DKIM1; k=rsa; p=abc"`)
	slices.Sort(want)
	got := e.waitServed(t, "example.com", has("@ MX 10 mail.example.com.", "blog A 192.0.2.10"))
	if !slices.Equal(got, want) {
		t.Fatalf("after the reset =\n%q\nwant\n%q", got, want)
	}
}

func TestSyncCheck(t *testing.T) {
	e := newEnv(t)
	e.account(t, "alice", "example.com")
	e.account(t, "bob", "example.net")
	root := &auth.Principal{Login: &store.Login{ID: "admin", Role: store.RoleAdmin}, Session: &store.Session{}}
	e.waitServed(t, "example.com", func(s []string) bool { return len(s) > 0 })
	e.waitServed(t, "example.net", func(s []string) bool { return len(s) > 0 })
	if _, err := e.svc.SyncCheck(ctx, &auth.Principal{Login: &store.Login{Role: store.RoleUser}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("a customer: %v", err)
	}
	rep, err := e.svc.SyncCheck(ctx, root)
	if err != nil || rep.Zones != 2 || len(rep.Items) != 0 || rep.Orphans != 0 {
		t.Fatalf("in sync: %+v %v", rep, err)
	}
	if n, err := e.svc.SyncRepair(ctx, client, root); err != nil || n != 0 {
		t.Fatalf("nothing to repair: %d %v", n, err)
	}

	// Behind the panel's back: one zone loses a record, one goes, one appears.
	com, _ := e.fake.Zone("example.com")
	com.Records = slices.Clone(com.Records[1:])
	e.fake.SetZone(com)
	if _, err := e.fake.DNSZoneDelete(ctx, &agentv1.DNSZoneDeleteRequest{Zone: "example.net"}); err != nil {
		t.Fatal(err)
	}
	e.fake.SetZone(agent.Zone{Name: "stray.test", Nameservers: []string{"ns1.stray.test"}, Hostmaster: "hostmaster.stray.test"})
	rep, err = e.svc.SyncCheck(ctx, root)
	if err != nil || len(rep.Items) != 2 || rep.Orphans != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	states := map[string]string{}
	for _, i := range rep.Items {
		states[i.Name] = i.State + " " + i.Account
	}
	if states["example.com"] != "differs alice" || states["example.net"] != "missing bob" {
		t.Fatalf("%v", states)
	}
	if n, err := e.svc.SyncRepair(ctx, client, root); err != nil || n != 2 {
		t.Fatalf("repair: %d %v", n, err)
	}
	waitFor(t, func() bool { rep, err := e.svc.SyncCheck(ctx, root); return err == nil && len(rep.Items) == 0 })
	if _, ok := e.fake.Zone("stray.test"); !ok {
		t.Error("the repair removed a zone of no account")
	}
}

func TestOrphanZones(t *testing.T) {
	e := newEnv(t)
	e.account(t, "alice", "example.com")
	root := &auth.Principal{Login: &store.Login{ID: "admin", Role: store.RoleAdmin}, Session: &store.Session{}}
	e.waitServed(t, "example.com", func(got []string) bool { return len(got) > 0 })
	// A zone someone made in the DNS server by hand.
	if _, err := e.fake.DNSZoneApply(ctx, &agentv1.DNSZoneApplyRequest{Zone: "stray.test", Nameservers: []string{"ns1.stray.test", "ns2.stray.test"}, Hostmaster: "hostmaster.stray.test"}); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.OrphanZones(ctx, root)
	if err != nil || !slices.Equal(got, []string{"stray.test"}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := e.svc.OrphanZones(ctx, &auth.Principal{Login: &store.Login{Role: store.RoleUser}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	if err := e.svc.DeleteOrphanZone(ctx, client, root, "example.com"); !conflict(err, "zone_in_use") {
		t.Errorf("an account's zone: %v", err)
	}
	if err := e.svc.DeleteOrphanZone(ctx, client, root, "nope.test"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown zone: %v", err)
	}
	if err := e.svc.DeleteOrphanZone(ctx, client, root, "not a zone"); !errors.Is(err, validate.ErrValidation) {
		t.Errorf("a bad name: %v", err)
	}
	if err := e.svc.DeleteOrphanZone(ctx, client, root, "stray.test."); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.fake.Zone("stray.test"); ok {
		t.Error("still served")
	}
	if _, ok := e.fake.Zone("example.com"); !ok {
		t.Error("the account's zone went too")
	}
}

func TestDNSCheck(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice", "shop.example")
	_, bob := e.account(t, "bob", "bob.example")
	zs, err := store.AccountZones(ctx, e.db.R, a.ID)
	if err != nil || len(zs) != 1 {
		t.Fatal(zs, err)
	}
	e.hosts["a.gtld.example"] = []string{"192.0.2.53"}
	e.hosts["ns1.host.example"] = []string{"192.0.2.1"}
	e.hosts["ns2.host.example"] = []string{"192.0.2.2"}
	rr := func(s string) dns.RR {
		r, err := dns.NewRR(s)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	e.svc.Exchange = func(_ context.Context, server, name string, qtype uint16, _ bool) (*dns.Msg, error) {
		m := new(dns.Msg)
		q := dns.TypeToString[qtype]
		switch {
		case name == "example" && q == "NS": // the parent zone
			m.Answer = []dns.RR{rr("example. 3600 IN NS a.gtld.example.")}
		case server == "192.0.2.53" && q == "NS": // the delegation, in the authority section
			m.Ns = []dns.RR{rr("shop.example. 3600 IN NS ns1.host.example."), rr("shop.example. 3600 IN NS ns2.host.example.")}
		case name == "shop.example" && q == "A" && server == "192.0.2.2": // a server with an old address
			m.Answer = []dns.RR{rr("shop.example. 60 IN A 198.51.100.99")}
		case name == "shop.example" && q == "A":
			m.Answer = []dns.RR{rr("shop.example. 60 IN A 192.0.2.10")}
		case name == "shop.example" && q == "MX" && server == "8.8.8.8":
			return nil, errors.New("timeout")
		case name == "shop.example" && q == "MX":
			m.Answer = []dns.RR{rr("shop.example. 60 IN MX 10 mail.shop.example.")}
		default:
			m.Rcode = dns.RcodeNameError
		}
		return m, nil
	}
	c, err := e.svc.Check(ctx, user, zs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !c.DelegationOK || !slices.Equal(c.Delegated, []string{"ns1.host.example", "ns2.host.example"}) {
		t.Errorf("delegation: %+v %s", c.Delegated, c.DelegationErr)
	}
	byKey := map[string]zones.RecordCheck{}
	for _, r := range c.Records {
		byKey[r.Name+" "+r.Type] = r
	}
	aRec := byKey["shop.example A"]
	if aRec.OK || len(aRec.Answers) != 4 || !aRec.Answers[0].Match || aRec.Answers[1].Match || aRec.Answers[1].Values[0] != "198.51.100.99" || !aRec.Answers[2].Match {
		t.Errorf("A: %+v", aRec)
	}
	mx := byKey["shop.example MX"]
	if mx.OK || mx.Answers[3].Error == "" || !mx.Answers[0].Match {
		t.Errorf("MX: %+v", mx)
	}
	if _, err := e.svc.Check(ctx, bob, zs[0].ID); err == nil {
		t.Error("bob checked alice's zone")
	}
}

func TestResellerTemplate(t *testing.T) {
	e := newEnv(t)
	if err := store.CreateLogin(ctx, e.db.W, &store.Login{ID: "LR1", Username: "res1", Role: store.RoleReseller, PasswordHash: "x", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetResellerLimits(ctx, e.db.W, store.ResellerLimits{LoginID: "LR1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	res := &auth.Principal{Login: &store.Login{ID: "LR1", Role: store.RoleReseller}, Session: &store.Session{}}
	lists, err := e.plans.ListFeatureLists(ctx, res)
	if err != nil || len(lists) == 0 {
		t.Fatal(lists, err)
	}
	pk, err := e.plans.SavePackage(ctx, client, res, "", plans.PackageInput{Name: "R", FeatureListID: lists[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(user string) accounts.Account {
		a, err := e.accts.Create(ctx, client, res, accounts.CreateInput{Username: user, Domain: user + ".example", PackageID: pk.ID, Password: pw})
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { got, _ := e.accts.Get(ctx, e.admin, a.ID); return got.Status == store.AccountActive })
		return a
	}

	// Without their own template, the server's applies.
	v, err := e.svc.ResellerTemplate(ctx, res)
	if err != nil || v.Custom || len(v.Records) != len(zones.DefaultTemplate()) {
		t.Fatalf("%+v %v", v, err)
	}
	plain := mk("plain")
	e.waitServed(t, "plain.example", has("@ MX 10 mail.plain.example."))

	own := []zones.TemplateRecord{{Name: "@", Type: "A", Content: "{ip4}"}, {Name: "www", Type: "CNAME", Content: "{domain}"}, {Name: "@", Type: "TXT", Content: "v=spf1 -all"}}
	v, err = e.svc.SetResellerTemplate(ctx, client, res, own)
	if err != nil || !v.Custom || len(v.Records) != 3 || len(v.Server) != len(zones.DefaultTemplate()) {
		t.Fatalf("%+v %v", v, err)
	}
	mk("custom")
	got := e.waitServed(t, "custom.example", has("@ TXT \"v=spf1 -all\""))
	if slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, " MX ") }) {
		t.Errorf("the reseller's zone has the server's MX: %q", got)
	}
	// The admin's own customers still start from the server's; zones that exist are not changed.
	mkAdmin, _ := e.account(t, "adminy", "adminy.example")
	_ = mkAdmin
	e.waitServed(t, "adminy.example", has("@ MX 10 mail.adminy.example."))
	if got := e.served("plain.example"); !slices.Contains(got, "@ MX 10 mail.plain.example.") {
		t.Errorf("an existing zone changed: %q", got)
	}

	// Refused.
	var ve *validate.Error
	for name, in := range map[string][]zones.TemplateRecord{
		"an NS record":  {{Name: "@", Type: "NS", Content: "ns.evil.example."}},
		"a SOA record":  {{Name: "@", Type: "SOA", Content: "x"}},
		"a bad record":  {{Name: "@", Type: "A", Content: "not-an-address"}},
		"a bad type":    {{Name: "@", Type: "NOPE", Content: "x"}},
		"too many":      make([]zones.TemplateRecord, zones.MaxTemplateRecords+1),
		"a bad name":    {{Name: "a b", Type: "A", Content: "{ip4}"}},
		"a bad content": {{Name: "@", Type: "MX", Content: "ten mail"}},
	} {
		if _, err := e.svc.SetResellerTemplate(ctx, client, res, in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.SetResellerTemplate(ctx, client, e.admin, own); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("an admin: %v", err)
	}
	if _, err := e.svc.ResellerTemplate(ctx, nil); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}

	// Resetting a zone of theirs uses it; clearing goes back to the server's.
	zs, err := store.AccountZones(ctx, e.db.R, plain.ID)
	if err != nil || len(zs) != 1 {
		t.Fatal(zs, err)
	}
	cl, err := e.db.AccountLogin(ctx, plain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reset(ctx, client, &auth.Principal{Login: cl, Session: &store.Session{}}, zs[0].ID, "plain.example"); err != nil {
		t.Fatal(err)
	}
	reset := e.waitServed(t, "plain.example", has("@ TXT \"v=spf1 -all\""))
	if slices.ContainsFunc(reset, func(l string) bool { return strings.Contains(l, " MX ") }) {
		t.Errorf("a reset zone has the server's MX: %q", reset)
	}
	v, err = e.svc.SetResellerTemplate(ctx, client, res, nil)
	if err != nil || v.Custom || len(v.Records) != len(zones.DefaultTemplate()) {
		t.Fatalf("cleared: %+v %v", v, err)
	}
	mk("again")
	e.waitServed(t, "again.example", has("@ MX 10 mail.again.example."))
}

// A zone that was applied is announced to AfterApply (a provider keeping it as well, ADR-0107): once for
// each apply, with the zone and its account.
func TestAfterApplyHearsOfEveryApply(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var heard []string
	e.svc.AfterApply = func(_ context.Context, zoneID, accountID string) {
		mu.Lock()
		heard = append(heard, zoneID+"@"+accountID)
		mu.Unlock()
	}
	a, p := e.account(t, "hooker", "hooker.example")
	z := e.zone(t, p, a.ID)
	e.waitServed(t, z.Name, func(r []string) bool { return len(r) > 0 })
	deadline := time.Now().Add(60 * time.Second)
	for {
		mu.Lock()
		n := len(heard)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(heard) == 0 || heard[0] != z.ID+"@"+a.ID {
		t.Errorf("AfterApply heard %v, want the zone %s of account %s", heard, z.ID, a.ID)
	}
}

// A node's account has the records of its websites at the node's public address; the zone stays here (ADR-0119).
func TestAccountOnANodeHasTheNodesAddress(t *testing.T) {
	e := newEnv(t)
	n := &store.Node{ID: "n1", Name: "N1", Address: "n1.example:2444", PublicIP: "203.0.113.77"}
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error { return store.InsertNode(ctx, tx, n) }); err != nil {
		t.Fatal(err)
	}
	e.accts.Nodes = nodeOnline{"n1": true}
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: "nodey", Domain: "nodey.example", PackageID: e.pkgID, Password: pw, NodeID: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { got, _ := e.accts.Get(ctx, e.admin, a.ID); return got.Status == store.AccountActive })
	waitFor(t, func() bool { _, ok := e.fake.Zone("nodey.example"); return ok })
	served := strings.Join(e.served("nodey.example"), "\n")
	if !strings.Contains(served, "@ A 203.0.113.77") || !strings.Contains(served, "www CNAME") || strings.Contains(served, "@ A 192.0.2.10") || strings.Contains(served, "@ AAAA") || !strings.Contains(served, "mail A 203.0.113.77") || strings.Contains(served, "mail AAAA") {
		t.Errorf("a node's website records point to the node (no IPv6), and mail stays here:\n%s", served)
	}
	// An account here is as before.
	b, _ := e.account(t, "here", "here.example")
	waitFor(t, func() bool { _, ok := e.fake.Zone("here.example"); return ok })
	if s := strings.Join(e.served("here.example"), "\n"); !strings.Contains(s, "@ A 192.0.2.10") {
		t.Errorf("an account on this server:\n%s", s)
	}
	_ = b
}

type nodeOnline map[string]bool

func (n nodeOnline) Exists(_ context.Context, id string) bool { _, ok := n[id]; return ok }
func (n nodeOnline) Online(_ context.Context, id string) (bool, error) {
	return n[id], nil
}
func (nodeOnline) Full(context.Context, string) (bool, error)   { return false, nil }
func (nodeOnline) Pick(context.Context, string) (string, error) { return "", nil }

// An account that moves to a node (and back) has the records of its websites and its mail follow it (ADR-0120, ADR-0160); the user's own records stay.
func TestAccountMovedRetargetsItsWebsites(t *testing.T) {
	e := newEnv(t)
	n := &store.Node{ID: "n1", Name: "N1", Address: "n1.example:2444", PublicIP: "203.0.113.77"}
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error { return store.InsertNode(ctx, tx, n) }); err != nil {
		t.Fatal(err)
	}
	a, p := e.account(t, "mover", "mover.example")
	z := e.zone(t, p, a.ID)
	e.waitServed(t, z.Name, func(r []string) bool { return len(r) > 0 })
	move := func(from, to string) {
		t.Helper()
		err := e.db.Tx(ctx, func(tx *sql.Tx) error {
			_, err := e.svc.AccountMoved(ctx, tx, "test", a.ID, from, to)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	move("", "n1")
	e.waitServed(t, z.Name, func(r []string) bool {
		s := strings.Join(r, "\n")
		return strings.Contains(s, "@ A 203.0.113.77") && !strings.Contains(s, "@ A 192.0.2.10") && !strings.Contains(s, "@ AAAA")
	})
	if s := strings.Join(e.served(z.Name), "\n"); !strings.Contains(s, "mail A 203.0.113.77") {
		t.Errorf("mail goes with the account (ADR-0160):\n%s", s)
	}
	move("n1", "")
	e.waitServed(t, z.Name, func(r []string) bool {
		s := strings.Join(r, "\n")
		return strings.Contains(s, "@ A 192.0.2.10") && !strings.Contains(s, "203.0.113.77")
	})
}
