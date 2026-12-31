package wpmanager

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

func TestManager(t *testing.T) {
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
			{ID: "D2", AccountID: "alice", Name: "shop.example", Kind: store.DomainAddon, DocRoot: "domains/shop.example"},
		} {
			if err := store.InsertDomain(ctx, tx, &d); err != nil {
				return err
			}
		}
		return store.InsertAppInstall(ctx, tx, &store.AppInstall{ID: "I1", AccountID: "alice", DomainID: "D1", Recipe: "wordpress", Folder: "public_html", URL: "x", Status: store.InstallOK})
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(db)
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	fake := agentrpc.NewFake()
	fake.AddWordPress("alice", "public_html")
	fake.AddWordPress("alice", "domains/shop.example/blog")
	s := NewService(db, rec, plans.NewService(db, rec), q, fake, box)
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

	if _, err := s.List(ctx, user("bob"), "bob"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	sites, err := s.List(ctx, alice, "alice")
	if err != nil || len(sites) != 2 {
		t.Fatalf("%+v %v", sites, err)
	}
	if sites[0].Domain != "shop.example/blog" || sites[0].Installed || sites[1].Domain != "alice.example" || !sites[1].Installed {
		t.Errorf("sites: %+v", sites)
	}

	var ve *validate.Error
	for _, in := range []ActionInput{
		{Folder: "public_html", Action: "eval"},
		{Folder: "../etc", Action: "maintenance-on"},
		{Folder: "notwp", Action: "maintenance-on"},
		{Folder: "public_html", Action: "search-replace", Params: []string{"--require=x", "https://a.example"}},
		{Folder: "public_html", Action: "reset-password", Params: []string{"admin"}, Password: "short"},
	} {
		if _, err := s.Action(ctx, c, alice, "alice", in); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	for _, in := range []ActionInput{
		{Folder: "public_html", Action: "maintenance-on"},
		{Folder: "public_html", Action: "debug-on"},
		{Folder: "public_html", Action: "harden-on"},
		{Folder: "public_html", Action: "plugins-update"},
		{Folder: "public_html", Action: "auto-core", Params: []string{"true"}},
		{Folder: "public_html", Action: "search-replace", Params: []string{"http://alice.example", "https://alice.example"}},
		{Folder: "public_html", Action: "reset-password", Params: []string{"admin"}, Password: "a new long password"},
	} {
		id, err := s.Action(ctx, c, alice, "alice", in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		j := wait(id)
		if j.Status != jobs.StatusSucceeded {
			t.Fatalf("%s: %+v", in.Action, j)
		}
		if in.Password != "" && (strings.Contains(string(j.Payload), in.Password) || strings.Contains(string(j.Result), in.Password)) {
			t.Error("the job holds the password in the clear")
		}
	}
	d, err := s.Details(ctx, alice, "alice", "public_html")
	if err != nil || !d.Maintenance || !d.Debug || !d.FileEditBlocked || d.PluginUpdates != 0 || d.AutoCore != "true" || d.URL != "https://alice.example" {
		t.Fatalf("details: %+v %v", d, err)
	}
	if _, err := s.Details(ctx, user("bob"), "alice", "public_html"); err == nil {
		t.Error("bob read alice's site")
	}
}
