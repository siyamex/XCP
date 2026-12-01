//go:build linux

package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestApplyApps(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("writes files owned by root")
	}
	units, envs := t.TempDir(), t.TempDir()
	m := &fakeManager{fail: "no such unit"}
	a := &Accounts{HomesRoot: "/home", UnitDir: units, AppEnvDir: envs, Services: m, SkipUserCheck: true}
	ctx := context.Background()
	one := App{ID: "A1", Kind: AppKindNode, Root: "web", Entry: "app.js", Port: 20001, Env: map[string]string{"K": "v"}, Enabled: true}
	two := App{ID: "B2", Kind: AppKindPython, Mode: AppModeWSGI, Root: "py", Entry: "app:app", Port: 20002}
	// A unit of another account must stay.
	if err := os.WriteFile(filepath.Join(units, "xcp-app-bob-z9.service"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.ApplyApps(ctx, AppsState{Username: "alice", Apps: []App{one, two}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon-reload ", "enable xcp-app-alice-a1.service", "restart xcp-app-alice-a1.service", "stop xcp-app-alice-b2.service", "disable xcp-app-alice-b2.service"} {
		if !slices.Contains(m.calls, want) {
			t.Errorf("no %q in %v", want, m.calls)
		}
	}
	env, err := os.ReadFile(filepath.Join(envs, "alice-a1.env"))
	if fi, _ := os.Stat(filepath.Join(envs, "alice-a1.env")); err != nil || !strings.Contains(string(env), `K="v"`) || fi.Mode().Perm() != 0o600 {
		t.Fatalf("env file: %q %v", env, err)
	}

	// Same again: nothing changed, so a start, not a restart, and no reload.
	m.calls = nil
	if err := a.ApplyApps(ctx, AppsState{Username: "alice", Apps: []App{one, two}}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(m.calls, "daemon-reload ") || !slices.Contains(m.calls, "start xcp-app-alice-a1.service") {
		t.Errorf("unchanged apply: %v", m.calls)
	}

	// Suspended: everything stops. Then two is dropped: its unit and env go.
	m.calls = nil
	if err := a.ApplyApps(ctx, AppsState{Username: "alice", Apps: []App{one, two}, Suspended: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.calls, "stop xcp-app-alice-a1.service") {
		t.Errorf("suspended: %v", m.calls)
	}
	if err := a.ApplyApps(ctx, AppsState{Username: "alice", Apps: []App{one}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(units, "xcp-app-alice-b2.service")); !os.IsNotExist(err) {
		t.Error("the dropped app's unit stays")
	}
	if _, err := os.Stat(filepath.Join(units, "xcp-app-bob-z9.service")); err != nil {
		t.Error("another account's unit went")
	}
	if n, err := a.RemoveApps(ctx, "alice"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if left, _ := filepath.Glob(filepath.Join(units, "xcp-app-alice-*")); len(left) != 0 {
		t.Fatal(left)
	}
}
