package webapps

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

// sites stands in for the domains service: its job does nothing.
type sites struct{ q *jobs.Queue }

func (s sites) EnqueueSite(ctx context.Context, tx *sql.Tx, by, accountID string) (string, error) {
	return s.q.EnqueueTx(ctx, tx, "test.site", map[string]string{"account_id": accountID}, jobs.EnqueueOptions{AccountID: accountID, LockKey: "account:" + accountID, CreatedBy: by})
}

func TestApps(t *testing.T) {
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
			{ID: "D2", AccountID: "alice", Name: "api.alice.example", Kind: store.DomainSub, ParentID: "D1", DocRoot: "api"},
			{ID: "D3", AccountID: "alice", Name: "alias.example", Kind: store.DomainAlias, ParentID: "D1"},
			{ID: "D4", AccountID: "bob", Name: "bob.example", Kind: store.DomainPrimary, DocRoot: "public_html"},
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
	s := NewService(db, rec, plans.NewService(db, rec), q, fake, box, sites{q})
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	w.Register("test.site", 1, func(context.Context, *jobs.Job, jobs.Reporter) (any, error) { return nil, nil })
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

	if _, err := s.Overview(ctx, user("bob"), "bob"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the apps feature: %v", err)
	}
	if _, err := s.Overview(ctx, alice, "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	o, err := s.Overview(ctx, alice, "alice")
	if err != nil || len(o.Domains) != 2 || o.Node == "" {
		t.Fatalf("overview: %+v %v", o, err)
	}

	var ve *validate.Error
	for _, in := range []Input{
		{DomainID: "D4", Kind: "node", Root: "a", Entry: "a.js"},
		{DomainID: "D3", Kind: "node", Root: "a", Entry: "a.js"},
		{DomainID: "D1", Kind: "node", Root: "../a", Entry: "a.js"},
		{DomainID: "D1", Kind: "node", Root: "a", Entry: "a.sh"},
		{DomainID: "D1", Kind: "python", Root: "a", Entry: "a"},
		{DomainID: "D1", Kind: "node", Root: "a", Entry: "a.js", Env: map[string]string{"X": "1\n2"}},
	} {
		if _, err := s.Create(ctx, c, alice, "alice", in); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	node, err := s.Create(ctx, c, alice, "alice", Input{DomainID: "D1", Kind: "node", Root: "/apps/web/", Entry: "server.js", Env: map[string]string{"TOKEN": "s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	if node.Port != 20000 || node.Root != "apps/web" || node.Domain != "alice.example" || node.Env["TOKEN"] != "s3cret" {
		t.Errorf("node app: %+v", node)
	}
	wait(node.JobID)
	py, err := s.Create(ctx, c, alice, "alice", Input{DomainID: "D2", Kind: "python", Root: "py", Entry: "app:app"})
	if err != nil || py.Mode != "wsgi" || py.Port != 20001 {
		t.Fatalf("python app: %+v %v", py, err)
	}
	wait(py.JobID)
	if _, err := s.Create(ctx, c, alice, "alice", Input{DomainID: "D1", Kind: "node", Root: "x", Entry: "x.js"}); err == nil {
		t.Error("two apps on one domain")
	}
	// Every apply carries all of the account's apps.
	waitApps := func(n int) {
		for range 6000 {
			if r := fake.Apps("alice"); r != nil && len(r.GetApps()) == n {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("apply with %d apps: %v", n, fake.Apps("alice"))
	}
	waitApps(2)
	if a := fake.Apps("alice").GetApps()[0]; a.GetEnv()["TOKEN"] != "s3cret" || a.GetPort() != 20000 || !a.GetEnabled() {
		t.Errorf("applied: %v", a)
	}
	// The secret is not stored in the clear.
	raw, _ := store.WebAppByID(ctx, db.R, node.ID)
	if strings.Contains(string(raw.EnvEnc), "s3cret") {
		t.Error("environment stored in the clear")
	}
	ports, _ := store.AccountAppPorts(ctx, db.R, "alice")
	if ports["D1"] != 20000 || ports["D2"] != 20001 {
		t.Errorf("ports: %v", ports)
	}

	// Stop, start, update, restart, install, logs.
	job, err := s.SetRunning(ctx, c, alice, node.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	wait(job)
	if fake.Apps("alice").GetApps()[0].GetEnabled() {
		t.Error("stopped app still enabled")
	}
	if err := s.Restart(ctx, c, alice, node.ID); !errors.As(err, new(*apperr.Conflict)) {
		t.Errorf("restart a stopped app: %v", err)
	}
	if _, err := s.Update(ctx, c, alice, node.ID, Input{Kind: "python", Root: "a", Entry: "a:a"}); err == nil {
		t.Error("kind changed")
	}
	u, err := s.Update(ctx, c, alice, py.ID, Input{Mode: "asgi", Root: "py", Entry: "main:app", Env: map[string]string{"A": "b"}})
	if err != nil || u.Mode != "asgi" {
		t.Fatalf("update: %+v %v", u, err)
	}
	wait(u.JobID)
	job, err = s.Install(ctx, c, alice, py.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusSucceeded {
		t.Errorf("install: %+v", j)
	}
	if text, err := s.Logs(ctx, alice, py.ID, 50); err != nil || !strings.Contains(text, "listening") {
		t.Errorf("logs: %q %v", text, err)
	}
	if _, err := s.Logs(ctx, user("bob"), py.ID, 50); err == nil {
		t.Error("bob read alice's logs")
	}

	// Delete: the apply has one app left and the port is free again.
	job, err = s.Delete(ctx, c, alice, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	wait(job)
	waitApps(1)
	if p, _ := store.FreeAppPort(ctx, db.R, 20000, 29999); p != 20000 {
		t.Errorf("free port: %d", p)
	}
	// A Ruby app on the freed domain: the table takes the kind, the overview has the runtime.
	rb, err := s.Create(ctx, c, alice, "alice", Input{DomainID: "D1", Kind: "ruby", Root: "rb", Entry: "config.ru"})
	if err != nil || rb.Mode != "" || rb.Port != 20000 {
		t.Fatalf("ruby app: %+v %v", rb, err)
	}
	wait(rb.JobID)
	if o, _ := s.Overview(ctx, alice, "alice"); o.Ruby == "" {
		t.Error("no ruby runtime in the overview")
	}
	if job, err = s.Delete(ctx, c, alice, rb.ID); err != nil {
		t.Fatal(err)
	}
	wait(job)
	// A container app needs the containers feature; its mode is the image's port.
	ct := Input{DomainID: "D1", Kind: "container", Mode: "8080", Root: "data", Entry: "docker.io/library/nginx:1.27"}
	if _, err := s.Create(ctx, c, alice, "alice", ct); !errors.As(err, new(*apperr.Conflict)) {
		t.Errorf("container without the feature: %v", err)
	}
	if err := store.SaveFeatureList(ctx, db.W, &store.FeatureList{ID: "FA", Name: "FA", Features: []string{FeatureApps, FeatureContainers}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, c, alice, "alice", Input{DomainID: "D1", Kind: "container", Mode: "http", Root: "data", Entry: "docker.io/library/nginx:1.27"}); !errors.As(err, &ve) || ve.Field != "mode" {
		t.Errorf("a port that is not a number: %v", err)
	}
	cn, err := s.Create(ctx, c, alice, "alice", ct)
	if err != nil || cn.Mode != "8080" {
		t.Fatalf("container app: %+v %v", cn, err)
	}
	wait(cn.JobID)
	if o, _ := s.Overview(ctx, alice, "alice"); o.Podman == "" {
		t.Error("no podman in the overview")
	}
	if job, err = s.Delete(ctx, c, alice, cn.ID); err != nil {
		t.Fatal(err)
	}
	wait(job)
	a, _ := db.AccountByID(ctx, "alice")
	if res, err := s.RemoveAccount(ctx, a.Username); err != nil || !strings.Contains(res, "removed 1") {
		t.Errorf("remove: %q %v", res, err)
	}
}
