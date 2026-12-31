package gitdeploy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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

func TestGitDeploy(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, feature string }{{"FG", FeatureGit}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.feature}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte("{}")}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFG"}, {"bob", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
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

	if _, err := s.Create(ctx, c, user("bob"), "bob", CreateInput{Name: "site"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the git feature: %v", err)
	}
	var ve *validate.Error
	for _, in := range []CreateInput{{Name: "../x"}, {Name: "site", Remote: "file:///etc"}, {Name: "site", Branch: "a b"}} {
		if _, err := s.Create(ctx, c, user("alice"), "alice", in); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	r, err := s.Create(ctx, c, user("alice"), "alice", CreateInput{Name: "Site", Remote: "git@github.com:example/site.git"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "site" || r.Branch != "main" || r.Secret == "" || !strings.HasPrefix(r.DeployKey, "ssh-ed25519 ") || r.Path != "~/repositories/site" {
		t.Errorf("created: %+v", r)
	}
	if _, err := s.Create(ctx, c, user("alice"), "alice", CreateInput{Name: "site"}); !errors.As(err, &ve) {
		t.Errorf("the same name: %v", err)
	}
	wait(r.JobID)
	list, _ := s.List(ctx, user("alice"), "alice")
	if len(list) != 1 || list[0].Status != StatusOK || list[0].Commit != "abc1234 first commit" || list[0].Secret != "" {
		t.Errorf("after the clone: %+v", list)
	}
	if !strings.Contains(strings.Join(fake.Calls(), "\n"), "GitRun alice site clone key=true") {
		t.Errorf("calls: %v", fake.Calls())
	}

	// Webhooks.
	body := []byte(`{"ref":"refs/heads/main"}`)
	sign := func(secret string, b []byte) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(b)
		return "sha256=" + hex.EncodeToString(m.Sum(nil))
	}
	h := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	if _, err := s.Webhook(ctx, c, r.ID, h(map[string]string{"X-Hub-Signature-256": sign("wrong", body)}), body); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a bad signature: %v", err)
	}
	if _, err := s.Webhook(ctx, c, r.ID, h(nil), body); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("no signature: %v", err)
	}
	if out, err := s.Webhook(ctx, c, r.ID, h(map[string]string{"X-Hub-Signature-256": sign(r.Secret, body), "X-GitHub-Event": "ping"}), body); err != nil || out != "pong" {
		t.Errorf("ping: %q %v", out, err)
	}
	other := []byte(`{"ref":"refs/heads/dev"}`)
	if out, _ := s.Webhook(ctx, c, r.ID, h(map[string]string{"X-Gitlab-Token": r.Secret}), other); !strings.HasPrefix(out, "skipped") {
		t.Errorf("another branch: %q", out)
	}
	if out, err := s.Webhook(ctx, c, r.ID, h(map[string]string{"X-Hub-Signature-256": sign(r.Secret, body)}), body); err != nil || out != "deploy queued" {
		t.Errorf("push: %q %v", out, err)
	}
	for i := 0; i < 250 && !strings.Contains(strings.Join(fake.Calls(), "\n"), "GitRun alice site deploy"); i++ { // the job runs in the background
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(strings.Join(fake.Calls(), "\n"), "GitRun alice site deploy") {
		t.Errorf("no deploy: %v", fake.Calls())
	}
	// A new secret: the old one stops working.
	nr, err := s.NewSecret(ctx, c, user("alice"), r.ID)
	if err != nil || nr.Secret == r.Secret {
		t.Fatalf("new secret: %+v %v", nr, err)
	}
	if _, err := s.Webhook(ctx, c, r.ID, h(map[string]string{"X-Gitlab-Token": r.Secret}), body); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("the old secret: %v", err)
	}

	// A remote that fails: the status says why.
	bad, err := s.Create(ctx, c, user("alice"), "alice", CreateInput{Name: "broken", Remote: "https://example.com/fail.git"})
	if err != nil {
		t.Fatal(err)
	}
	wait(bad.JobID)
	list, _ = s.List(ctx, user("alice"), "alice")
	for _, x := range list {
		if x.Name == "broken" && (x.Status != StatusFailed || !strings.Contains(x.Detail, "could not read")) {
			t.Errorf("broken: %+v", x)
		}
	}
	if err := s.Delete(ctx, c, user("alice"), bad.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(ctx, user("alice"), "alice"); len(list) != 1 {
		t.Errorf("after delete: %+v", list)
	}
}
