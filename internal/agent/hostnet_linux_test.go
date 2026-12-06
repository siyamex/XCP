package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvers(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("writes files owned by root")
	}
	dir := t.TempDir()
	run := filepath.Join(dir, "resolv.conf")
	if err := os.WriteFile(run, []byte("# generated\nnameserver 10.0.0.2\nnameserver 2001:db8::53\nsearch example\n"), 0o644); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	fakeUnits(t, resolvedService)
	h := &HostConfig{ResolvedDir: filepath.Join(dir, "resolved.conf.d"), ResolvRun: run}
	r := h.Resolvers()
	if len(r.Configured) != 0 || strings.Join(r.InUse, ",") != "10.0.0.2,2001:db8::53" {
		t.Fatalf("before: %+v", r)
	}
	for name, bad := range map[string][]string{
		"name":      {"dns.google"},
		"too many":  {"1.1.1.1", "1.0.0.1", "8.8.8.8", "8.8.4.4"},
		"twice":     {"1.1.1.1", "1.1.1.1"},
		"any":       {"0.0.0.0"},
		"injection": {"1.1.1.1\nDNSOverTLS=no"},
		"zone":      {"fe80::1%eth0"},
	} {
		if _, err := h.SetResolvers(context.Background(), bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	changed, err := h.SetResolvers(context.Background(), []string{"1.1.1.1", "2606:4700:4700::1111"})
	if err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "resolved.conf.d", "xcp.conf"))
	if !strings.Contains(string(b), "[Resolve]\nDNS=1.1.1.1 2606:4700:4700::1111\n") {
		t.Errorf("drop-in:\n%s", b)
	}
	if r := h.Resolvers(); strings.Join(r.Configured, ",") != "1.1.1.1,2606:4700:4700::1111" {
		t.Errorf("read back: %+v", r)
	}
	if changed, _ := h.SetResolvers(context.Background(), []string{"1.1.1.1", "2606:4700:4700::1111"}); changed {
		t.Error("the same again changed")
	}
	if changed, err := h.SetResolvers(context.Background(), nil); err != nil || !changed {
		t.Errorf("clear: %v %v", changed, err)
	}
	if r := h.Resolvers(); len(r.Configured) != 0 {
		t.Errorf("after clear: %+v", r)
	}
}
