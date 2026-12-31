package sshkeys_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/sshkeys"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
	pw     = "a long enough test password"
)

type env struct {
	svc   *sshkeys.Service
	accts *accounts.Service
	plans *plans.Service
	db    *store.DB
	q     *jobs.Queue
	fake  *agentrpc.Fake
	admin *auth.Principal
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
	fake := agentrpc.NewFake()
	q := jobs.NewQueue(db)
	zs := zones.NewService(db, rec, pl, q, fake, zones.StaticHosts{})
	dom := domains.NewService(db, rec, pl, q, fake, zs, domains.StaticTXT{}, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, dom, zs)
	svc := sshkeys.NewService(db, rec, pl, q, fake, func(context.Context) string { return "panel.example" })
	accts.Attach("ssh", svc)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	accts.RegisterJobs(w)
	dom.RegisterJobs(w)
	zs.RegisterJobs(w)
	svc.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return &env{svc: svc, accts: accts, plans: pl, db: db, q: q, fake: fake, admin: admin}
}

// pkg makes a package with SSH and the given shell.
func (e *env) pkg(t *testing.T, shell string) string {
	t.Helper()
	fl, err := e.plans.SaveFeatureList(ctx, client, e.admin, "", plans.FeatureListInput{Name: "SSH " + shell, Features: []string{"domains", sshkeys.FeatureSSH}})
	if err != nil {
		t.Fatal(err)
	}
	lim := plans.DefaultLimits()
	lim.Shell = shell
	pk, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: "SSH " + shell, FeatureListID: fl.ID, Limits: lim})
	if err != nil {
		t.Fatal(err)
	}
	return pk.ID
}

func (e *env) account(t *testing.T, user, pkgID string) (accounts.Account, *auth.Principal) {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: user + ".example", PackageID: pkgID, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, func() bool { got, _ := e.accts.Get(ctx, e.admin, a.ID); return got.Status == store.AccountActive })
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
}

func (e *env) waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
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

func pubKey(t *testing.T, comment string) string {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sp, _ := ssh.NewPublicKey(pub)
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + comment
}

func field(err error, name string) bool {
	var v *validate.Error
	return errors.As(err, &v) && v.Field == name
}

func conflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func TestKeys(t *testing.T) {
	e := newEnv(t)
	full := e.pkg(t, plans.ShellFull)
	a, alice := e.account(t, "alice", full)
	_, bob := e.account(t, "bob", full)
	o, err := e.svc.Overview(ctx, alice, a.ID)
	if err != nil || len(o.Keys) != 0 || o.Shell != plans.ShellFull || o.Host != "panel.example" || o.Username != "alice" || o.Port != 22 {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := e.svc.Add(ctx, client, alice, a.ID, "laptop", "not a key"); !field(err, "public_key") {
		t.Fatalf("a bad key: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, alice, a.ID, "", pubKey(t, "x")); !field(err, "name") {
		t.Fatalf("no name: %v", err)
	}
	if _, err := e.svc.Add(ctx, client, bob, a.ID, "x", pubKey(t, "x")); err == nil {
		t.Fatal("bob added a key to alice")
	}
	line := pubKey(t, "me@laptop")
	k, err := e.svc.Add(ctx, client, alice, a.ID, "laptop", line)
	if err != nil || k.Type != "ssh-ed25519" || !strings.HasPrefix(k.Fingerprint, "SHA256:") {
		t.Fatalf("%+v %v", k, err)
	}
	e.waitJob(t, k.JobID)
	if got := e.fake.SSHKeys("alice"); len(got) != 1 || got[0] != line {
		t.Fatalf("the agent wrote %q", got)
	}
	if _, err := e.svc.Add(ctx, client, alice, a.ID, "again", line); !conflict(err, "key_exists") {
		t.Errorf("the same key twice: %v", err)
	}
	g, err := e.svc.Generate(ctx, client, alice, a.ID, "deploy", "secret passphrase")
	if err != nil || !strings.Contains(g.PrivateKey, "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("%+v %v", g.Key, err)
	}
	e.waitJob(t, g.JobID)
	if _, err := ssh.ParseRawPrivateKey([]byte(g.PrivateKey)); err == nil {
		t.Error("the private key is not encrypted")
	}
	signer, err := ssh.ParsePrivateKeyWithPassphrase([]byte(g.PrivateKey), []byte("secret passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	if got := e.fake.SSHKeys("alice"); len(got) != 2 || !strings.HasPrefix(got[1], strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))) {
		t.Fatalf("the generated key: %q", got)
	}
	if _, err := e.svc.Generate(ctx, client, alice, a.ID, "x", "short"); !field(err, "passphrase") {
		t.Errorf("a short passphrase: %v", err)
	}

	// Suspended: no keys on the server.
	if _, err := e.accts.Suspend(ctx, client, e.admin, a.ID, "test"); err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, func() bool { return len(e.fake.SSHKeys("alice")) == 0 })
	if _, err := e.accts.Unsuspend(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, func() bool { return len(e.fake.SSHKeys("alice")) == 2 })

	jobID, err := e.svc.Delete(ctx, client, alice, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, jobID)
	if got := e.fake.SSHKeys("alice"); len(got) != 1 {
		t.Fatalf("after delete: %q", got)
	}
}

func TestNoShellNoKeys(t *testing.T) {
	e := newEnv(t)
	a, alice := e.account(t, "carol", e.pkg(t, plans.ShellNone))
	k, err := e.svc.Add(ctx, client, alice, a.ID, "laptop", pubKey(t, "x"))
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, k.JobID)
	if got := e.fake.SSHKeys("carol"); len(got) != 0 {
		t.Fatalf("a package without a shell got keys on the server: %q", got)
	}
	// Without the feature the customer cannot use the page.
	pk, _ := e.plans.ListPackages(ctx, e.admin)
	b, bob := e.account(t, "dave", pk[0].ID)
	if _, err := e.svc.Overview(ctx, bob, b.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
}
