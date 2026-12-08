package accounts

import (
	"errors"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/store"
)

func hookCalls(e *env, phase string) []string {
	var out []string
	for _, c := range e.fake.Calls() {
		if strings.HasPrefix(c, "HookRun ") && strings.Contains(c, "/"+phase+" ") {
			out = append(out, c)
		}
	}
	return out
}

func TestPreHooksCanStopAnAccountAction(t *testing.T) {
	e := newEnv(t)
	e.fake.SetHook("account.create/pre", agent.HookOutcome{Blocked: true, BlockedBy: "10-billing", Message: "no credit left"})
	_, err := e.svc.Create(ctx, client, e.admin, CreateInput{Username: "blocked1", Domain: "blocked1.example", PackageID: e.pkgID, Password: pw})
	if !isConflict(err, "blocked_by_hook") || !strings.Contains(err.Error(), "no credit left") {
		t.Fatalf("a refused create: %v", err)
	}
	if taken, _ := store.UsernameTaken(ctx, e.db.R, "blocked1"); taken {
		t.Error("the account was made although a hook refused")
	}
	// What the hook saw: the account's details, never the password; the refusal is audited.
	calls := hookCalls(e, "pre")
	if len(calls) != 1 || !strings.Contains(calls[0], `"username":"blocked1"`) || !strings.Contains(calls[0], `"actor":"root"`) || strings.Contains(calls[0], pw) {
		t.Errorf("the hook was told: %v", calls)
	}
	if n := countAudit(t, e, "hook.blocked"); n != 1 {
		t.Errorf("hook.blocked audited %d times", n)
	}
	if len(hookCalls(e, "post")) != 0 {
		t.Error("a post-hook ran for an action that did not happen")
	}

	// Allowed again: it is made, and the post-hook follows by a job.
	e.fake.SetHook("account.create/pre", agent.HookOutcome{})
	a := e.create(t, "allowed1", "allowed1.example")
	e.waitStatus(t, a.ID, store.AccountActive)
	waitFor(t, func() bool { return len(hookCalls(e, "post")) == 1 })
	if c := hookCalls(e, "post")[0]; !strings.Contains(c, `"username":"allowed1"`) || !strings.Contains(c, `"id":"`+a.ID+`"`) {
		t.Errorf("the post-hook was told: %s", c)
	}

	// Suspend, unsuspend and terminate each ask first.
	e.fake.SetHook("account.suspend/pre", agent.HookOutcome{Blocked: true, BlockedBy: "10-abuse", Message: "under review"})
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, "late payment"); !isConflict(err, "blocked_by_hook") {
		t.Fatalf("a refused suspend: %v", err)
	}
	if got, _ := e.svc.Get(ctx, e.admin, a.ID); got.Status != store.AccountActive {
		t.Errorf("the account is %s after a refused suspend", got.Status)
	}
	e.fake.SetHook("account.suspend/pre", agent.HookOutcome{})
	if _, err := e.svc.Suspend(ctx, client, e.admin, a.ID, "late payment"); err != nil {
		t.Fatal(err)
	}
	if c := hookCalls(e, "pre"); !strings.Contains(c[len(c)-1], `"reason":"late payment"`) {
		t.Errorf("the suspend hook was not told why: %v", c)
	}
	e.waitStatus(t, a.ID, store.AccountSuspended)
	e.fake.SetHook("account.unsuspend/pre", agent.HookOutcome{Blocked: true, Message: "not yet"})
	if _, err := e.svc.Unsuspend(ctx, client, e.admin, a.ID); !isConflict(err, "blocked_by_hook") {
		t.Fatalf("a refused unsuspend: %v", err)
	}
	e.fake.SetHook("account.terminate/pre", agent.HookOutcome{Blocked: true, Message: "has an open invoice"})
	// A wrong confirmation is not an attempt: the hook is not asked.
	before := len(hookCalls(e, "pre"))
	if _, err := e.svc.Terminate(ctx, client, e.admin, a.ID, "wrong"); err == nil || errors.Is(err, errBlocked) || len(hookCalls(e, "pre")) != before {
		t.Errorf("a wrong confirmation: %v (hooks %d, was %d)", err, len(hookCalls(e, "pre")), before)
	}
	if _, err := e.svc.Terminate(ctx, client, e.admin, a.ID, "allowed1"); !isConflict(err, "blocked_by_hook") || !strings.Contains(err.Error(), "open invoice") {
		t.Fatalf("a refused terminate: %v", err)
	}
	e.fake.SetHook("account.terminate/pre", agent.HookOutcome{})
	if _, err := e.svc.Terminate(ctx, client, e.admin, a.ID, "allowed1"); err != nil {
		t.Fatal(err)
	}
}

var errBlocked = errors.New("blocked")

func countAudit(t *testing.T, e *env, action string) int {
	t.Helper()
	es, err := e.rec.List(ctx, audit.Filter{Action: action, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return len(es)
}
