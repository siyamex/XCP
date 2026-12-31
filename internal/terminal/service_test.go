package terminal_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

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
	"github.com/siyamex/XCP/internal/term"
	"github.com/siyamex/XCP/internal/terminal"
	"github.com/siyamex/XCP/internal/zones"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
	pw     = "a long enough test password"
)

// cat is a shell that echoes its input until the terminal hangs up.
type cat struct {
	r    *io.PipeReader
	w    *io.PipeWriter
	done chan int
}

func (c *cat) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c *cat) Write(b []byte) (int, error) { go func() { _, _ = c.w.Write(b) }(); return len(b), nil }
func (c *cat) Resize(int, int) error       { return nil }
func (c *cat) Wait() int                   { return <-c.done }
func (c *cat) Hangup() {
	_ = c.w.Close()
	select {
	case c.done <- 129:
	default:
	}
}

// helper serves terminals over a Unix socket, as xcp-userd --terminal does,
// once started is closed (the agent was asked).
func helper(t *testing.T, started <-chan struct{}, noShell bool) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "x.term")
	h := &term.Helper{Max: 1, Spawn: func(int, int) (term.Process, error) {
		if noShell {
			return nil, term.ErrNoShell
		}
		r, w := io.Pipe()
		return &cat{r: r, w: w, done: make(chan int, 1)}, nil
	}}
	go func() {
		<-started
		lis, err := net.Listen("unix", sock)
		if err != nil {
			return
		}
		srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: time.Second}
		t.Cleanup(func() { srv.Close() })
		_ = srv.Serve(lis)
	}()
	return sock
}

type env struct {
	svc   *terminal.Service
	accts *accounts.Service
	plans *plans.Service
	db    *store.DB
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
	fake := agentrpc.NewFake()
	q := jobs.NewQueue(db)
	zs := zones.NewService(db, rec, pl, q, fake, zones.StaticHosts{})
	dom := domains.NewService(db, rec, pl, q, fake, zs, domains.StaticTXT{}, []byte("test key"))
	accts := accounts.NewService(db, rec, au, pl, q, fake, dom, zs)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	accts.RegisterJobs(w)
	dom.RegisterJobs(w)
	zs.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	svc := terminal.NewService(db, rec, pl, fake, nil)
	return &env{svc: svc, accts: accts, plans: pl, db: db, fake: fake, admin: &auth.Principal{Login: l, Session: &store.Session{}}}
}

func (e *env) pkg(t *testing.T, shell string, ssh bool) string {
	t.Helper()
	features := []string{"domains"}
	if ssh {
		features = append(features, sshkeys.FeatureSSH)
	}
	name := shell + map[bool]string{true: " ssh", false: ""}[ssh]
	fl, err := e.plans.SaveFeatureList(ctx, client, e.admin, "", plans.FeatureListInput{Name: name, Features: features})
	if err != nil {
		t.Fatal(err)
	}
	lim := plans.DefaultLimits()
	lim.Shell = shell
	pk, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: name, FeatureListID: fl.ID, Limits: lim})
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
	deadline := time.Now().Add(60 * time.Second)
	for {
		got, _ := e.accts.Get(ctx, e.admin, a.ID)
		if got.Status == store.AccountActive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("account not active in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
}

func code(err error) string {
	var c *apperr.Conflict
	if errors.As(err, &c) {
		return c.Code
	}
	return ""
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	fullPkg := e.pkg(t, plans.ShellFull, true)
	full, _ := e.account(t, "full1", fullPkg)
	_, jailedUser := e.account(t, "jail1", e.pkg(t, plans.ShellJailed, true))
	none, noneUser := e.account(t, "none1", e.pkg(t, plans.ShellNone, true))
	_, nosshUser := e.account(t, "nossh1", e.pkg(t, plans.ShellFull, false))
	_, otherUser := e.account(t, "other1", fullPkg)

	if _, err := e.svc.Access(ctx, e.admin, full.ID); err != nil {
		t.Errorf("admin: %v", err)
	}
	if _, err := e.svc.Access(ctx, jailedUser, jailedUser.Login.AccountID); err != nil {
		t.Errorf("jailed: %v", err)
	}
	if _, err := e.svc.Access(ctx, noneUser, none.ID); code(err) != "no_shell" {
		t.Errorf("no shell: %v", err)
	}
	if _, err := e.svc.Access(ctx, nosshUser, nosshUser.Login.AccountID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("no ssh feature: %v", err)
	}
	if _, err := e.svc.Access(ctx, otherUser, full.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another's: %v", err)
	}
	if _, err := e.svc.Access(ctx, nil, full.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
	if _, err := e.accts.Suspend(ctx, client, e.admin, full.ID, "test"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		_, err := e.svc.Access(ctx, e.admin, full.ID)
		if code(err) == "bad_status" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("suspended: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpen(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "term1", e.pkg(t, plans.ShellFull, true))
	started := make(chan struct{})
	sock := helper(t, started, false)
	e.svc.Socket = func(string) string { return sock }

	if _, err := e.svc.Open(ctx, client, user, a.ID, 0, 24); code(err) != "invalid" {
		t.Errorf("no size: %v", err)
	}
	// The helper is not there: the agent is asked to start it, which the
	// fake cannot do, so the second try fails too.
	if _, err := e.svc.Open(ctx, client, user, a.ID, 80, 24); err == nil {
		t.Fatal("opened without a helper")
	} else {
		t.Logf("without a helper: %v", err)
	}
	if !strings.Contains(strings.Join(e.fake.Calls(), "\n"), "UserHelperStart term1 terminal") {
		t.Errorf("agent calls %v", e.fake.Calls())
	}
	close(started)
	var sess *terminal.Session
	var err error
	deadline := time.Now().Add(60 * time.Second)
	for sess == nil {
		if sess, err = e.svc.Open(ctx, client, user, a.ID, 80, 24); err != nil && time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = sess.Helper.Write(ctx, websocket.MessageBinary, []byte("id\r"))
	if _, b, err := sess.Helper.Read(ctx); err != nil || string(b) != "id\r" {
		t.Errorf("echo %q %v", b, err)
	}
	// The helper takes one terminal at a time here.
	if _, err := e.svc.Open(ctx, client, user, a.ID, 80, 24); code(err) != "too_many" {
		t.Errorf("second: %v", err)
	}
	_ = sess.Helper.Close(websocket.StatusNormalClosure, "")
	sess.Closed(ctx, term.EndClosed)

	var opens, closes int
	_ = e.db.R.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action = 'terminal.open' AND account_id = ?`, a.ID).Scan(&opens)
	var details string
	_ = e.db.R.QueryRow(`SELECT COUNT(*), MAX(details) FROM audit_events WHERE action = 'terminal.close' AND account_id = ?`, a.ID).Scan(&closes, &details)
	if opens != 1 || closes != 1 || !strings.Contains(details, `"reason":"closed"`) {
		t.Errorf("audit: %d opens, %d closes %s", opens, closes, details)
	}
}

func TestNoShell(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "term2", e.pkg(t, plans.ShellJailed, true))
	started := make(chan struct{})
	close(started)
	sock := helper(t, started, true)
	e.svc.Socket = func(string) string { return sock }
	deadline := time.Now().Add(60 * time.Second)
	for {
		_, err := e.svc.Open(ctx, client, user, a.ID, 80, 24)
		if code(err) == "no_shell" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no shell: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
