package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNTPServersAndTimedatectl(t *testing.T) {
	if err := CheckNTPServers([]string{"ntp.ubuntu.com", "time.cloudflare.com", "192.0.2.123"}); err != nil {
		t.Error(err)
	}
	for _, bad := range [][]string{{"a b"}, {"ntp.example\nFallbackNTP=x"}, {"a", "b", "c", "d", "e"}, {"-x"}} {
		if err := CheckNTPServers(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	m := keyValues("Timezone=Europe/Berlin\nNTP=yes\nNTPSynchronized=no\nNTPMessage={ Leap=0, Mode=4 }\n")
	if m["NTP"] != "yes" || m["NTPSynchronized"] != "no" || m["Timezone"] != "Europe/Berlin" || m["NTPMessage"] != "{ Leap=0, Mode=4 }" {
		t.Errorf("%v", m)
	}
}

// fakeUnits makes these services look installed for the test.
func fakeUnits(t *testing.T, units ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, u := range units {
		if err := os.WriteFile(filepath.Join(dir, u), nil, 0o600); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
	}
	old := systemUnitDirs
	systemUnitDirs = []string{dir}
	t.Cleanup(func() { systemUnitDirs = old })
}

// A server without systemd-resolved or systemd-timesyncd (a minimal image)
// refuses to set them, says so, and writes nothing.
func TestResolversAndTimeNeedTheirServices(t *testing.T) {
	fakeUnits(t) // none
	dir := t.TempDir()
	h := &HostConfig{ResolvedDir: filepath.Join(dir, "resolved.conf.d"), TimesyncdDir: filepath.Join(dir, "timesyncd.conf.d")}
	if _, err := h.SetResolvers(context.Background(), []string{"1.1.1.1"}); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("resolvers: %v", err)
	}
	if _, err := h.SetTimeSync(context.Background(), true, []string{"time.cloudflare.com"}); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("time: %v", err)
	}
	for _, d := range []string{h.ResolvedDir, h.TimesyncdDir} {
		if _, err := os.Stat(d); err == nil {
			t.Errorf("%s was made for a service that is not there", d)
		}
	}
	// Going back to the system's own resolvers needs no service.
	if _, err := h.SetResolvers(context.Background(), nil); err != nil {
		t.Errorf("clearing: %v", err)
	}
	if unitInstalled("nope.service") {
		t.Error("an unknown unit is installed")
	}
}
