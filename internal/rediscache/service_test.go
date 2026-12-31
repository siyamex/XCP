package rediscache

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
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

func TestRedis(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, feature string }{{"FR", FeatureRedis}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.feature}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte("{}")}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFR"}, {"bob", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	q := jobs.NewQueue(db)
	fake := agentrpc.NewFake()
	s := NewService(db, audit.NewRecorder(db), plans.NewService(db, audit.NewRecorder(db)), q, fake, "/home", func(context.Context) int { return 256 })
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	wait := func(id string) {
		for range 6000 {
			if j, _ := q.Get(ctx, id); j != nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
				if j.Status == jobs.StatusFailed {
					t.Fatalf("job: %s", j.Error)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("job did not finish")
	}
	user := func(id string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "L" + id, Role: store.RoleUser, AccountID: id}, Session: &store.Session{}}
	}
	alice, c := user("alice"), auth.Client{}

	if _, err := s.Get(ctx, user("bob"), "bob"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	st, err := s.Get(ctx, alice, "alice")
	if err != nil || st.Enabled || st.MaxMB != 256 || st.Socket != "/home/alice/.redis/redis.sock" {
		t.Fatalf("%+v %v", st, err)
	}
	var ve *validate.Error
	for _, mb := range []int{4, 300} {
		if _, err := s.Set(ctx, c, alice, "alice", SetInput{Enabled: true, MemoryMB: mb}); !errors.As(err, &ve) {
			t.Errorf("%d MB: %v", mb, err)
		}
	}
	st, err = s.Set(ctx, c, alice, "alice", SetInput{Enabled: true, MemoryMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	wait(st.JobID)
	if r := fake.RedisOf("alice"); r == nil || !r.GetEnabled() || r.GetMemoryMb() != 128 {
		t.Fatalf("applied: %v", r)
	}
	if st, _ := s.Get(ctx, alice, "alice"); st.Active != "active" || st.Keys != 3 || st.MemoryMB != 128 {
		t.Errorf("state: %+v", st)
	}
	if err := s.Flush(ctx, c, alice, "alice"); err != nil || !slices.Contains(fake.Calls(), "RedisFlush alice") {
		t.Errorf("flush: %v", err)
	}
	// Memcached instead (ADR-0240): the engine is kept, the socket is its own, flush goes to it.
	if _, err := s.Set(ctx, c, alice, "alice", SetInput{Enabled: true, MemoryMB: 64, Engine: "mongodb"}); !errors.As(err, &ve) {
		t.Errorf("engine: %v", err)
	}
	if st, err = s.Set(ctx, c, alice, "alice", SetInput{Enabled: true, MemoryMB: 64, Engine: EngineMemcached}); err != nil || st.Socket != "/home/alice/.memcached/memcached.sock" {
		t.Fatalf("%+v %v", st, err)
	}
	wait(st.JobID)
	if r := fake.RedisOf("alice"); r.GetEngine() != EngineMemcached || r.GetMemoryMb() != 64 {
		t.Fatalf("applied: %v", r)
	}
	if st, _ := s.Get(ctx, alice, "alice"); st.Active != "active" || st.Engine != EngineMemcached {
		t.Errorf("state: %+v", st)
	}
	if st, _ = s.Set(ctx, c, alice, "alice", SetInput{Enabled: true, MemoryMB: 96}); st.Engine != EngineMemcached {
		t.Errorf("engine not kept: %+v", st)
	}
	wait(st.JobID)
	if err := s.Flush(ctx, c, alice, "alice"); err != nil || !slices.Contains(fake.Calls(), "RedisFlush alice memcached") {
		t.Errorf("flush: %v", err)
	}
	a, _ := db.AccountByID(ctx, "alice")
	a.Status = store.AccountSuspended
	if _, err := s.Apply(ctx, a); err != nil || !fake.RedisOf("alice").GetSuspended() {
		t.Errorf("suspended: %v %v", err, fake.RedisOf("alice"))
	}
	st, _ = s.Set(ctx, c, alice, "alice", SetInput{Enabled: false})
	if st.JobID != "" {
		wait(st.JobID)
	}
	if _, err := s.RemoveAccount(ctx, "alice"); err != nil || fake.RedisOf("alice") != nil {
		t.Errorf("remove: %v", err)
	}
}
