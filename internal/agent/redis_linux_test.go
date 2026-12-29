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

func TestRedisApply(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("writes files owned by root")
	}
	units, confs := t.TempDir(), t.TempDir()
	m := &fakeManager{fail: "no such unit"}
	a := &Accounts{HomesRoot: "/home", UnitDir: units, RedisConfDir: confs, Services: m, SkipUserCheck: true}
	ctx := context.Background()
	if err := a.RedisApply(ctx, "alice", true, 4, false); err == nil {
		t.Error("4 MB accepted")
	}
	if err := a.RedisApply(ctx, "alice", true, 64, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon-reload ", "enable xcp-redis-alice.service", "restart xcp-redis-alice.service"} {
		if !slices.Contains(m.calls, want) {
			t.Errorf("no %q in %v", want, m.calls)
		}
	}
	b, _ := os.ReadFile(filepath.Join(confs, "alice.conf"))
	if !strings.Contains(string(b), "maxmemory 64mb") {
		t.Fatalf("conf: %s", b)
	}
	m.calls = nil
	if err := a.RedisApply(ctx, "alice", true, 64, false); err != nil || slices.Contains(m.calls, "restart xcp-redis-alice.service") || !slices.Contains(m.calls, "start xcp-redis-alice.service") {
		t.Fatalf("unchanged: %v %v", m.calls, err)
	}
	m.calls = nil
	if err := a.RedisApply(ctx, "alice", true, 64, true); err != nil || !slices.Contains(m.calls, "stop xcp-redis-alice.service") {
		t.Fatalf("suspended: %v %v", m.calls, err)
	}
	m.calls = nil
	if err := a.RedisApply(ctx, "alice", false, 0, false); err != nil || !slices.Contains(m.calls, "stop xcp-redis-alice.service") {
		t.Fatalf("off: %v %v", m.calls, err)
	}
	if err := a.RedisRemove(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(units, "xcp-redis-alice.service")); !os.IsNotExist(err) {
		t.Error("the unit stays")
	}
}

func TestCacheEngineSwitch(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("writes files owned by root")
	}
	units, confs := t.TempDir(), t.TempDir()
	m := &fakeManager{fail: "no such unit"}
	a := &Accounts{HomesRoot: "/home", UnitDir: units, RedisConfDir: confs, Services: m, SkipUserCheck: true}
	ctx := context.Background()
	if err := a.RedisApply(ctx, "alice", true, 64, false); err != nil {
		t.Fatal(err)
	}
	if err := a.MemcachedApply(ctx, "alice", true, 64, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(units, "xcp-redis-alice.service")); !os.IsNotExist(err) {
		t.Error("Redis stays beside Memcached")
	}
	if !slices.Contains(m.calls, "restart xcp-memcached-alice.service") {
		t.Errorf("%v", m.calls)
	}
	if err := a.RedisApply(ctx, "alice", true, 64, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(units, "xcp-memcached-alice.service")); !os.IsNotExist(err) {
		t.Error("Memcached stays beside Redis")
	}
}
