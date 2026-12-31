package advisor_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/advisor"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/serversettings"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
)

type env struct {
	svc      *advisor.Service
	settings *serversettings.Service
	db       *store.DB
	fake     *agentrpc.Fake
	admin    *auth.Principal
	user     *auth.Principal
	firewall bool
	backups  bool
	apps     int
}

func newEnv(t *testing.T, ag func(*agentrpc.Fake) agentrpc.Client) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	au, err := auth.NewService(db, rec, box, auth.Options{
		SessionIdle: time.Hour, SessionMax: time.Hour,
		Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := au.CreateLogin(ctx, client, nil, auth.NewLogin{Username: "root", Password: "correct horse battery", Role: store.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	fake := agentrpc.NewFake()
	var client agentrpc.Client = fake
	if ag != nil {
		client = ag(fake)
	}
	st := serversettings.NewService(db, rec, client, nil, nil, nil, "dev")
	e := &env{
		settings: st, db: db, fake: fake,
		admin: &auth.Principal{Login: l, Session: &store.Session{}},
		user:  &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}},
	}
	e.svc = advisor.NewService(advisor.Deps{
		DB: db, Audit: rec, Agent: client, Settings: st,
		FirewallOn:      func(context.Context) (bool, error) { return e.firewall, nil },
		BackupScheduled: func(context.Context) (bool, error) { return e.backups, nil },
		OutdatedApps:    func(context.Context) (int, error) { return e.apps, nil },
	})
	e.svc.Now = func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }
	return e
}

func (e *env) results(t *testing.T) map[string]advisor.Result {
	t.Helper()
	rs, err := e.svc.Check(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]advisor.Result{}
	for _, r := range rs {
		out[r.ID] = r
	}
	return out
}

func weak(keys bool) *agentv1.SecurityStateResponse {
	return &agentv1.SecurityStateResponse{
		SshKnown: true, SshRootLogin: "yes", SshPasswordAuth: true, RootHasKeys: keys,
		CompilersOpen: []string{"/usr/bin/gcc"}, CompilersChecked: 3,
		PostfixInstalled: true, PostfixKnown: true, MyNetworks: "0.0.0.0/0", RelayRestrictions: "permit",
		PhpVersions: []string{"8.1", "8.2", "8.4"},
	}
}

func TestOnlyAdminsUseTheAdvisor(t *testing.T) {
	e := newEnv(t, nil)
	if _, err := e.svc.Check(ctx, e.user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("check: %v", err)
	}
	if _, err := e.svc.Fix(ctx, client, e.user, "os_updates"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("fix: %v", err)
	}
}

func TestWeakServer(t *testing.T) {
	e := newEnv(t, nil)
	e.fake.SetSecurityState(weak(true))
	e.apps = 2
	r := e.results(t)
	if r["apps_outdated"].Status != advisor.Warn || r["apps_outdated"].Params["count"] != "2" || r["apps_outdated"].Link != "/installer" {
		t.Errorf("apps: %+v", r["apps_outdated"])
	}
	for id, want := range map[string]string{
		"ssh_root_login": advisor.Crit, "ssh_password": advisor.Warn, "ssh_drift": advisor.Warn, "open_relay": advisor.Crit,
		"compilers": advisor.Warn, "php_eol": advisor.Crit, "admins_2fa": advisor.Warn, "two_factor_policy": advisor.Warn,
		"firewall": advisor.Warn, "backups": advisor.Warn, "waf": advisor.Info, "malware": advisor.Info,
		"os_updates": advisor.OK, "process_limit": advisor.OK, "password_length": advisor.Warn,
	} {
		if r[id].Status != want {
			t.Errorf("%s: %s, want %s (%v)", id, r[id].Status, want, r[id].Params)
		}
	}
	if r["php_eol"].Params["versions"] != "8.1" {
		t.Errorf("php: %v", r["php_eol"].Params)
	}
	if !r["ssh_root_login"].CanFix || !r["compilers"].CanFix || !r["password_length"].CanFix || !r["waf"].CanFix {
		t.Errorf("fix buttons: %+v", r)
	}
	if r["ssh_password"].CanFix {
		t.Error("a button that would cut off customers who sign in with a password")
	}
	if r["open_relay"].CanFix || r["php_eol"].CanFix || r["firewall"].CanFix || r["backups"].CanFix {
		t.Error("a fix button where only guidance is safe")
	}
	if r["two_factor_policy"].CanFix {
		t.Error("requiring 2FA offered while an admin has none: it would lock them out")
	}
	rs, _ := e.svc.Check(ctx, e.admin)
	if rs[0].Status != advisor.Crit || rs[len(rs)-1].Status != advisor.OK {
		t.Errorf("not worst first: %s ... %s", rs[0].Status, rs[len(rs)-1].Status)
	}
}

func TestNoFixThatLocksOutRoot(t *testing.T) {
	e := newEnv(t, nil)
	e.fake.SetSecurityState(weak(false)) // root has no key
	r := e.results(t)
	if r["ssh_root_login"].Status != advisor.Crit || r["ssh_root_login"].CanFix || r["ssh_password"].CanFix {
		t.Errorf("root without a key: %+v %+v", r["ssh_root_login"], r["ssh_password"])
	}
	var c *apperr.Conflict
	if _, err := e.svc.Fix(ctx, client, e.admin, "ssh_root_login"); !errors.As(err, &c) || c.Code != "no_fix" {
		t.Errorf("fix without a key: %v", err)
	}
	if got := e.settings.String(ctx, "ssh.root_login"); got != "prohibit-password" {
		t.Errorf("the setting changed anyway: %s", got)
	}
}

func TestFixes(t *testing.T) {
	e := newEnv(t, nil)
	e.fake.SetSecurityState(weak(true))
	if _, err := e.svc.Fix(ctx, client, e.admin, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown check: %v", err)
	}
	for _, id := range []string{"firewall", "open_relay", "php_eol"} {
		var c *apperr.Conflict
		if _, err := e.svc.Fix(ctx, client, e.admin, id); !errors.As(err, &c) || c.Code != "no_fix" {
			t.Errorf("%s has no fix button: %v", id, err)
		}
	}
	r, err := e.svc.Fix(ctx, client, e.admin, "password_length")
	if err != nil || r.Status != advisor.OK || e.settings.Int(ctx, "security.password_min_length") != 12 {
		t.Fatalf("%+v %v", r, err)
	}
	var c *apperr.Conflict
	if _, err := e.svc.Fix(ctx, client, e.admin, "password_length"); !errors.As(err, &c) {
		t.Errorf("fixing what is fine: %v", err)
	}
	if r, err = e.svc.Fix(ctx, client, e.admin, "compilers"); err != nil || !e.settings.Bool(ctx, "security.restrict_compilers") {
		t.Fatalf("compilers: %+v %v", r, err)
	}
	if !contains(e.fake.Calls(), "CompilerAccessSet") {
		t.Errorf("the agent was not told: %v", e.fake.Calls())
	}
	// The fix of root login goes through the settings service, which applies it to sshd.
	if _, err = e.svc.Fix(ctx, client, e.admin, "ssh_root_login"); err != nil {
		t.Fatal(err)
	}
	if got := e.settings.String(ctx, "ssh.root_login"); got != "prohibit-password" {
		t.Errorf("root login = %s", got)
	}
	if !contains(e.fake.Calls(), "SSHSettingsSet") {
		t.Errorf("sshd was not told: %v", e.fake.Calls())
	}
	// Every fix is in the audit log.
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'advisor.fix'`).Scan(&n); err != nil || n != 3 {
		t.Errorf("audited fixes: %d %v", n, err)
	}
}

func TestPolicy2FAFixOnlyWhenEveryAdminHasIt(t *testing.T) {
	e := newEnv(t, nil)
	if e.results(t)["two_factor_policy"].CanFix {
		t.Fatal("offered while the admin has no second factor")
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE logins SET totp_secret_enc = x'0102' WHERE id = ?`, e.admin.Login.ID); err != nil {
		t.Fatal(err)
	}
	r := e.results(t)
	if r["admins_2fa"].Status != advisor.OK || !r["two_factor_policy"].CanFix {
		t.Fatalf("with 2FA: %+v %+v", r["admins_2fa"], r["two_factor_policy"])
	}
	if res, err := e.svc.Fix(ctx, client, e.admin, "two_factor_policy"); err != nil || res.Status != advisor.OK || e.settings.String(ctx, "auth.require_2fa") != "admins" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestPasskeyIsASecondFactor(t *testing.T) {
	e := newEnv(t, nil)
	if _, err := e.db.W.ExecContext(ctx, `INSERT INTO passkeys (id, login_id, name, credential_id, credential, rp_id, created_at) VALUES ('p1', ?, 'key', x'01', '{}', 'x', '2026-01-01T00:00:00Z')`, e.admin.Login.ID); err != nil {
		t.Skipf("the passkeys table: %v", err)
	}
	if got := e.results(t)["admins_2fa"].Status; got != advisor.OK {
		t.Errorf("an admin with a passkey: %s", got)
	}
}

// blind is an agent that does not answer about the server.
type blind struct{ agentrpc.Client }

func (blind) SecurityState(context.Context, *agentv1.SecurityStateRequest, ...grpc.CallOption) (*agentv1.SecurityStateResponse, error) {
	return nil, status.Error(codes.Unavailable, "agent: connection refused")
}

func TestUnknownIsNeverOK(t *testing.T) {
	e := newEnv(t, func(f *agentrpc.Fake) agentrpc.Client { return blind{f} })
	r := e.results(t)
	for _, id := range []string{"ssh_root_login", "ssh_password", "ssh_drift", "open_relay", "compilers", "php_eol"} {
		if r[id].Status != advisor.Unknown || r[id].CanFix {
			t.Errorf("%s with the agent down: %+v", id, r[id])
		}
	}
	if r["ssh_root_login"].Params["error"] == "" {
		t.Error("no reason given")
	}
	// The checks that need only the panel's own data still answer.
	if r["password_length"].Status != advisor.Warn || r["os_updates"].Status != advisor.OK {
		t.Errorf("settings checks: %+v %+v", r["password_length"], r["os_updates"])
	}
	// A fix that depends on what the agent says is refused too.
	var c *apperr.Conflict
	if _, err := e.svc.Fix(ctx, client, e.admin, "ssh_root_login"); !errors.As(err, &c) {
		t.Errorf("fix with the agent down: %v", err)
	}
}

func TestMailStates(t *testing.T) {
	e := newEnv(t, nil)
	for name, c := range map[string]struct {
		state *agentv1.SecurityStateResponse
		want  string
	}{
		"no postfix":      {&agentv1.SecurityStateResponse{SshKnown: true}, advisor.Info},
		"postfix unread":  {&agentv1.SecurityStateResponse{SshKnown: true, PostfixInstalled: true}, advisor.Unknown},
		"old style, open": {&agentv1.SecurityStateResponse{PostfixInstalled: true, PostfixKnown: true, MyNetworks: "127.0.0.0/8", RecipientRestrictions: "permit_mynetworks"}, advisor.Crit},
		"old style, shut": {&agentv1.SecurityStateResponse{PostfixInstalled: true, PostfixKnown: true, MyNetworks: "127.0.0.0/8", RecipientRestrictions: "permit_mynetworks, reject_unauth_destination"}, advisor.OK},
	} {
		e.fake.SetSecurityState(c.state)
		if got := e.results(t)["open_relay"].Status; got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestSafeServerIsGreen(t *testing.T) {
	e := newEnv(t, nil)
	e.firewall, e.backups = true, true
	if _, err := e.db.W.ExecContext(ctx, `UPDATE logins SET totp_secret_enc = x'0102' WHERE id = ?`, e.admin.Login.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.settings.Update(ctx, client, e.admin, map[string]any{
		"ssh.password_auth": false, "auth.require_2fa": "admins", "security.password_min_length": float64(12), "web.waf_default": "detect", "security.malware_scan": "weekly",
	}); err != nil {
		t.Fatal(err)
	}
	for id, r := range e.results(t) {
		if r.Status != advisor.OK {
			t.Errorf("%s: %s %v", id, r.Status, r.Params)
		}
	}
}

func contains(calls []string, prefix string) bool {
	for _, c := range calls {
		if len(c) >= len(prefix) && c[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}
