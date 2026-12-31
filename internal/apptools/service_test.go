package apptools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func TestRun(t *testing.T) {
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
			a := &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}
			if err := store.InsertAccount(ctx, tx, a); err != nil {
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
	s := NewService(db, rec, plans.NewService(db, rec), q, agentrpc.NewFake())
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()

	user := func(id string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "L" + id, Role: store.RoleUser, AccountID: id}, Session: &store.Session{}}
	}
	c := auth.Client{}
	if _, err := s.Run(ctx, c, user("bob"), "bob", Input{Tool: "composer", Action: "install"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the apps feature: %v", err)
	}
	if _, err := s.Run(ctx, c, user("alice"), "bob", Input{Tool: "composer", Action: "install"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another's account: %v", err)
	}
	var ve *validate.Error
	for _, in := range []Input{{Tool: "composer", Action: "exec"}, {Tool: "npm", Action: "install"}, {Tool: "wp", Action: "version", Folder: "../bob"}, {Tool: "wp", Action: "version", Folder: "/etc"}} {
		if _, err := s.Run(ctx, c, user("alice"), "alice", in); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	id, err := s.Run(ctx, c, user("alice"), "alice", Input{Tool: "composer", Action: "install", Folder: "public_html"})
	if err != nil {
		t.Fatal(err)
	}
	var j *jobs.Job
	for range 6000 {
		if j, _ = q.Get(ctx, id); j != nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var res Result
	if err := json.Unmarshal(j.Result, &res); err != nil || j.Status != jobs.StatusSucceeded || res.ExitCode != 0 || res.Output != "composer install: done\n" {
		t.Errorf("job: %s %s %+v", j.Status, j.Result, res)
	}
	if acts := Actions(); len(acts["wp"]) < 5 || acts["composer"][0] != "dump-autoload" {
		t.Errorf("actions: %v", acts)
	}
}
