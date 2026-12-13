package accounts

import (
	"testing"

	"github.com/siyamex/XCP/internal/store"
)

func TestDemoMode(t *testing.T) {
	e := newEnv(t)
	a := e.create(t, "showcase", "show.example")
	e.waitStatus(t, a.ID, store.AccountActive)
	if e.svc.IsDemo(ctx, a.ID) || a.Demo {
		t.Fatal("a new account is a demo account")
	}
	v, err := e.svc.SetDemo(ctx, client, e.admin, a.ID, true)
	if err != nil || !v.Demo || !e.svc.IsDemo(ctx, a.ID) {
		t.Fatalf("on: %+v %v", v, err)
	}
	if g, _ := e.svc.Get(ctx, e.admin, a.ID); !g.Demo {
		t.Errorf("the account page does not show it: %+v", g)
	}
	if e.svc.IsDemo(ctx, "nope") {
		t.Error("an unknown account is a demo account")
	}
	if _, err := e.svc.SetDemo(ctx, client, e.admin, "nope", true); err == nil {
		t.Error("an unknown account was changed")
	}
	// A reseller cannot touch the admin's account.
	r := e.reseller(t, "reseller1", store.ResellerLimits{})
	if _, err := e.svc.SetDemo(ctx, client, r, a.ID, false); err == nil {
		t.Error("a reseller changed the admin's account")
	}
	if v, err := e.svc.SetDemo(ctx, client, e.admin, a.ID, false); err != nil || v.Demo || e.svc.IsDemo(ctx, a.ID) {
		t.Errorf("off: %+v %v", v, err)
	}
}
