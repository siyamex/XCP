package appinstall

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

// stubDBs makes database rows without a server.
type stubDBs struct {
	db      *store.DB
	deleted []string
}

func (s *stubDBs) Wizard(ctx context.Context, _ auth.Client, _ *auth.Principal, accountID string, in databases.WizardInput) (databases.WizardResult, error) {
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return databases.WizardResult{}, err
	}
	d := store.Database{ID: "DB" + in.Database, AccountID: accountID, Engine: store.EngineMySQL, Name: a.Username + "_" + in.Database}
	u := store.DBUser{ID: "DU" + in.User, AccountID: accountID, Engine: store.EngineMySQL, Name: a.Username + "_" + in.User, PasswordEnc: []byte("x")}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		return errors.Join(store.InsertDatabase(ctx, tx, &d), store.InsertDBUser(ctx, tx, &u))
	})
	return databases.WizardResult{Database: databases.Database{ID: d.ID, Name: d.Name}, User: databases.User{ID: u.ID, Name: u.Name}}, err
}

func (s *stubDBs) DeleteDatabase(_ context.Context, _ auth.Client, _ *auth.Principal, id string) (string, error) {
	s.deleted = append(s.deleted, id)
	return "", nil
}

func (s *stubDBs) DeleteUser(_ context.Context, _ auth.Client, _ *auth.Principal, id string) (string, error) {
	s.deleted = append(s.deleted, id)
	return "", nil
}

func TestInstaller(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, feature string }{{"FA", FeatureApps}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.feature}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte("{}")}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFA"}, {"bob", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
		}
		for _, d := range []store.Domain{
			{ID: "D1", AccountID: "alice", Name: "alice.example", Kind: store.DomainPrimary, DocRoot: "public_html"},
			{ID: "D2", AccountID: "alice", Name: "fail.example", Kind: store.DomainAddon, DocRoot: "fail"},
			{ID: "D4", AccountID: "alice", Name: "busy.example", Kind: store.DomainAddon, DocRoot: "busy"},
			{ID: "D5", AccountID: "alice", Name: "copy.example", Kind: store.DomainAddon, DocRoot: "copy"},
			{ID: "D3", AccountID: "bob", Name: "bob.example", Kind: store.DomainPrimary, DocRoot: "public_html"},
		} {
			if err := store.InsertDomain(ctx, tx, &d); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(db)
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	fake := agentrpc.NewFake()
	dbs := &stubDBs{db: db}
	s, err := NewService(db, rec, plans.NewService(db, rec), q, fake, box, dbs)
	if err != nil {
		t.Fatal(err)
	}
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	wait := func(id string) *jobs.Job {
		for range 6000 {
			if j, _ := q.Get(ctx, id); j != nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
				return j
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("job %s did not finish", id)
		return nil
	}
	user := func(id string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "L" + id, Role: store.RoleUser, AccountID: id}, Session: &store.Session{}}
	}
	c := auth.Client{}
	alice := user("alice")
	inputs := map[string]string{"admin_password": "a long admin password", "admin_email": "me@example.com"}

	if _, err := s.List(ctx, user("bob"), "bob"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	var ve *validate.Error
	for _, in := range []InstallInput{
		{Recipe: "nope", DomainID: "D1", Inputs: inputs},
		{Recipe: "wordpress", DomainID: "D3", Inputs: inputs},
		{Recipe: "wordpress", DomainID: "D1", Path: "../x", Inputs: inputs},
		{Recipe: "wordpress", DomainID: "D1", Inputs: map[string]string{"admin_password": "short", "admin_email": "me@example.com"}},
	} {
		if _, err := s.Install(ctx, c, alice, "alice", in); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	v, err := s.Install(ctx, c, alice, "alice", InstallInput{Recipe: "wordpress", DomainID: "D1", Path: "/blog/", Inputs: inputs})
	if err != nil {
		t.Fatal(err)
	}
	if v.Folder != "public_html/blog" || v.URL != "http://alice.example/blog" || !strings.HasPrefix(v.Database, "alice_wo") || v.Status != "installing" {
		t.Errorf("install: %+v", v)
	}
	// The queued job holds no password in the clear.
	j, _ := q.Get(ctx, v.JobID)
	if strings.Contains(string(j.Payload), "a long admin password") {
		t.Error("the job payload shows the admin password")
	}
	if j := wait(v.JobID); j.Status != jobs.StatusSucceeded {
		t.Fatalf("install job: %+v", j)
	}
	runs := fake.RecipeRuns()
	first := runs[0]
	if first.GetFolder() != "public_html/blog" || first.GetArchive().GetSha256() != "053857d980eaee8702c617c685948becb9be2523ba0dcbc98e4dbb2300367c79" || len(first.GetSteps()) != 4 {
		t.Fatalf("run: %v", first)
	}
	argv := strings.Join(first.GetSteps()[1].GetArgv(), " ")
	if strings.Contains(argv, "a long admin password") || first.GetSteps()[1].GetStdin() != "a long admin password" || !strings.Contains(argv, "--url=http://alice.example/blog") {
		t.Errorf("install step: %q stdin %q", argv, first.GetSteps()[1].GetStdin())
	}
	if h := first.GetSteps()[2].GetWriteContent(); !strings.Contains(h, "RewriteBase /blog/\n") || !strings.Contains(h, "RewriteRule . /blog/index.php [L]\n") {
		t.Errorf(".htaccess: %q", h)
	}
	list, _ := s.List(ctx, alice, "alice")
	if len(list) != 1 || list[0].Status != "ok" || list[0].Version != "7.1.5" || !list[0].CanUpdate {
		t.Fatalf("list: %+v", list)
	}

	// Folders inside or around an install are refused.
	for _, p := range []string{"blog", "blog/x", ""} {
		if _, err := s.Install(ctx, c, alice, "alice", InstallInput{Recipe: "wordpress", DomainID: "D1", Path: p, Inputs: inputs}); !errors.As(err, new(*apperr.Conflict)) {
			t.Errorf("path %q: %v", p, err)
		}
	}
	// A failing install is recorded with why.
	f, err := s.Install(ctx, c, alice, "alice", InstallInput{Recipe: "wordpress", DomainID: "D2", Inputs: inputs})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(f.JobID); j.Status != jobs.StatusFailed {
		t.Errorf("failing install: %+v", j)
	}
	if i, _ := store.AppInstallByID(ctx, db.R, f.ID); i.Status != store.InstallFailed || !strings.Contains(i.Detail, "step 4 failed") {
		t.Errorf("failed install: %+v", i)
	}

	// Refused by the agent (a folder that is not empty): uninstalling leaves the folder alone.
	b, err := s.Install(ctx, c, alice, "alice", InstallInput{Recipe: "wordpress", DomainID: "D4", Inputs: inputs})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(b.JobID); j.Status != jobs.StatusFailed || !strings.Contains(j.Error, "not empty") {
		t.Errorf("busy folder: %+v", j)
	}
	job, err := s.Remove(ctx, c, alice, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	wait(job)
	if slices.Contains(fake.Calls(), "FolderClear alice busy") {
		t.Error("uninstalling a refused install emptied the folder")
	}

	if v.AdminURL != "http://alice.example/blog/wp-admin/" {
		t.Errorf("admin link: %q", v.AdminURL)
	}

	// An update with a backup first runs only if the backup worked.
	if _, err := s.Update(ctx, c, alice, v.ID, true); err == nil {
		t.Error("updated with a backup when there are no backups")
	}
	backupStatus := store.BackupFailed
	s.UseBackup(func(ctx context.Context, _ auth.Client, _ *auth.Principal, accountID string) (string, error) {
		b := store.Backup{ID: ids.New(), AccountID: accountID, Username: accountID, Kind: store.BackupManual, Status: backupStatus}
		return b.ID, store.InsertBackup(ctx, db.W, &b)
	})
	job, err = s.Update(ctx, c, alice, v.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusFailed || !strings.Contains(j.Error, "not updated") {
		t.Fatalf("update after a failed backup: %+v", j)
	}
	backupStatus = store.BackupOK
	job, err = s.Update(ctx, c, alice, v.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusSucceeded {
		t.Fatalf("update after a backup: %+v", j)
	}

	// A copy: the files, the database into a new one, then the clone steps with the new database and both addresses.
	if _, err := s.Clone(ctx, c, alice, v.ID, CloneInput{DomainID: "D1", Path: "blog/x"}); !errors.As(err, new(*apperr.Conflict)) {
		t.Errorf("a copy inside the original: %v", err)
	}
	if _, err := s.Clone(ctx, c, user("bob"), v.ID, CloneInput{DomainID: "D3"}); err == nil {
		t.Error("bob copied alice's app")
	}
	cl, err := s.Clone(ctx, c, alice, v.ID, CloneInput{DomainID: "D5"})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(cl.JobID); j.Status != jobs.StatusSucceeded {
		t.Fatalf("clone: %+v", j)
	}
	calls := fake.Calls()
	if !slices.Contains(calls, "AccountTreeCopy alice:public_html/blog -> alice:copy") ||
		!slices.Contains(calls, "DatabaseCopy alice:"+v.Database+" -> "+cl.Database) || cl.Database == v.Database {
		t.Fatalf("clone calls: %v (%s)", calls, cl.Database)
	}
	runs = fake.RecipeRuns()
	var cloneRun *agentv1.RecipeRunRequest
	for _, r := range runs {
		if r.GetFolder() == "copy" && len(r.GetSteps()) == 5 {
			cloneRun = r
		}
	}
	if cloneRun == nil || cloneRun.GetArchive() != nil {
		t.Fatalf("clone run: %v", runs)
	}
	if st := cloneRun.GetSteps(); strings.Join(st[3].GetArgv(), " ") != "wp search-replace http://alice.example/blog http://copy.example --skip-columns=guid" ||
		st[2].GetStdin() == "" || strings.Contains(strings.Join(st[2].GetArgv(), " "), st[2].GetStdin()) || st[0].GetArgv()[4] != cl.Database {
		t.Errorf("clone steps: %v", st)
	}
	if i, _ := store.AppInstallByID(ctx, db.R, cl.ID); i.Status != store.InstallOK || i.URL != "http://copy.example" || !i.Touched {
		t.Errorf("clone: %+v", i)
	}

	// The clone steps replaced the address the app was installed with; the site itself says another (https), so the copy still had it.
	// Pushed back: the files without the settings, the database, then the original's own address.
	if _, err := s.Push(ctx, c, alice, v.ID, PushInput{}); !errors.As(err, new(*apperr.Conflict)) {
		t.Errorf("pushed an original: %v", err)
	}
	if _, err := s.Push(ctx, c, user("bob"), cl.ID, PushInput{}); err == nil {
		t.Error("bob pushed alice's copy")
	}
	backupStatus = store.BackupFailed
	job, err = s.Push(ctx, c, alice, cl.ID, PushInput{Backup: true})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusFailed || slices.Contains(fake.Calls(), "AccountTreeCopy alice:copy -> alice:public_html/blog") {
		t.Fatalf("pushed after a failed backup: %+v", j)
	}
	job, err = s.Push(ctx, c, alice, cl.ID, PushInput{})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusSucceeded || slices.Contains(fake.Calls(), "DatabaseCopy alice:"+cl.Database+" -> "+v.Database) {
		t.Fatalf("push of the files: %+v", j)
	}
	job, err = s.Push(ctx, c, alice, cl.ID, PushInput{Database: true})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusSucceeded {
		t.Fatalf("push: %+v", j)
	}
	if calls := fake.Calls(); !slices.Contains(calls, "AccountTreeCopy alice:copy -> alice:public_html/blog") || !slices.Contains(calls, "DatabaseCopy alice:"+cl.Database+" -> "+v.Database) {
		t.Errorf("push calls: %v", calls)
	}
	if !slices.ContainsFunc(fake.RecipeRuns(), func(r *agentv1.RecipeRunRequest) bool {
		return r.GetFolder() == "public_html/blog" && strings.Join(r.GetSteps()[0].GetArgv(), " ") == "wp search-replace https://copy.example https://public_html.blog.example --skip-columns=guid"
	}) {
		t.Errorf("the original did not get its address back: %v", fake.RecipeRuns())
	}
	if l, err := s.List(ctx, alice, "alice"); err != nil || !slices.ContainsFunc(l, func(x Install) bool { return x.ID == cl.ID && x.PushTo == v.URL }) {
		t.Errorf("push_to: %+v %v", l, err)
	}

	// Update, remove.
	job, err = s.Update(ctx, c, alice, v.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusSucceeded {
		t.Fatalf("update: %+v", j)
	}
	if _, err := s.Remove(ctx, c, user("bob"), v.ID); err == nil {
		t.Error("bob removed alice's app")
	}
	job, err = s.Remove(ctx, c, alice, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	wait(job)
	if _, err := store.AppInstallByID(ctx, db.R, v.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("still listed: %v", err)
	}
	if len(dbs.deleted) != 4 || !strings.HasPrefix(dbs.deleted[0], "DBwo") || !strings.HasPrefix(dbs.deleted[1], "DUwo") {
		t.Errorf("database not deleted: %v", dbs.deleted)
	}
	if !slices.Contains(fake.Calls(), "FolderClear alice public_html/blog") {
		t.Errorf("calls: %v", fake.Calls())
	}

	// An app with a cron job gets it after the install and loses it with the app; without one left in the package it installs all the same.
	fc := &fakeCron{added: map[string]string{}}
	s.UseCron(fc)
	shopIn := map[string]string{"admin_password": "shop admin pass 1", "admin_email": "me@example.com"}
	shop, err := s.Install(ctx, c, alice, "alice", InstallInput{Recipe: "opencart", DomainID: "D1", Path: "shop", Inputs: shopIn})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(shop.JobID); j.Status != jobs.StatusSucceeded || !strings.Contains(string(j.Result), "php cron.php") {
		t.Fatalf("install with a cron job: %+v", j)
	}
	i, _ := store.AppInstallByID(ctx, db.R, shop.ID)
	if fc.get(i.CronID) != "Lalice alice 0 * * * * cd 'public_html/shop' && php cron.php" {
		t.Fatalf("cron job %q: %v", i.CronID, fc.added)
	}
	if _, err := s.Remove(ctx, c, alice, shop.ID); err != nil || !slices.Contains(fc.removed, i.CronID) {
		t.Errorf("removed with the app: %v %v", fc.removed, err)
	}
	fc.err = apperr.NewConflict("limit_reached", "the package allows no more cron jobs")
	shop2, err := s.Install(ctx, c, alice, "alice", InstallInput{Recipe: "opencart", DomainID: "D1", Path: "shop2", Inputs: shopIn})
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(shop2.JobID); j.Status != jobs.StatusSucceeded || !strings.Contains(string(j.Result), "not added") {
		t.Errorf("install over the cron limit: %+v", j)
	}
	if i, _ := store.AppInstallByID(ctx, db.R, shop2.ID); i.CronID != "" || i.Status != store.InstallOK {
		t.Errorf("over the limit: %+v", i)
	}

	// The domain gets a certificate later: the list shows the https address and admin link; the stored address stays.
	now := time.Now().UTC()
	if err := store.PutCertificate(ctx, db.W, &store.Certificate{
		ID: "CERT1", DomainID: "D1", Source: "acme", Names: []string{"alice.example"},
		NotBefore: now, NotAfter: now.Add(time.Hour), CertPEM: "x", KeyEnc: []byte("x"), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List(ctx, alice, "alice")
	var got Install
	for _, l := range list {
		if l.ID == shop2.ID {
			got = l
		}
	}
	if got.URL != "https://alice.example/shop2" || got.AdminURL != "https://alice.example/shop2/admin/" {
		t.Errorf("after a certificate: %+v", got)
	}
	if i, _ := store.AppInstallByID(ctx, db.R, shop2.ID); i.URL != "http://alice.example/shop2" {
		t.Errorf("stored address: %s", i.URL)
	}

	// A new app that is the whole site of a domain with a certificate from AutoSSL: http goes to https. Not for a folder, nor an uploaded certificate.
	sites := &fakeSites{}
	s.UseSites(sites)
	force := func(folder, source string) bool {
		t.Helper()
		if _, err := db.W.ExecContext(ctx, `UPDATE certificates SET source = ? WHERE id = 'CERT1'`, source); err != nil {
			t.Fatal(err)
		}
		if err := s.forceHTTPS(ctx, "Lalice", &store.AppInstall{AccountID: "alice", DomainID: "D1", Folder: folder, URL: "https://alice.example"}); err != nil {
			t.Fatal(err)
		}
		d, err := db.DomainByID(ctx, "D1")
		if err != nil {
			t.Fatal(err)
		}
		return d.ForceHTTPS
	}
	if force("public_html/x", store.CertACME) || force("public_html", store.CertUpload) || sites.n != 0 {
		t.Error("https forced where it must not be")
	}
	if !force("public_html", store.CertACME) || sites.n != 1 {
		t.Errorf("https not forced, %d applies", sites.n)
	}

	// The advisor's count: an old WordPress counts; OpenCart (no update steps) and the current versions do not.
	if _, err := db.W.ExecContext(ctx, `INSERT INTO app_installs (id, account_id, domain_id, recipe, version, folder, url, status, created_at, updated_at)
		VALUES ('old', 'alice', 'D5', 'wordpress', '6.0', 'copy/old', 'http://copy.example/old', 'ok', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Outdated(ctx); n != 1 || err != nil {
		t.Errorf("outdated: %d %v", n, err)
	}

	// A package that installs WordPress on new accounts: on the primary domain, as the account's login, with its email.
	if !s.CanAutoInstall("wordpress") || s.CanAutoInstall("opencart") || s.CanAutoInstall("nope") {
		t.Error("which apps a package may install")
	}
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		return errors.Join(
			store.InsertAccount(ctx, tx, &store.Account{ID: "carol", Username: "carol", UID: 10010, PackageID: "PFA", PrimaryDomain: "carol.example", Email: "carol@example.net", Status: store.AccountActive}),
			store.InsertDomain(ctx, tx, &store.Domain{ID: "D6", AccountID: "carol", Name: "carol.example", Kind: store.DomainPrimary, DocRoot: "public_html"}),
			store.CreateLogin(ctx, tx, &store.Login{ID: "Lcarol", Username: "carol", Role: store.RoleUser, PasswordHash: "x", AccountID: "carol"}),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
	carol, _ := db.AccountByID(ctx, "carol")
	if id, err := s.AutoInstall(ctx, carol); id != "" || err != nil {
		t.Errorf("a package without an app: %q %v", id, err)
	}
	if _, err := db.W.ExecContext(ctx, `UPDATE packages SET limits = '{"auto_app":"wordpress"}' WHERE id = 'PFA'`); err != nil {
		t.Fatal(err)
	}
	id, err := s.AutoInstall(ctx, carol)
	if err != nil {
		t.Fatal(err)
	}
	auto, _ := store.AppInstallByID(ctx, db.R, id)
	if auto == nil || auto.Recipe != "wordpress" || auto.Folder != "public_html" || auto.URL != "http://carol.example" {
		t.Fatalf("auto install: %+v", auto)
	}
	for range 6000 {
		if i, _ := store.AppInstallByID(ctx, db.R, id); i.Status != store.InstallInstalling {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var carolRun *agentv1.RecipeRunRequest
	for _, r := range fake.RecipeRuns() {
		if r.GetUsername() == "carol" && r.GetArchive() != nil {
			carolRun = r
		}
	}
	if carolRun == nil || !strings.Contains(strings.Join(carolRun.GetSteps()[1].GetArgv(), " "), "--admin_email=carol@example.net") || len(carolRun.GetSteps()[1].GetStdin()) != 24 {
		t.Errorf("auto install run: %v", carolRun)
	}
}

type fakeCron struct {
	mu      sync.Mutex
	added   map[string]string
	removed []string
	err     error
}

func (f *fakeCron) ForApp(_ context.Context, actorID, accountID, schedule, command string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	id := "C" + strconv.Itoa(len(f.added))
	f.added[id] = actorID + " " + accountID + " " + schedule + " " + command
	return id, nil
}

func (f *fakeCron) RemoveForApp(_ context.Context, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeCron) get(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.added[id]
}

func TestManagedInstalls(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.CreateLogin(ctx, tx, &store.Login{ID: "R1", Username: "res1", Role: store.RoleReseller, PasswordHash: "x"}); err != nil {
			return err
		}
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "FA", Name: "FA", Features: []string{FeatureApps}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "PFA", Name: "FA", FeatureListID: "FA", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		for i, u := range []struct{ id, owner string }{{"alice", ""}, {"carol", "R1"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: "PFA", PrimaryDomain: u.id + ".example", Status: store.AccountActive, OwnerID: u.owner}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO app_installs (id, account_id, recipe, folder, url, status, created_at, updated_at) VALUES (?, ?, 'wordpress', 'public_html', ?, 'ok', '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`,
				"I"+u.id, u.id, "https://"+u.id+".example/"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	s, err := NewService(db, rec, plans.NewService(db, rec), jobs.NewQueue(db), agentrpc.NewFake(), box, &stubDBs{db: db})
	if err != nil {
		t.Fatal(err)
	}
	p := func(id, role string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: id, Role: role}, Session: &store.Session{}}
	}
	admin, reseller := p("A1", store.RoleAdmin), p("R1", store.RoleReseller)
	if l, err := s.List(ctx, reseller, "carol"); err != nil || len(l) != 1 {
		t.Fatalf("reseller's own customer: %v %v", l, err)
	}
	if _, err := s.List(ctx, reseller, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reseller saw the admin's account: %v", err)
	}
	if _, err := s.List(ctx, admin, "carol"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("admin reached a reseller's customer here: %v", err)
	}
	for _, c := range []struct {
		p    *auth.Principal
		want string
	}{{admin, "alice"}, {reseller, "carol"}} {
		all, err := s.All(ctx, c.p)
		if err != nil || len(all) != 1 || all[0].Username != c.want || all[0].Name == "" {
			t.Fatalf("%s sees %+v %v", c.p.Login.Role, all, err)
		}
	}
	if _, err := s.All(ctx, &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "alice"}, Session: &store.Session{}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("a customer listed every install: %v", err)
	}
}

type fakeSites struct{ n int }

func (f *fakeSites) EnqueueSite(context.Context, *sql.Tx, string, string) (string, error) {
	f.n++
	return "", nil
}
