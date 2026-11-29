package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGlobalPHPIni(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"8.2", "8.3"} {
		for _, d := range []string{"pool.d", "conf.d"} {
			if err := os.MkdirAll(filepath.Join(dir, v, "fpm", d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	svc := &fakeServices{}
	fail := false
	w := &Web{PHPDir: dir, Services: svc, versions: func() []string { return []string{"8.2", "8.3"} }, Check: func(context.Context, []string) error {
		if fail {
			return errors.New("php-fpm8.3 -t: bad")
		}
		return nil
	}}
	ctx := context.Background()

	if got, err := w.GlobalPHPIni("8.3"); err != nil || len(got) != 0 {
		t.Fatalf("nothing yet: %v %v", got, err)
	}
	for name, ini := range map[string]map[string]string{
		"unknown key":     {"open_basedir": "/"},
		"bad value":       {"opcache.enable": "yes"},
		"out of range":    {"opcache.memory_consumption": "99999"},
		"newline":         {"disable_functions": "exec\nauto_prepend_file = /tmp/x"},
		"bad memory":      {"memory_limit": "9G"},
		"injection by =":  {"date.timezone": "UTC = x"},
		"not a function ": {"disable_functions": "exec;system"},
	} {
		if _, err := w.SetGlobalPHPIni(ctx, "8.3", ini); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := w.SetGlobalPHPIni(ctx, "7.4", map[string]string{"expose_php": "Off"}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a version not installed: %v", err)
	}

	ini := map[string]string{"memory_limit": "512M", "disable_functions": "exec, shell_exec,system", "opcache.memory_consumption": "256", "expose_php": "Off"}
	changed, err := w.SetGlobalPHPIni(ctx, "8.3", ini)
	if err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "8.3", "fpm", "conf.d", "99-xcp.ini"))
	if !strings.HasPrefix(string(b), "; Managed by XCP") || !strings.Contains(string(b), "\nmemory_limit = 512M\n") {
		t.Errorf("file:\n%s", b)
	}
	if strings.Join(svc.did, ",") != "reload-or-restart php8.3-fpm.service" {
		t.Errorf("reloaded %v", svc.did)
	}
	if got, _ := w.GlobalPHPIni("8.3"); len(got) != 4 || got["disable_functions"] != "exec, shell_exec,system" {
		t.Errorf("read back: %v", got)
	}
	if got, _ := w.GlobalPHPIni("8.2"); len(got) != 0 {
		t.Errorf("8.2 changed too: %v", got)
	}
	// The same again changes nothing; a failed check puts the old file back.
	if changed, _ := w.SetGlobalPHPIni(ctx, "8.3", ini); changed {
		t.Error("unchanged settings were written again")
	}
	fail = true
	if _, err := w.SetGlobalPHPIni(ctx, "8.3", map[string]string{"expose_php": "On"}); err == nil {
		t.Fatal("a failed check was accepted")
	}
	if got, _ := w.GlobalPHPIni("8.3"); got["expose_php"] != "Off" || len(got) != 4 {
		t.Errorf("after a failed check: %v", got)
	}
	fail = false
	// No settings removes the file.
	if _, err := w.SetGlobalPHPIni(ctx, "8.3", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "8.3", "fpm", "conf.d", "99-xcp.ini")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file left: %v", err)
	}
}
