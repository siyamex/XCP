package accounts

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/hooks"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

const pw = "correct horse battery"

var client = auth.Client{IP: "192.0.2.1"}

type env struct {
	svc   *Service
	db    *store.DB
	auth  *auth.Service
	plans *plans.Service
	fake  *agentrpc.Fake
	admin *auth.Principal
	doms  *domains.Service
	pkgID string
	rec   *audit.Recorder
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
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
	dom := domains.NewService(db, rec, pl, q, fake, zs, domains.StaticTXT{}, []byte("test key"))
	svc := NewService(db, rec, au, pl, q, fake, dom, zs)
	hk := hooks.NewService(fake, q, rec)
	svc.SetHooks(hk)

	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	svc.RegisterJobs(w)
	hk.RegisterJobs(w)
	dom.RegisterJobs(w)
	zs.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return &env{svc: svc, db: db, auth: au, plans: pl, fake: fake, admin: admin, pkgID: pkgs[0].ID, rec: rec, doms: dom}
}

var ctx = context.Background()

func (e *env) create(t *testing.T, user, domain string) Account {
	t.Helper()
	a, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: user, Domain: domain, PackageID: e.pkgID, Password: pw})
	if err != nil {
		t.Fatalf("create %s: %v", user, err)
	}
	return a
}

// waitStatus waits until the account's jobs have run.
func (e *env) waitStatus(t *testing.T, id, want string) Account {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		a, err := e.svc.Get(ctx, e.admin, id)
		if err == nil && a.Status == want {
			return a
		}
		if time.Now().After(deadline) {
			t.Fatalf("account %s: status %q (%v), want %q", id, a.Status, err, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) waitJob(t *testing.T, id string) *jobs.Job {
	t.Helper()
	q := jobs.NewQueue(e.db)
	deadline := time.Now().Add(60 * time.Second)
	for {
		j, err := q.Get(ctx, id)
		if err == nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish", id)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAccountLifecycle(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "Alice", "Alice-Shop.example")
	if a.Status != store.AccountCreating || a.UID != store.FirstAccountUID || a.Username != "alice" ||
		a.PrimaryDomain != "alice-shop.example" || a.JobID == "" || a.PackageName != "Default" {
		t.Fatalf("created = %+v", a)
	}
	a = e.waitStatus(t, a.ID, store.AccountActive)
	u, ok := e.fake.User("alice")
	if !ok || u.UID != 10000 || u.Shell != agentv1.Shell_SHELL_NONE || u.Limits.CPUPercent == nil || *u.Limits.CPUPercent != 100 || *u.Limits.MemoryMB != 1024 {
		t.Fatalf("linux user = %+v (%v)", u, ok)
	}
	if b := e.create(t, "bob", "bob.example"); b.UID != 10001 {
		t.Fatalf("second uid = %d", b.UID)
	}

	// The account's own login works, with the user role.
	res, err := e.auth.Login(ctx, client, "alice", pw)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := e.auth.Authenticate(ctx, res.Token)
	if p.Login.Role != store.RoleUser || p.Login.AccountID != a.ID {
		t.Fatalf("login = %+v", p.Login)
	}

	// Suspend: the login is blocked, its session ends, the Linux user is locked.
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, "unpaid invoice"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.Authenticate(ctx, res.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("session survived suspension: %v", err)
	}
	if _, err := e.auth.Login(ctx, client, "alice", pw); !errors.Is(err, auth.ErrLoginDisabled) {
		t.Fatalf("suspended login: %v", err)
	}
	a = e.waitStatus(t, a.ID, store.AccountSuspended)
	if a.StatusDetail != "unpaid invoice" {
		t.Fatalf("detail = %q", a.StatusDetail)
	}
	waitFor(t, func() bool { u, _ := e.fake.User("alice"); return u.Suspended })
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, ""); !isConflict(err, "bad_status") {
		t.Fatalf("double suspend: %v", err)
	}
	if _, err := e.svc.Unsuspend(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { u, _ := e.fake.User("alice"); return !u.Suspended })
	if _, err := e.auth.Login(ctx, client, "alice", pw); err != nil {
		t.Fatalf("login after unsuspend: %v", err)
	}

	// Change package: limits are re-applied.
	fl, _ := e.plans.ListFeatureLists(ctx, e.admin)
	cpu := int64(50)
	big, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{
		Name: "Half", FeatureListID: fl[0].ID,
		Limits: plans.Limits{CPUPercent: &cpu, Shell: plans.ShellFull},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, client, e.admin, a.ID, UpdateInput{PackageID: big.ID, Email: "Owner@Alice-Shop.example"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		u, _ := e.fake.User("alice")
		return u.Limits.CPUPercent != nil && *u.Limits.CPUPercent == 50 && u.Shell == agentv1.Shell_SHELL_FULL && u.Limits.MemoryMB == nil
	})
	if err := e.plans.DeletePackage(ctx, client, e.admin, big.ID); !isConflict(err, "in_use") {
		t.Fatalf("deleting a package in use: %v", err)
	}

	if u, _ := e.fake.User("alice"); len(u.Skeleton) != 0 {
		t.Errorf("a skeleton without one: %d bytes", len(u.Skeleton))
	}

	// Usage lists (RSL-ACC-08): the fake agent says alice uses 5 GiB.
	disk, bw := int64(4096), int64(100)
	small, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{
		Name: "Small", FeatureListID: fl[0].ID, Limits: plans.Limits{DiskMB: &disk, BandwidthMB: &bw, Shell: plans.ShellNone},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, client, e.admin, a.ID, UpdateInput{PackageID: small.ID, Email: "owner@alice-shop.example"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddUsage(ctx, e.db.W, a.ID, store.Usage{Domain: "alice-shop.example", Day: time.Now().UTC().Format(time.DateOnly), Web: 30 << 20}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.svc.Usage(ctx, e.admin, 100)
	if err != nil || len(rows) != 1 || *rows[0].DiskShare != 125 || *rows[0].BandwidthShare != 30 || rows[0].BandwidthBytes != 30<<20 {
		t.Fatalf("over quota: %+v %v", rows, err)
	}
	if rows, err := e.svc.Usage(ctx, e.admin, 200); err != nil || len(rows) != 0 {
		t.Fatalf("over 200%%: %+v %v", rows, err)
	}

	// Password reset by the admin.
	if err := e.svc.SetPassword(ctx, client, e.admin, a.ID, "a fresh password here", true); err != nil {
		t.Fatal(err)
	}
	if lr, err := e.auth.Login(ctx, client, "alice", "a fresh password here"); err != nil || !lr.MustChangePassword {
		t.Fatalf("login with reset password: %+v %v", lr, err)
	}

	// Sign-in security (RSL-ACC-06): 2FA reset and a forced password change.
	al, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	lr, _ := e.auth.Login(ctx, client, "alice", "a fresh password here")
	if _, err := e.auth.Authenticate(ctx, lr.Token); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLoginMustChange(ctx, e.db.W, al.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLoginTOTP(ctx, e.db.W, al.ID, []byte("sealed"), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceRecoveryCodes(ctx, e.db.W, al.ID, [][]byte{[]byte("h1"), []byte("h2")}); err != nil {
		t.Fatal(err)
	}
	if st, err := e.svc.SignInState(ctx, e.admin, a.ID); err != nil || !st.TOTP || st.RecoveryCodes == 0 || st.MustChangePassword {
		t.Fatalf("sign-in state with 2FA: %+v %v", st, err)
	}
	if err := e.svc.ResetMFA(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.auth.Authenticate(ctx, lr.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("session after 2FA reset: %v", err)
	}
	if lr, err := e.auth.Login(ctx, client, "alice", "a fresh password here"); err != nil || lr.MFARequired {
		t.Fatalf("login after 2FA reset: %+v %v", lr, err)
	}
	if err := e.svc.RequirePasswordChange(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	if st, err := e.svc.SignInState(ctx, e.admin, a.ID); err != nil || st.TOTP || st.RecoveryCodes != 0 || !st.MustChangePassword {
		t.Fatalf("sign-in state after reset: %+v %v", st, err)
	}
	if lr, err := e.auth.Login(ctx, client, "alice", "a fresh password here"); err != nil || !lr.MustChangePassword {
		t.Fatalf("login after a required change: %+v %v", lr, err)
	}

	// Terminate needs the username typed exactly.
	if _, err := e.svc.Terminate(ctx, client, e.admin, a.ID, "Alice"); err == nil {
		t.Fatal("terminate without exact confirmation")
	}
	tr, err := e.svc.Terminate(ctx, client, e.admin, a.ID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if j := e.waitJob(t, tr.JobID); j.Status != jobs.StatusSucceeded {
		t.Fatalf("terminate job: %+v", j)
	}
	if _, err := e.svc.Get(ctx, e.admin, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("account still there: %v", err)
	}
	if _, ok := e.fake.User("alice"); ok {
		t.Fatal("linux user still there")
	}
	if _, err := e.auth.Login(ctx, client, "alice", "a fresh password here"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("login of a terminated account: %v", err)
	}
	if n, err := e.rec.Verify(ctx); err != nil || n < 10 {
		t.Fatalf("audit: %d, %v", n, err)
	}
}

func TestNewAccountGetsTheSkeleton(t *testing.T) {
	e := newEnv(t)
	asked := []string{}
	e.svc.UseSkeletons(func(_ context.Context, owner string) ([]byte, error) {
		asked = append(asked, owner)
		return []byte("skeleton of " + owner), nil
	})
	a, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: "bob", Domain: "bob.example", PackageID: e.pkgID, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, a.ID, store.AccountActive)
	if u, _ := e.fake.User("bob"); string(u.Skeleton) != "skeleton of " {
		t.Errorf("skeleton: %q", u.Skeleton)
	}
	// Later applies do not ask again.
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, "x"); err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, a.ID, store.AccountSuspended)
	if len(asked) != 1 {
		t.Errorf("asked %v", asked)
	}
}

func TestCreateValidationAndConflicts(t *testing.T) {
	e := newEnv(t)
	e.create(t, "alice", "alice.example")
	cases := map[string]struct {
		in   CreateInput
		want string // field name or conflict code
	}{
		"reserved name":   {CreateInput{Username: "root", Domain: "x.example", PackageID: e.pkgID, Password: pw}, "username"},
		"bad name":        {CreateInput{Username: "a-b", Domain: "x.example", PackageID: e.pkgID, Password: pw}, "username"},
		"bad domain":      {CreateInput{Username: "carol", Domain: "not a domain", PackageID: e.pkgID, Password: pw}, "domain"},
		"weak password":   {CreateInput{Username: "carol", Domain: "x.example", PackageID: e.pkgID, Password: "short"}, "password"},
		"unknown package": {CreateInput{Username: "carol", Domain: "x.example", PackageID: "nope", Password: pw}, "package_id"},
		"bad email":       {CreateInput{Username: "carol", Domain: "x.example", PackageID: e.pkgID, Password: pw, Email: "x@"}, "email"},
		"username taken":  {CreateInput{Username: "alice", Domain: "y.example", PackageID: e.pkgID, Password: pw}, "username_taken"},
		"admin name":      {CreateInput{Username: "root", Domain: "y.example", PackageID: e.pkgID, Password: pw}, "username"},
		"domain taken":    {CreateInput{Username: "carol", Domain: "ALICE.example", PackageID: e.pkgID, Password: pw}, "domain_taken"},
	}
	for name, tc := range cases {
		_, err := e.svc.Create(ctx, client, e.admin, tc.in)
		var ve *validate.Error
		switch {
		case errors.As(err, &ve) && ve.Field == tc.want:
		case isConflict(err, tc.want):
		default:
			t.Errorf("%s: err = %v, want %s", name, err, tc.want)
		}
	}
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := e.svc.List(ctx, user, "", ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("user listing accounts: %v", err)
	}
	if list, _ := e.svc.List(ctx, e.admin, "ALI", ""); len(list) != 1 {
		t.Fatalf("search = %+v", list)
	}
}

func TestForeignLinuxUserPutsAccountInError(t *testing.T) {
	e := newEnv(t)
	// A Linux user "mallory" already exists with another UID (not created by XCP).
	if _, err := e.fake.AccountEnsure(ctx, &agentv1.AccountEnsureRequest{Username: "mallory", Uid: 20000}); err != nil {
		t.Fatal(err)
	}
	a := e.create(t, "mallory", "mallory.example")
	jobID := a.JobID
	a = e.waitStatus(t, a.ID, store.AccountError)
	if !strings.Contains(a.StatusDetail, "not created by XCP") {
		t.Fatalf("detail = %q", a.StatusDetail)
	}
	if j := e.waitJob(t, jobID); j.Attempts != 1 {
		t.Fatalf("a refused request must not be retried (attempts = %d)", j.Attempts)
	}
}

func isConflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWebsiteFollowsTheAccount(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "web1", "web1.example")
	e.waitStatus(t, a.ID, store.AccountActive)
	site, ok := e.fake.Site("web1")
	// Default package: 100 processes -> 25 PHP workers; newest installed PHP.
	if !ok || len(site.Vhosts) != 1 || site.Vhosts[0].Name != "web1.example" || site.Vhosts[0].DocRoot != "public_html" ||
		site.PHPVersion != "8.3" || site.Suspended || site.MaxChildren != 25 {
		t.Fatalf("site = %+v (%v)", site, ok)
	}
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s, _ := e.fake.Site("web1"); return s.Suspended })
	if _, err := e.svc.Unsuspend(ctx, client, e.admin, a.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s, _ := e.fake.Site("web1"); return !s.Suspended })
	if _, err := e.svc.Update(ctx, client, e.admin, a.ID, UpdateInput{PackageID: e.pkgID, PHPVersion: "8.2"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s, _ := e.fake.Site("web1"); return s.PHPVersion == "8.2" })
	tr, err := e.svc.Terminate(ctx, client, e.admin, a.ID, "web1")
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, tr.JobID)
	if _, ok := e.fake.Site("web1"); ok {
		t.Fatal("website still configured after terminate")
	}
}

func TestPHPVersionRules(t *testing.T) {
	e := newEnv(t)
	in := CreateInput{Username: "php1", Domain: "php1.example", PackageID: e.pkgID, Password: pw, PHPVersion: "7.4"}
	_, err := e.svc.Create(ctx, client, e.admin, in)
	var ve *validate.Error
	if !errors.As(err, &ve) || ve.Field != "php_version" || !strings.Contains(ve.Message, "not installed") {
		t.Fatalf("uninstalled version: %v", err)
	}
	fl, _ := e.plans.ListFeatureLists(ctx, e.admin)
	only83, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{
		Name: "PHP 8.3 only", FeatureListID: fl[0].ID,
		Limits: plans.Limits{PHPVersions: []string{"8.3"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	in.PackageID, in.PHPVersion = only83.ID, "8.2"
	if _, err := e.svc.Create(ctx, client, e.admin, in); !errors.As(err, &ve) || !strings.Contains(ve.Message, "does not allow") {
		t.Fatalf("version the package forbids: %v", err)
	}
	in.PHPVersion = "8.3"
	a, err := e.svc.Create(ctx, client, e.admin, in)
	if err != nil || a.PHPVersion != "8.3" {
		t.Fatalf("allowed version: %+v %v", a, err)
	}
	if v, err := e.svc.PHPVersions(ctx, e.admin); err != nil || len(v) != 2 {
		t.Fatalf("PHPVersions = %v, %v", v, err)
	}
}

func TestApplyAfterUpgrade(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "alice", "alice.example")
	e.waitStatus(t, a.ID, store.AccountActive)
	before := len(e.fake.Calls())
	n, err := e.svc.ApplyAfterUpgrade(ctx)
	if err != nil || n != 1 {
		t.Fatalf("first start of this release: %d %v", n, err)
	}
	applied := func() bool {
		return slices.ContainsFunc(e.fake.Calls()[before:], func(c string) bool { return strings.HasPrefix(c, "SiteApply") })
	}
	for deadline := time.Now().Add(60 * time.Second); !applied() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if !applied() {
		t.Errorf("the sites were not applied again: %q", e.fake.Calls()[before:])
	}
	if n, err = e.svc.ApplyAfterUpgrade(ctx); err != nil || n != 0 {
		t.Fatalf("a second start: %d %v", n, err)
	}
}

func TestDefaultTasksAndCompilers(t *testing.T) {
	e := newEnv(t)
	e.svc.UseDefaultTasks(func(context.Context) int { return 777 })
	fls, _ := e.plans.ListFeatureLists(ctx, e.admin)
	fl := fls[0]
	if _, err := e.plans.SaveFeatureList(ctx, client, e.admin, fl.ID, plans.FeatureListInput{Name: fl.Name, Features: append(fl.Features, "compilers")}); err != nil {
		t.Fatal(err)
	}
	pk, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: "No limits", FeatureListID: fl.ID, Limits: plans.Limits{Shell: "none"}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: "free", Domain: "free.example", PackageID: pk.ID, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, a.ID, store.AccountActive)
	u, _ := e.fake.User("free")
	if u.Limits.Tasks == nil || *u.Limits.Tasks != 777 || !u.Compilers {
		t.Errorf("no package limit: %+v", u)
	}
	b := e.create(t, "boxed", "boxed.example") // the Default package: 100 processes
	e.waitStatus(t, b.ID, store.AccountActive)
	if u, _ := e.fake.User("boxed"); u.Limits.Tasks == nil || *u.Limits.Tasks != 100 {
		t.Errorf("the package's limit: %+v", u.Limits)
	}
}

type fakeNodes struct {
	online map[string]bool
	full   map[string]bool
	groups map[string]string // group: the node Pick gives
}

func (f fakeNodes) Exists(_ context.Context, id string) bool { _, ok := f.online[id]; return ok }
func (f fakeNodes) Online(_ context.Context, id string) (bool, error) {
	return f.online[id], nil
}
func (f fakeNodes) Full(_ context.Context, id string) (bool, error)  { return f.full[id], nil }
func (f fakeNodes) Pick(_ context.Context, g string) (string, error) { return f.groups[g], nil }

// A package with a server group places new accounts on the node its group picks; none with room is a conflict, and a full node is refused (ADR-0227).
func TestAccountPlacedByServerGroup(t *testing.T) {
	e := newEnv(t)
	e.svc.Nodes = fakeNodes{online: map[string]bool{"n1": true, "n3": true}, full: map[string]bool{"n3": true}, groups: map[string]string{"eu": "n1"}}
	var c *apperr.Conflict
	if _, err := e.svc.placement(ctx, e.admin, "n3", ""); !errors.As(err, &c) || c.Code != "node_full" {
		t.Errorf("a full node: %v", err)
	}
	if id, err := e.svc.placement(ctx, nil, "", "eu"); err != nil || id != "n1" {
		t.Errorf("the group's pick: %q %v", id, err)
	}
	if _, err := e.svc.placement(ctx, nil, "", "us"); !errors.As(err, &c) || c.Code != "no_capacity" {
		t.Errorf("a group with no room: %v", err)
	}
	if id, err := e.svc.placement(ctx, nil, "", ""); err != nil || id != "" {
		t.Errorf("no group is this server: %q %v", id, err)
	}
}

func TestAccountOnANode(t *testing.T) {
	e := newEnv(t)
	e.svc.Nodes = fakeNodes{online: map[string]bool{"n1": true, "n2": false}}
	e.svc.DefaultDBServer = func(context.Context) string { return "db9" } // an external database server is the default
	var ve *validate.Error
	// Only an admin places an account, on a node that exists and is online.
	if _, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: "ghost1", Domain: "ghost1.example", PackageID: e.pkgID, Password: pw, NodeID: "nope"}); !errors.As(err, &ve) || ve.Field != "node_id" {
		t.Errorf("a node that is not: %v", err)
	}
	var c *apperr.Conflict
	if _, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: "down1", Domain: "down1.example", PackageID: e.pkgID, Password: pw, NodeID: "n2"}); !errors.As(err, &c) || c.Code != "node_down" {
		t.Errorf("a node that is down: %v", err)
	}
	reseller := &auth.Principal{Login: &store.Login{ID: "R", Role: store.RoleReseller}, Session: &store.Session{}}
	if _, err := e.svc.placement(ctx, reseller, "n1", ""); !errors.As(err, &ve) {
		t.Errorf("a reseller placing an account: %v", err)
	}
	a := e.create(t, "node1", "node1.example")
	if a.NodeID != "" {
		t.Errorf("an account made without a choice is on %q", a.NodeID)
	}
	if row, _ := e.db.AccountByID(ctx, a.ID); row.DBServerID != "db9" {
		t.Errorf("a local account takes the default database server: %q", row.DBServerID)
	}
	b, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: "node2", Domain: "node2.example", PackageID: e.pkgID, Password: pw, NodeID: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	if b.NodeID != "n1" {
		t.Errorf("the view: %+v", b)
	}
	row, err := e.db.AccountByID(ctx, b.ID)
	if err != nil || row.NodeID != "n1" || row.DBServerID != "" {
		t.Errorf("on a node its databases are on the node's own MariaDB, not the default external one: %+v %v", row, err)
	}
}
