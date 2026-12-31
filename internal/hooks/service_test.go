package hooks_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/hooks"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

var ctx = context.Background()

func setup(t *testing.T) (*hooks.Service, *agentrpc.Fake, *jobs.Queue, *auth.Principal) {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	fake := agentrpc.NewFake()
	q := jobs.NewQueue(db)
	adm := &auth.Principal{Login: &store.Login{ID: "lg_admin", Username: "root", Role: store.RoleAdmin}, Session: &store.Session{}}
	return hooks.NewService(fake, q, audit.NewRecorder(db)), fake, q, adm
}

func TestPreAnswersWithTheHooksReason(t *testing.T) {
	svc, fake, _, adm := setup(t)
	if err := svc.Pre(ctx, auth.Client{}, adm, "account.create", map[string]any{"username": "alice"}); err != nil {
		t.Fatalf("no hooks: %v", err)
	}
	fake.SetHook("account.create/pre", agent.HookOutcome{Blocked: true, BlockedBy: "10-billing", Message: "no credit left"})
	err := svc.Pre(ctx, auth.Client{}, adm, "account.create", map[string]any{"username": "alice"})
	var c *apperr.Conflict
	if !errors.As(err, &c) || c.Code != "blocked_by_hook" || c.Message != "no credit left" {
		t.Fatalf("a refusal: %v", err)
	}
	// An event the agent does not know is an error, which blocks as well.
	if err := svc.Pre(ctx, auth.Client{}, adm, "account.delete", nil); err == nil {
		t.Error("an unknown event passed")
	}
}

func TestOnlyAdminsListHooks(t *testing.T) {
	svc, _, _, adm := setup(t)
	user := &auth.Principal{Login: &store.Login{Role: store.RoleUser}, Session: &store.Session{}}
	for _, p := range []*auth.Principal{nil, user, {Login: &store.Login{Role: store.RoleReseller}, Session: &store.Session{}}} {
		if _, err := svc.List(ctx, p); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("listed by %v: %v", p, err)
		}
	}
	o, err := svc.List(ctx, adm)
	if err != nil || o.Dir != agent.HooksDir || len(o.Events) != len(agent.HookEvents) || o.Items == nil {
		t.Errorf("overview: %+v %v", o, err)
	}
}

func TestPostQueuesAJob(t *testing.T) {
	svc, _, q, adm := setup(t)
	svc.Post(ctx, adm, "account.create", map[string]any{"username": "alice"})
	js, err := q.List(ctx, jobs.ListFilter{Limit: 10})
	if err != nil || len(js) != 1 || js[0].Kind != hooks.JobPost || js[0].Status != jobs.StatusQueued {
		t.Fatalf("jobs: %+v %v", js, err)
	}
}
