package mail_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/mailpolicy"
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

// dns is a fixed public DNS for the deliverability check.
type dns struct {
	txt  map[string][]string
	mx   map[string][]*net.MX
	host map[string][]string
	ptr  map[string][]string
}

func (d dns) LookupTXT(_ context.Context, n string) ([]string, error) { return d.txt[n], nil }
func (d dns) LookupMX(_ context.Context, n string) ([]*net.MX, error) { return d.mx[n], nil }
func (d dns) LookupHost(_ context.Context, n string) ([]string, error) {
	return d.host[n], nil
}
func (d dns) LookupAddr(_ context.Context, a string) ([]string, error) { return d.ptr[a], nil }

type host string

func (h host) Hostname(context.Context) string { return string(h) }

type env struct {
	svc   *mail.Service
	accts *accounts.Service
	zones *zones.Service
	plans *plans.Service
	db    *store.DB
	q     *jobs.Queue
	fake  *agentrpc.Fake
	dns   dns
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
	zs := zones.NewService(db, rec, pl, q, fake, zones.StaticHosts{})
	if err := zs.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	set, err := zs.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.Nameservers, set.IPv4, set.IPv6 = []string{"ns1.host.example", "ns2.host.example"}, "203.0.113.5", ""
	if _, _, err := zs.SaveSettings(ctx, client, admin, set); err != nil {
		t.Fatal(err)
	}
	doms := domains.NewService(db, rec, pl, q, fake, zs, domains.StaticTXT{}, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, doms, zs)
	d := dns{txt: map[string][]string{}, mx: map[string][]*net.MX{}, host: map[string][]string{}, ptr: map[string][]string{}}
	svc := mail.NewService(db, rec, pl, q, fake, zs, box, d, host("mail.host.example"))
	accts.Attach("mail", svc)
	hook := func(ctx context.Context, tx *sql.Tx, by, accountID string) error {
		_, err := svc.EnqueueApply(ctx, tx, by, accountID)
		return err
	}
	doms.SetMailHook(hook)
	zs.SetMailHook(hook)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	for _, r := range []interface{ RegisterJobs(*jobs.Worker) }{accts, doms, zs, svc} {
		r.RegisterJobs(w)
	}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return &env{svc: svc, accts: accts, zones: zs, plans: pl, db: db, q: q, fake: fake, dns: d, admin: admin, pkgID: pkgs[0].ID}
}

func (e *env) account(t *testing.T, user string) (accounts.Account, *auth.Principal) {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: user + ".example", PackageID: e.pkgID, Password: pw})
	if err != nil {
		t.Fatalf("create %s: %v", user, err)
	}
	e.waitJob(t, a.JobID)
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
}

func (e *env) waitJob(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		j, err := e.q.Get(ctx, id)
		if err == nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			if j.Status == jobs.StatusFailed {
				t.Fatalf("job %s (%s) failed: %s", id, j.Kind, j.Error)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
	}
}

func conflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func field(err error, name string) bool {
	var ve *validate.Error
	return errors.As(err, &ve) && ve.Field == name
}

func TestMailLifecycle(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, err := e.svc.Overview(ctx, user, a.ID)
	if err != nil || len(o.Domains) != 1 || o.Domains[0].Routing != store.MailLocal || o.Server != "mail.host.example" {
		t.Fatalf("overview: %+v %v", o, err)
	}
	dom := o.Domains[0].ID

	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "Info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)
	if m.Address != "info@alice.example" || m.QuotaMB != 5*1024 {
		t.Fatalf("mailbox %+v: the package's largest quota by default", m)
	}
	got, ok := e.fake.MailAccount("alice")
	if !ok || len(got.Domains) != 1 || got.Domains[0].DKIMKey == "" || len(got.Domains[0].Mailboxes) != 1 ||
		!strings.HasPrefix(got.Domains[0].Mailboxes[0].PasswordHash, "{ARGON2ID}$argon2id$v=19$m=65536,t=2,p=1$") {
		t.Fatalf("mail in the agent: %+v", got)
	}
	// The DKIM key is published in the domain's zone.
	zs, _ := store.AccountZones(ctx, e.db.R, a.ID)
	recs, _ := store.ZoneRecords(ctx, e.db.R, zs[0].ID)
	if !slices.ContainsFunc(recs, func(r store.ZoneRecord) bool { return r.Name == "xcp._domainkey.alice.example" && r.Type == "TXT" }) {
		t.Fatal("DKIM record not added to the zone")
	}

	if _, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "big", Password: pw, QuotaMB: 99999}); !field(err, "quota_mb") {
		t.Errorf("quota over the package's: %v", err)
	}
	if _, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "info", Password: pw}); !conflict(err, "address_taken") {
		t.Errorf("same address twice: %v", err)
	}
	f, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "sales", To: []string{"Boss@Other.example"}})
	if err != nil || !slices.Equal(f.To, []string{"boss@other.example"}) {
		t.Fatalf("forwarder: %+v %v", f, err)
	}
	if _, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "info", Fail: "gone"}); !conflict(err, "address_taken") {
		t.Errorf("rejecting a mailbox's address: %v", err)
	}
	fail, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "old", Fail: "This address is no longer used"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "old", Password: pw}); !conflict(err, "address_taken") {
		t.Errorf("a mailbox on a rejecting address: %v", err)
	}
	jobID, err := e.svc.SetCatchAll(ctx, client, user, dom, []string{"info@alice.example"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	got, _ = e.fake.MailAccount("alice")
	d := got.Domains[0]
	if len(d.Forwarders) != 2 || !slices.Equal(d.CatchAll, []string{"info@alice.example"}) {
		t.Fatalf("forwarders and default address in the agent: %+v", d)
	}
	if jobID, err = e.svc.DeleteForwarder(ctx, client, user, fail.ID); err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)

	// Switches, then suspension: the mailbox still receives but cannot log in or send.
	if _, err := e.svc.UpdateMailbox(ctx, client, user, m.ID, mail.MailboxUpdate{QuotaMB: 100, Login: true, Receive: true, Send: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.accts.Suspend(ctx, client, e.admin, a.ID, "test"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		got, _ := e.fake.MailAccount("alice")
		b := got.Domains[0].Mailboxes[0]
		return !b.Login && !b.Send && b.Receive && b.QuotaMB == 100
	})
	if _, err := e.accts.Terminate(ctx, client, e.admin, a.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := e.fake.MailAccount("alice"); return !ok })
}

func TestRoutingAndIsolation(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice")
	b, bob := e.account(t, "bob")
	o, _ := e.svc.Overview(ctx, alice, a.ID)
	dom := o.Domains[0].ID
	if _, err := e.svc.Overview(ctx, bob, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob reads alice's mail: %v", err)
	}
	if _, err := e.svc.CreateMailbox(ctx, client, bob, b.ID, mail.MailboxInput{DomainID: dom, Local: "x", Password: pw}); !field(err, "domain_id") {
		t.Errorf("bob adds a mailbox on alice's domain: %v", err)
	}
	// Mail handled elsewhere: the domain leaves this server's mail.
	if _, err := e.svc.CreateMailbox(ctx, client, alice, a.ID, mail.MailboxInput{DomainID: dom, Local: "info", Password: pw}); err != nil {
		t.Fatal(err)
	}
	zs, _ := store.AccountZones(ctx, e.db.R, a.ID)
	if _, err := e.zones.SetMailRouting(ctx, client, alice, zs[0].ID, store.MailRemote); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { got, ok := e.fake.MailAccount("alice"); return ok && len(got.Domains) == 0 })
}

func TestDeliverabilityAndRepair(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	dom := o.Domains[0].ID
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)
	// Public DNS: MX here, SPF without this server, no DKIM, no DMARC, PTR set.
	e.dns.mx["alice.example"] = []*net.MX{{Host: "mail.alice.example.", Pref: 10}}
	e.dns.host["mail.alice.example"] = []string{"203.0.113.5"}
	e.dns.host["alice.example"] = []string{"198.51.100.1"}
	e.dns.txt["alice.example"] = []string{"v=spf1 a ~all", "google-site-verification=x"}
	e.dns.ptr["203.0.113.5"] = []string{"mail.host.example."}
	e.dns.host["mail.host.example"] = []string{"203.0.113.5"}
	res, err := e.svc.Deliverability(ctx, user, dom)
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, c := range res.Checks {
		status[c.Name] = c.Status
	}
	want := map[string]string{"mx": "ok", "spf": "error", "dkim": "error", "dmarc": "warning", "ptr": "ok"}
	for k, v := range want {
		if status[k] != v {
			t.Errorf("%s = %s, want %s (%+v)", k, status[k], v, res.Checks)
		}
	}
	if !res.Repairable {
		t.Error("the zone is here: repairable")
	}
	// What the zone has is what public DNS shows once published.
	zs, _ := store.AccountZones(ctx, e.db.R, a.ID)
	recs, _ := store.ZoneRecords(ctx, e.db.R, zs[0].ID)
	for _, r := range recs {
		if r.Type == "TXT" {
			e.dns.txt[r.Name] = append(e.dns.txt[r.Name], strings.Join(strings.Split(strings.Trim(r.Content, `"`), `" "`), ""))
		}
	}
	e.dns.txt["alice.example"] = []string{"v=spf1 a mx ~all"}
	res, _ = e.svc.Deliverability(ctx, user, dom)
	for _, c := range res.Checks {
		if c.Status != "ok" {
			t.Errorf("after publishing the zone's records, %s = %s: %s", c.Name, c.Status, c.Detail)
		}
	}
	// Repair keeps SPF and DMARC the zone has, so nothing changes.
	changed, err := e.svc.Repair(ctx, client, user, dom)
	if err != nil || changed {
		t.Fatalf("repair of a complete zone: %v %v", changed, err)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	_, user := e.account(t, "alice")
	if _, err := e.svc.Settings(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("user reads mail settings: %v", err)
	}
	set, err := e.svc.Settings(ctx, e.admin)
	if err != nil || set.Hostname != "mail.host.example" || set.MaxMessageMB != 50 || !set.HeloChecks {
		t.Fatalf("defaults: %+v %v", set, err)
	}
	in := mail.SettingsInput{
		Hostname: "mx.host.example", MaxMessageMB: 25, RelayHost: "smtp.relay.example", RelayUser: "u",
		RelayPassword: "secret", RBLs: []string{"zen.spamhaus.org"}, Greylisting: true, PlusAddressing: true,
	}
	got, jobID, err := e.svc.SaveSettings(ctx, client, e.admin, in)
	if err != nil || !got.HasRelayPass {
		t.Fatalf("save: %+v %v", got, err)
	}
	e.waitJob(t, jobID)
	if s := e.fake.MailSettings(); s == nil || s.RelayPassword != "secret" || s.Hostname != "mx.host.example" || !s.Greylisting || !s.PlusAddressing {
		t.Fatalf("agent got %+v", s)
	}
	// The stored password stays when the form leaves it empty.
	in.RelayPassword = ""
	if _, jobID, err = e.svc.SaveSettings(ctx, client, e.admin, in); err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if s := e.fake.MailSettings(); s.RelayPassword != "secret" {
		t.Fatal("relay password lost")
	}
	in.MaxMessageMB = 0
	if _, _, err := e.svc.SaveSettings(ctx, client, e.admin, in); !field(err, "settings") {
		t.Errorf("bad settings: %v", err)
	}

	// ClamAV (ADM-MAIL-06).
	if _, err := e.svc.ClamAV(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("user reads ClamAV: %v", err)
	}
	if av, err := e.svc.ClamAV(ctx, e.admin); err != nil || av.Enabled || !av.Installed || av.Running {
		t.Errorf("off: %+v %v", av, err)
	}
	in.MaxMessageMB, in.Antivirus = 25, true
	if _, jobID, err = e.svc.SaveSettings(ctx, client, e.admin, in); err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if s := e.fake.MailSettings(); !s.Antivirus {
		t.Error("the agent did not get antivirus")
	}
	if av, _ := e.svc.ClamAV(ctx, e.admin); !av.Enabled || !av.Running || av.Version == 0 || av.Updated == nil {
		t.Errorf("on: %+v", av)
	}
}

func TestAutoresponderPipeWebmail(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	dom := o.Domains[0].ID
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)

	jobID, err := e.svc.SetAutoresponder(ctx, client, user, m.ID, mail.Autoresponder{Subject: "Away", Body: "Back soon.", Start: "2026-11-01", End: "2026-11-08"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	got, _ := e.fake.MailAccount("alice")
	if r := got.Domains[0].Mailboxes[0].Reply; r == nil || r.Subject != "Away" || r.Days != 1 || r.End != "2026-11-08" {
		t.Fatalf("autoresponder in the agent: %+v", r)
	}
	o, _ = e.svc.Overview(ctx, user, a.ID)
	if o.Mailboxes[0].Reply == nil || o.Mailboxes[0].Reply.Body != "Back soon." {
		t.Fatalf("overview: %+v", o.Mailboxes[0])
	}
	if _, err := e.svc.SetAutoresponder(ctx, client, user, m.ID, mail.Autoresponder{Subject: "x", Body: "y", Start: "2026-11-08", End: "2026-11-01"}); !field(err, "autoresponder") {
		t.Errorf("end before start: %v", err)
	}
	if jobID, err = e.svc.DeleteAutoresponder(ctx, client, user, m.ID); err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if got, _ := e.fake.MailAccount("alice"); got.Domains[0].Mailboxes[0].Reply != nil {
		t.Fatal("autoresponder not removed")
	}

	f, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "orders", Pipe: "bin/orders.php"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, f.JobID)
	got, _ = e.fake.MailAccount("alice")
	if fw := got.Domains[0].Forwarders; len(fw) != 1 || fw[0].Pipe != "bin/orders.php" {
		t.Fatalf("pipe in the agent: %+v", fw)
	}
	for _, bad := range []mail.ForwarderInput{
		{DomainID: dom, Local: "x", Pipe: "../../etc/passwd"},
		{DomainID: dom, Local: "y", Pipe: "/bin/sh"},
		{DomainID: dom, Local: "z", Pipe: "a.php", To: []string{"a@b.example"}},
	} {
		if _, err := e.svc.CreateForwarder(ctx, client, user, a.ID, bad); !field(err, "pipe") {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "info", Pipe: "x.php"}); !conflict(err, "address_taken") {
		t.Errorf("pipe on a mailbox: %v", err)
	}

	ticket, _, err := e.svc.Webmail(ctx, client, user, m.ID)
	if err != nil || len(ticket) != 64 {
		t.Fatalf("webmail: %q %v", ticket, err)
	}
	if _, err := e.svc.UpdateMailbox(ctx, client, user, m.ID, mail.MailboxUpdate{Login: false, Receive: true, Send: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Webmail(ctx, client, user, m.ID); !conflict(err, "login_off") {
		t.Errorf("webmail with login off: %v", err)
	}
}

func TestMXChangeReappliesMail(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	if _, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: o.Domains[0].ID, Local: "info", Password: pw}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { got, ok := e.fake.MailAccount("alice"); return ok && len(got.Domains) == 1 })
	// Routing is "auto": pointing the MX elsewhere moves the domain's mail away.
	zs, _ := store.AccountZones(ctx, e.db.R, a.ID)
	recs, _ := store.ZoneRecords(ctx, e.db.R, zs[0].ID)
	for _, r := range recs {
		if r.Type == "MX" {
			if _, err := e.zones.DeleteRecord(ctx, client, user, r.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := e.zones.AddRecord(ctx, client, user, zs[0].ID, zones.RecordInput{Name: "@", Type: "MX", Content: "10 mx.elsewhere.example"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { got, ok := e.fake.MailAccount("alice"); return ok && len(got.Domains) == 0 })
}

func TestMailQueueAdminOnly(t *testing.T) {
	e := newEnv(t)
	e.fake.QueueMail("4B1F2C3D4E", "deferred", "a@example.test", "b@remote.test", "connection timed out")
	e.fake.QueueMail("5C2A3B4D5F", "deferred", "c@example.test", "d@remote.test", "host not found")
	_, user := e.account(t, "alice")
	if _, err := e.svc.Queue(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a user reads the queue: %v", err)
	}
	if err := e.svc.QueueAction(ctx, client, user, "delete_all", nil, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a user empties the queue: %v", err)
	}
	list, err := e.svc.Queue(ctx, e.admin)
	if err != nil || len(list) != 2 || list[0].Recipients[0].Reason == "" {
		t.Fatalf("queue = %+v, %v", list, err)
	}
	for _, bad := range []struct {
		action string
		ids    []string
	}{{"delete", nil}, {"delete", []string{"-d"}}, {"flush", []string{"4B1F2C3D4E;x"}}, {"explode", nil}} {
		if err := e.svc.QueueAction(ctx, client, e.admin, bad.action, bad.ids, ""); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := e.svc.QueueAction(ctx, client, e.admin, "delete", []string{"4B1F2C3D4E"}, ""); err != nil {
		t.Fatal(err)
	}
	if ids := e.fake.QueuedIDs(); len(ids) != 1 || ids[0] != "5C2A3B4D5F" {
		t.Errorf("left: %v", ids)
	}
	if err := e.svc.QueueAction(ctx, client, e.admin, "delete_all", nil, ""); err != nil || len(e.fake.QueuedIDs()) != 0 {
		t.Errorf("delete_all: %v %v", err, e.fake.QueuedIDs())
	}
}

func isField(err error, name string) bool {
	var v *validate.Error
	return errors.As(err, &v) && v.Field == name
}

func TestHolds(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	b, bob := e.account(t, "bob")
	oa, _ := e.svc.Overview(ctx, user, a.ID)
	ob, _ := e.svc.Overview(ctx, bob, b.ID)
	da, db := oa.Domains[0].Name, ob.Domains[0].Name
	now := time.Now().UTC()
	var list []store.MailDelivery
	add := func(domain, status, relay string, n int, at time.Time) {
		for range n {
			list = append(list, store.MailDelivery{At: at, Sender: "x@" + domain, Recipient: "y@example.net", Status: status, Relay: relay})
		}
	}
	add(da, store.DeliveryBounced, "none", 25, now.Add(-10*time.Minute))
	add(da, store.DeliverySent, "mx.example.net[192.0.2.1]:25", 10, now.Add(-10*time.Minute))
	add(da, store.DeliverySent, "panel[private/dovecot-lmtp]", 100, now.Add(-10*time.Minute)) // local: not counted
	add(da, store.DeliveryBounced, "none", 500, now.Add(-2*time.Hour))                        // too old
	add(db, store.DeliveryDeferred, "none", 10, now.Add(-time.Minute))                        // fewer than 30
	add(db, store.DeliveryRejected, "", 100, now.Add(-time.Minute))                           // refused on arrival: not sending
	add(db, store.DeliveryDeferred, mailpolicy.FilterService, 100, now.Add(-time.Minute))     // waiting for the sending limit: not failing
	if err := store.AddMailDeliveries(ctx, e.db.W, list); err != nil {
		t.Fatal(err)
	}
	held, err := e.svc.CheckHolds(ctx)
	if err != nil || !slices.Equal(held, []string{"alice"}) {
		t.Fatalf("held %v %v", held, err)
	}
	if again, _ := e.svc.CheckHolds(ctx); len(again) != 0 {
		t.Errorf("held twice: %v", again)
	}
	hs, err := e.svc.Holds(ctx, e.admin)
	if err != nil || len(hs) != 1 || !hs[0].Auto || hs[0].Reason != "25 of 35 recipients in an hour bounced or were deferred" {
		t.Fatalf("%+v %v", hs, err)
	}
	if o, _ := e.svc.Overview(ctx, user, a.ID); o.SendingHeld == "" {
		t.Error("the customer does not see it")
	}
	// xcp-mailpolicy sees the hold.
	d := &mailpolicy.DBDecider{DB: e.db}
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: oa.Domains[0].ID, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)
	if _, limit, err := d.Limit(ctx, "info@"+da); err != nil || limit != mailpolicy.Held {
		t.Fatalf("policy limit %d %v", limit, err)
	}
	// The same for a program of the account (ADR-0269), and which sender domains are another account's.
	for domain, others := range map[string]bool{da: false, "shop." + da: false, db: true, "shop." + db: true, "elsewhere.example": false, "": false} {
		if key, limit, got, err := d.Account(ctx, "alice", domain); err != nil || key != "account:"+a.ID || limit != mailpolicy.Held || got != others {
			t.Errorf("alice as %q: %s %d %v %v", domain, key, limit, got, err)
		}
	}
	if _, _, _, err := d.Account(ctx, "nobody", da); !errors.Is(err, mailpolicy.ErrNoAccount) {
		t.Errorf("a user without an account: %v", err)
	}
	if _, err := e.svc.Holds(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	if err := e.svc.SetHold(ctx, client, user, a.ID, false, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer releases: %v", err)
	}
	if err := e.svc.SetHold(ctx, client, e.admin, a.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if hs, _ := e.svc.Holds(ctx, e.admin); len(hs) != 0 {
		t.Errorf("after release: %+v", hs)
	}
	if err := e.svc.SetHold(ctx, client, e.admin, b.ID, true, "  complaints  "); err != nil {
		t.Fatal(err)
	}
	if hs, _ := e.svc.Holds(ctx, e.admin); len(hs) != 1 || hs[0].Reason != "complaints" || hs[0].Auto {
		t.Errorf("by hand: %+v", hs)
	}
	// Settings: off holds nothing; bad values are refused.
	for _, bad := range []mail.HoldSettings{{Percent: 5, Min: 30}, {Percent: 101, Min: 30}, {Percent: 50, Min: 1}} {
		if _, err := e.svc.SetHoldSettings(ctx, client, e.admin, bad); !errors.Is(err, validate.ErrValidation) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := e.svc.SetHoldSettings(ctx, client, e.admin, mail.HoldSettings{Percent: 0, Min: 30}); err != nil {
		t.Fatal(err)
	}
	if held, _ := e.svc.CheckHolds(ctx); len(held) != 0 {
		t.Errorf("off: %v", held)
	}
}

func TestMailboxUsageAndCleanup(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	_, bob := e.account(t, "bob")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: o.Domains[0].ID, Local: "info", Password: pw, QuotaMB: 100})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)
	u, err := e.svc.Usage(ctx, user, m.ID)
	if err != nil || u.Bytes != 4000 || len(u.Folders) != 2 || u.Folders[0].Name != "INBOX" || u.QuotaMB != 100 {
		t.Fatalf("%+v %v", u, err)
	}
	if _, err := e.svc.Usage(ctx, bob, m.ID); err == nil {
		t.Fatal("bob read alice's mailbox")
	}
	for _, c := range []struct {
		folder string
		days   int
		field  string
	}{{"INBOX", 0, "days"}, {"INBOX", 4000, "days"}, {"*", 30, "folder"}, {"", 30, "folder"}} {
		if _, err := e.svc.Cleanup(ctx, client, user, m.ID, c.folder, c.days); !isField(err, c.field) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if _, err := e.svc.Cleanup(ctx, client, bob, m.ID, "INBOX", 30); err == nil {
		t.Fatal("bob cleaned alice's mailbox")
	}
	jobID, err := e.svc.Cleanup(ctx, client, user, m.ID, "INBOX", 30)
	if err != nil {
		t.Fatal(err)
	}
	var res map[string]any
	e.waitJob(t, jobID)
	j, _ := e.q.Get(ctx, jobID)
	if err := json.Unmarshal(j.Result, &res); err != nil || res["removed"] != float64(2) || res["bytes"] != float64(2000) {
		t.Fatalf("%v %v", res, err)
	}
}

func TestSendLimitShown(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, err := e.svc.Overview(ctx, user, a.ID)
	if err != nil || o.MaxMailPerHour == nil || *o.MaxMailPerHour != 200 || o.SendHeld != 0 {
		t.Fatalf("%+v %v", o.MaxMailPerHour, err)
	}
	name := o.Domains[0].Name
	now := time.Now().UTC()
	held := "450 4.7.1 The " + mailpolicy.LimitText + " of 200 recipients of this account is reached: try again later"
	if err := store.AddMailDeliveries(ctx, e.db.W, []store.MailDelivery{
		{At: now.Add(-10 * time.Minute), Sender: "info@" + name, Recipient: "x@example.net", Status: store.DeliveryRejected, Detail: held},
		{At: now.Add(-2 * time.Hour), Sender: "info@" + name, Recipient: "y@example.net", Status: store.DeliveryRejected, Detail: held},
		{At: now.Add(-5 * time.Minute), Sender: "info@" + name, Recipient: "z@example.net", Status: store.DeliveryRejected, Detail: "554 blocked"},
		{At: now.Add(-5 * time.Minute), Sender: "x@other.example", Recipient: "info@" + name, Status: store.DeliveryRejected, Detail: held},
	}); err != nil {
		t.Fatal(err)
	}
	if o, _ := e.svc.Overview(ctx, user, a.ID); o.SendHeld != 1 {
		t.Fatalf("held = %d", o.SendHeld)
	}
}

func TestDomainForward(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	_, bob := e.account(t, "bob")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	dom, name := o.Domains[0].ID, o.Domains[0].Name
	if _, err := e.svc.SetDomainForward(ctx, client, user, dom, "not a domain"); !errors.Is(err, validate.ErrValidation) {
		t.Fatalf("a bad domain: %v", err)
	}
	if _, err := e.svc.SetDomainForward(ctx, client, user, dom, name); !errors.Is(err, validate.ErrValidation) {
		t.Fatalf("itself: %v", err)
	}
	if _, err := e.svc.SetDomainForward(ctx, client, bob, dom, "other.example"); err == nil {
		t.Fatal("bob set alice's domain forwarder")
	}
	jobID, err := e.svc.SetDomainForward(ctx, client, user, dom, " @Other.Example ")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if o, _ := e.svc.Overview(ctx, user, a.ID); o.Domains[0].ForwardTo != "other.example" {
		t.Fatalf("overview: %+v", o.Domains[0])
	}
	req, err := e.svc.AccountRequest(ctx, mustAccount(t, e, a.ID))
	if err != nil || req.GetDomains()[0].GetForwardTo() != "other.example" {
		t.Fatalf("the agent gets %+v, %v", req.GetDomains(), err)
	}
	// Only one of the two can take unknown addresses.
	if _, err := e.svc.SetCatchAll(ctx, client, user, dom, []string{"info@" + name}); !conflictCode(err, "has_domain_forward") {
		t.Fatalf("a default address beside it: %v", err)
	}
	jobID, err = e.svc.SetDomainForward(ctx, client, user, dom, "")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if _, err := e.svc.SetCatchAll(ctx, client, user, dom, []string{"someone@example.org"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetDomainForward(ctx, client, user, dom, "other.example"); !conflictCode(err, "has_catch_all") {
		t.Fatalf("beside a default address: %v", err)
	}
}

func conflictCode(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func mustAccount(t *testing.T, e *env, id string) *store.Account {
	t.Helper()
	a, err := e.db.AccountByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDeliveries(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice")
	b, bob := e.account(t, "bob")
	oa, _ := e.svc.Overview(ctx, alice, a.ID)
	ob, _ := e.svc.Overview(ctx, bob, b.ID)
	da, db := oa.Domains[0].Name, ob.Domains[0].Name
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.AddMailDeliveries(ctx, e.db.W, []store.MailDelivery{
		{At: now.Add(-3 * time.Minute), QueueID: "A1", Sender: "x@example.org", Recipient: "info@" + da, Status: store.DeliverySent, Detail: "250 Saved", Size: 500},
		{At: now.Add(-2 * time.Minute), QueueID: "B2", Sender: "Info@" + strings.ToUpper(da), Recipient: "y@example.net", Status: store.DeliveryBounced, Detail: "550 no such user"},
		{At: now.Add(-1 * time.Minute), QueueID: "C3", Sender: "x@example.org", Recipient: "z@example.net", OrigTo: "fwd@" + db, Status: store.DeliverySent},
		{At: now, QueueID: "", Sender: "spam@bad.example", Recipient: "sales@" + db, Status: store.DeliveryRejected, Detail: "554 blocked"},
	}); err != nil {
		t.Fatal(err)
	}
	ids := func(l []mail.Delivery, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range l {
			out = append(out, d.QueueID+":"+d.Status)
		}
		return strings.Join(out, " ")
	}
	if got := ids(e.svc.Deliveries(ctx, alice, a.ID, "", "")); got != "B2:bounced A1:sent" {
		t.Errorf("alice sees %q", got)
	}
	if got := ids(e.svc.Deliveries(ctx, bob, b.ID, "", "")); got != ":rejected C3:sent" {
		t.Errorf("bob sees %q", got)
	}
	if got := ids(e.svc.Deliveries(ctx, alice, a.ID, "EXAMPLE.net", "")); got != "B2:bounced" {
		t.Errorf("search: %q", got)
	}
	if got := ids(e.svc.Deliveries(ctx, alice, a.ID, "", store.DeliverySent)); got != "A1:sent" {
		t.Errorf("status: %q", got)
	}
	if got := ids(e.svc.Deliveries(ctx, alice, a.ID, "c3", "")); got != "" {
		t.Errorf("another account's queue ID: %q", got)
	}
	if got := ids(e.svc.AllDeliveries(ctx, e.admin, "", "")); got != ":rejected C3:sent B2:bounced A1:sent" {
		t.Errorf("the admin sees %q", got)
	}
	if _, err := e.svc.Deliveries(ctx, alice, b.ID, "", ""); err == nil {
		t.Error("alice read bob's deliveries")
	}
	if _, err := e.svc.AllDeliveries(ctx, alice, "", ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer, the whole server: %v", err)
	}
	if _, err := e.svc.Deliveries(ctx, alice, a.ID, "", "lost"); !errors.Is(err, validate.ErrValidation) {
		t.Errorf("a bad status: %v", err)
	}
	if err := store.PruneMailDeliveries(ctx, e.db.W, now.Add(-90*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := ids(e.svc.AllDeliveries(ctx, e.admin, "", "")); got != ":rejected C3:sent" {
		t.Errorf("after pruning: %q", got)
	}
}

func TestDeliverabilityAll(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: o.Domains[0].ID, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)
	if _, err := e.svc.DeliverabilityAll(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	// Nothing in public DNS yet: every check of the domain fails.
	rep, err := e.svc.DeliverabilityAll(ctx, e.admin)
	if err != nil || len(rep.Items) != 1 || rep.OK != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	it := rep.Items[0]
	if it.Domain != o.Domains[0].Name || it.Account != "alice" || it.Status != mail.CheckError || !it.Repairable ||
		!slices.Contains(it.Problems, "mx") || slices.Contains(it.Problems, "ptr") || rep.PTR.Name != "ptr" {
		t.Fatalf("%+v ptr %+v", it, rep.PTR)
	}
	// One domain's own check agrees with its line.
	one, err := e.svc.Deliverability(ctx, e.admin, it.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, c := range one.Checks {
		if c.Name != "ptr" && c.Status != mail.CheckOK {
			want = append(want, c.Name)
		}
	}
	if !slices.Equal(it.Problems, want) {
		t.Errorf("problems %v, the domain's check says %v", it.Problems, want)
	}
}

func TestRepairAll(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: o.Domains[0].ID, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)
	if _, err := e.svc.RepairAll(ctx, client, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	res, err := e.svc.RepairAll(ctx, client, e.admin)
	if err != nil || res.Domains != 1 || len(res.Failed) != 0 || len(res.NoZone) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if res, err = e.svc.RepairAll(ctx, client, e.admin); err != nil || res.Changed != 0 {
		t.Errorf("again: %+v %v", res, err)
	}
}

func TestMailClientSetup(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	_, bob := e.account(t, "bob")
	o, _ := e.svc.Overview(ctx, user, a.ID)
	domain := o.Domains[0].Name
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: o.Domains[0].ID, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	h := e.svc.AutoconfigHandler()

	// Thunderbird: by ?emailaddress= or by the site's host name.
	for _, req := range []*http.Request{
		httptest.NewRequest("GET", "/autoconfig?emailaddress=info%40"+domain, nil),
		func() *http.Request {
			r := httptest.NewRequest("GET", "/autoconfig", nil)
			r.Header.Set("X-Forwarded-Host", "autoconfig."+domain+":443")
			return r
		}(),
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, "<domain>"+domain+"</domain>") || !strings.Contains(body, "<port>993</port>") ||
			!strings.Contains(body, "<username>%EMAILADDRESS%</username>") || !strings.Contains(body, "<hostname>"+o.Server+"</hostname>") {
			t.Errorf("thunderbird %s: %d %s", req.URL, w.Code, body)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/autoconfig?emailaddress=x%40elsewhere.example", nil))
	if w.Code != 404 {
		t.Errorf("a domain of another server: %d", w.Code)
	}

	// Outlook.
	post := func(email string) *httptest.ResponseRecorder {
		body := `<?xml version="1.0"?><Autodiscover xmlns="http://schemas.microsoft.com/exchange/autodiscover/outlook/requestschema/2006"><Request><EMailAddress>` + email + `</EMailAddress><AcceptableResponseSchema>http://schemas.microsoft.com/exchange/autodiscover/outlook/responseschema/2006a</AcceptableResponseSchema></Request></Autodiscover>`
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/autodiscover", strings.NewReader(body)))
		return w
	}
	if w := post("info@" + domain); w.Code != 200 || !strings.Contains(w.Body.String(), "<LoginName>info@"+domain+"</LoginName>") || !strings.Contains(w.Body.String(), "<Type>SMTP</Type>") {
		t.Errorf("outlook: %d %s", w.Code, w.Body.String())
	}
	for _, bad := range []string{"x@elsewhere.example", "not an address", "<a>@" + domain} {
		if w := post(bad); w.Code != 404 {
			t.Errorf("outlook %q: %d", bad, w.Code)
		}
	}

	// Apple profile: the mailbox's owner only, no password in it.
	name, data, err := e.svc.MobileConfig(ctx, user, m.ID)
	if err != nil || name != "info_at_"+domain+".mobileconfig" || !strings.Contains(string(data), "<string>info@"+domain+"</string>") || strings.Contains(string(data), "Password</key><string>") {
		t.Errorf("profile: %s %v\n%s", name, err, data)
	}
	if _, _, err := e.svc.MobileConfig(ctx, bob, m.ID); err == nil {
		t.Error("bob got alice's profile")
	}
}

func TestMailStatistics(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice")
	b, _ := e.account(t, "bob")
	oa, _ := e.svc.Overview(ctx, alice, a.ID)
	ob, _ := e.svc.Overview(ctx, e.admin, b.ID)
	da, db := oa.Domains[0].Name, ob.Domains[0].Name
	now := time.Now().UTC()
	lmtp, out := "panel[private/dovecot-lmtp]", "mx.example.net[192.0.2.1]:25"
	var list []store.MailDelivery
	add := func(n int, sender, rcpt, status, relay string, at time.Time) {
		for range n {
			list = append(list, store.MailDelivery{At: at, Sender: sender, Recipient: rcpt, Status: status, Relay: relay})
		}
	}
	recent := now.Add(-time.Hour)
	add(30, "info@"+da, "x@example.net", store.DeliverySent, out, recent)                       // alice sends 30 out
	add(5, "sales@"+da, "y@example.net", store.DeliverySent, out, recent)                       // 5 more from another address
	add(4, "info@"+da, "z@example.net", store.DeliveryBounced, "none", recent)                  // 4 bounce
	add(2, "info@"+da, "z@example.net", store.DeliveryExpired, "none", recent)                  // 2 expire: counted as bounced
	add(3, "info@"+da, "w@example.net", store.DeliveryDeferred, "none", recent)                 // 3 wait
	add(20, "friend@example.org", "info@"+da, store.DeliverySent, lmtp, recent)                 // alice receives 20
	add(7, "friend@example.org", "info@"+db, store.DeliverySent, lmtp, recent)                  // bob receives 7
	add(9, "spam@example.org", "info@"+da, store.DeliveryRejected, "", recent)                  // 9 refused on the way to alice
	add(2, "bob@"+db, "q@example.net", store.DeliveryRejected, "", recent)                      // 2 refused on the way out of bob
	add(6, "stranger@example.org", "nobody@elsewhere.example", store.DeliverySent, out, recent) // not a domain of the panel
	add(100, "info@"+da, "x@example.net", store.DeliverySent, out, now.Add(-10*24*time.Hour))   // 10 days ago
	if err := store.AddMailDeliveries(ctx, e.db.W, list); err != nil {
		t.Fatal(err)
	}

	st, err := e.svc.Statistics(ctx, e.admin, 7)
	if err != nil || st.Days != 7 {
		t.Fatalf("%+v %v", st, err)
	}
	by := map[string]mail.DomainStats{}
	for _, d := range st.Domains {
		by[d.Domain] = d
	}
	want := mail.Counts{Sent: 35, Received: 20, Rejected: 9, Bounced: 6, Deferred: 3}
	if got := by[da]; got.Counts != want || got.Account != "alice" || got.AccountID != a.ID {
		t.Errorf("alice's domain: %+v", got)
	}
	if got := by[db]; got.Counts != (mail.Counts{Received: 7, Rejected: 2}) || got.Account != "bob" {
		t.Errorf("bob's domain: %+v", got)
	}
	if len(st.Domains) != 2 || st.Domains[0].Domain != da {
		t.Errorf("busiest first: %+v", st.Domains)
	}
	if len(st.Accounts) != 2 || st.Accounts[0].Account != "alice" || st.Accounts[0].Counts != want {
		t.Errorf("accounts: %+v", st.Accounts)
	}
	if st.Totals != (mail.Counts{Sent: 35, Received: 27, Rejected: 11, Bounced: 6, Deferred: 3}) {
		t.Errorf("totals: %+v", st.Totals)
	}
	if len(st.Senders) != 3 || st.Senders[2].Address != "bob@"+db || st.Senders[2].Rejected != 2 || st.Senders[0].Address != "info@"+da || st.Senders[0].Sent != 30 || st.Senders[0].Bounced != 6 || st.Senders[0].Deferred != 3 ||
		st.Senders[0].Account != "alice" || st.Senders[1].Address != "sales@"+da {
		t.Errorf("top senders (local domains only, strangers left out): %+v", st.Senders)
	}
	// A longer period includes the older mail.
	if long, err := e.svc.Statistics(ctx, e.admin, 14); err != nil || long.Totals.Sent != 135 {
		t.Errorf("14 days: %+v %v", long.Totals, err)
	}
	// Bounds, and only admins.
	var ve *validate.Error
	for _, d := range []int{-1, 15} {
		if _, err := e.svc.Statistics(ctx, e.admin, d); !errors.As(err, &ve) {
			t.Errorf("%d days: %v", d, err)
		}
	}
	if st, err := e.svc.Statistics(ctx, e.admin, 0); err != nil || st.Days != 7 {
		t.Errorf("the default: %+v %v", st.Days, err)
	}
	if _, err := e.svc.Statistics(ctx, alice, 7); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
}

func TestMailTrace(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice")
	o, _ := e.svc.Overview(ctx, alice, a.ID)
	dom, name := o.Domains[0].ID, o.Domains[0].Name
	mk := func(local string) {
		m, err := e.svc.CreateMailbox(ctx, client, alice, a.ID, mail.MailboxInput{DomainID: dom, Local: local, Password: pw})
		if err != nil {
			t.Fatal(err)
		}
		e.waitJob(t, m.JobID)
	}
	fw := func(local string, to []string, fail string) {
		f, err := e.svc.CreateForwarder(ctx, client, alice, a.ID, mail.ForwarderInput{DomainID: dom, Local: local, To: to, Fail: fail})
		if err != nil {
			t.Fatal(err)
		}
		e.waitJob(t, f.JobID)
	}
	mk("info")
	fw("sales", []string{"info@" + name, "partner@elsewhere.example"}, "")
	fw("old", nil, "This address is no longer used")
	fw("ping", []string{"pong@" + name}, "")
	fw("pong", []string{"ping@" + name}, "")
	trace := func(addr string) mail.TraceResult {
		r, err := e.svc.Trace(ctx, e.admin, addr)
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		return r
	}
	kinds := func(r mail.TraceResult, kind, status string) bool {
		for _, s := range r.Steps {
			if s.Kind == kind && (status == "" || s.Status == status) {
				return true
			}
		}
		return false
	}

	if r := trace("INFO@" + strings.ToUpper(name)); r.Outcome != mail.OutcomeDelivered || r.Address != "info@"+name || !kinds(r, "mailbox", "ok") || !kinds(r, "dns", "") {
		t.Errorf("a mailbox: %+v", r)
	}
	if r := trace("sales@" + name); r.Outcome != mail.OutcomeForwarded || !kinds(r, "forwarder", "ok") || !kinds(r, "mailbox", "ok") || !kinds(r, "domain", "info") {
		t.Errorf("a forwarder to a mailbox and another server: %+v", r)
	}
	if r := trace("old@" + name); r.Outcome != mail.OutcomeRejected || !kinds(r, "forwarder", "error") {
		t.Errorf("a refusing forwarder: %+v", r)
	}
	if r := trace("nobody@" + name); r.Outcome != mail.OutcomeRejected || !kinds(r, "result", "error") {
		t.Errorf("an unknown address: %+v", r)
	}
	if r := trace("ping@" + name); r.Outcome != mail.OutcomeRejected || !kinds(r, "result", "error") {
		t.Errorf("a loop: %+v", r)
	}
	if r := trace("someone@not-ours.example"); r.Outcome != mail.OutcomeExternal || !kinds(r, "domain", "info") {
		t.Errorf("another domain: %+v", r)
	}
	// With a default address, unknown names go there.
	j, err := e.svc.SetCatchAll(ctx, client, alice, dom, []string{"info@" + name})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, j)
	if r := trace("whoever@" + name); r.Outcome != mail.OutcomeForwarded || !kinds(r, "catch_all", "") || !kinds(r, "mailbox", "ok") {
		t.Errorf("the default address: %+v", r)
	}
	// What happened to mail for it lately.
	if err := store.AddMailDeliveries(ctx, e.db.W, []store.MailDelivery{{At: time.Now().UTC(), Sender: "x@example.org", Recipient: "info@" + name, Status: store.DeliverySent, Relay: "panel[private/dovecot-lmtp]"}}); err != nil {
		t.Fatal(err)
	}
	if r := trace("info@" + name); len(r.Recent) != 1 || r.Recent[0].Status != store.DeliverySent {
		t.Errorf("recent: %+v", r.Recent)
	}
	// Bad input and access.
	var ve *validate.Error
	for _, in := range []string{"", "nobody", "@x.example", "a@", "a b@x.example", "a@bad_domain"} {
		if _, err := e.svc.Trace(ctx, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, err := e.svc.Trace(ctx, alice, "info@"+name); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
}

func TestRepairPermissions(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "alice")
	b, _ := e.account(t, "bob")
	repairs := func() []string {
		var out []string
		for _, c := range e.fake.Calls() {
			if strings.HasPrefix(c, "MailRepairPermissions ") {
				out = append(out, c)
			}
		}
		return out
	}
	job := func(id string) mail.RepairResult {
		e.waitJob(t, id)
		j, err := e.q.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var r mail.RepairResult
		if err := json.Unmarshal(j.Result, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	id, err := e.svc.RepairPermissions(ctx, client, e.admin, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := job(id); r.Accounts != 1 || r.Checked != 10 || r.Fixed != 2 || r.Skipped != 1 || r.Failed != 0 {
		t.Errorf("one account: %+v", r)
	}
	if got := repairs(); len(got) != 1 || got[0] != "MailRepairPermissions alice" {
		t.Errorf("calls: %v", got)
	}
	id, err = e.svc.RepairPermissions(ctx, client, e.admin, "")
	if err != nil {
		t.Fatal(err)
	}
	if r := job(id); r.Accounts != 2 || r.Fixed != 4 {
		t.Errorf("every account: %+v", r)
	}
	_ = b
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'mail.repair_permissions'`).Scan(&n); err != nil || n != 2 {
		t.Errorf("audited: %d %v", n, err)
	}
	if _, err := e.svc.RepairPermissions(ctx, client, e.admin, "no-such-account"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown account: %v", err)
	}
	if _, err := e.svc.RepairPermissions(ctx, client, alice, a.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
}

// Mail of an account on a node (ADR-0160): its MX points to the node, so the mail is the node's; mail apps and webmail are told the node's host
// name; the sending limit and a hold go with the mail, since the node has no database to read them from; the settings reach the node as itself.
func TestMailOnANode(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "nodemail")
	n := &store.Node{ID: "N1", Name: "node1", Address: "10.0.0.2:2444", PublicIP: "203.0.113.70", Hostname: "mx1.example.net"}
	if err := store.InsertNode(ctx, e.db.W, n); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE nodes SET status = 'online', hostname = ? WHERE id = ?`, n.Hostname, n.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAccountNode(ctx, tx, a.ID, "N1"); err != nil {
			return err
		}
		_, err := e.zones.AccountMoved(ctx, tx, "test", a.ID, "", "N1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	d, err := e.db.DomainByName(ctx, "nodemail.example")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.zones.MailRouting(ctx, *d); err != nil || r != store.MailLocal {
		t.Fatalf("the MX points to the node, so the mail is ours: %q %v", r, err)
	}
	ov, err := e.svc.Overview(ctx, user, a.ID)
	if err != nil || ov.Server != "mx1.example.net" {
		t.Fatalf("mail apps are told the node: %+v %v", ov, err)
	}
	req, err := e.svc.AccountRequest(ctx, mustAccount(t, e, a.ID))
	if err != nil || req.GetMailPerHour() != 200 || req.GetMailHeld() || len(req.GetDomains()) != 1 {
		t.Fatalf("the request carries the package's limit: %v %v", req, err)
	}
	if err := e.svc.SetHold(ctx, client, e.admin, a.ID, true, "spam"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { m, ok := e.fake.MailAccount("nodemail"); return ok && m.MailHeld && m.MailPerHour == 200 })
	id, err := e.svc.EnqueueSettings(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, id)
	if !slices.Contains(e.fake.Calls(), "MailSettingsApply mx1.example.net") {
		t.Fatalf("the node gets the settings under its own name: %v", e.fake.Calls())
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("timed out")
}

// The queue page shows each node's queue too, marked with the node; an action goes to the node it names (ADR-0162).
func TestMailQueueOfNodes(t *testing.T) {
	e := newEnv(t)
	e.fake.QueueMail("4B1F2C3D4E", "deferred", "a@example.test", "b@remote.test", "connection timed out")
	if err := store.InsertNode(ctx, e.db.W, &store.Node{ID: "N1", Name: "node1", Address: "10.0.0.2:2444"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE nodes SET status = 'online' WHERE id = 'N1'`); err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.Queue(ctx, e.admin)
	if err != nil || len(list) != 2 || list[0].Node != "" || list[1].Node != "N1" || list[1].NodeName != "node1" {
		t.Fatalf("this server's queue and the node's (the fake has one): %+v %v", list, err)
	}
	if err := e.svc.QueueAction(ctx, client, e.admin, "delete_all", nil, "nope"); err == nil {
		t.Fatal("an unknown node was accepted")
	}
	if err := e.svc.QueueAction(ctx, client, e.admin, "delete", []string{"4B1F2C3D4E"}, "N1"); err != nil {
		t.Fatal(err)
	}
}
