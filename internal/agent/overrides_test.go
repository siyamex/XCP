package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingServices struct {
	fakeServices
	fail bool
}

func (f *failingServices) Do(ctx context.Context, unit string, a Action) error {
	if f.fail {
		f.did = append(f.did, "failed "+string(a)+" "+unit)
		return errors.New("unit failed")
	}
	return f.fakeServices.Do(ctx, unit, a)
}

func overridesEnv(t *testing.T) (*Overrides, *failingServices, string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"/etc/ssh/sshd_config.d", "/etc/dovecot/xcp", "/etc/php/8.3/fpm/conf.d"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	svc := &failingServices{}
	return &Overrides{Root: root, Services: svc, Versions: func() []string { return []string{"8.3", "8.4"} }}, svc, root
}

func TestOverrideTargetsAndList(t *testing.T) {
	o, _, _ := overridesEnv(t)
	var ids []string
	for _, i := range o.List() {
		ids = append(ids, i.ID)
		if i.ID == "php-8.4" && i.Installed {
			t.Error("a PHP version with no folder is installed")
		}
		if i.ID == "sshd" && (!i.Installed || i.Size != 0 || i.Path != "/etc/ssh/sshd_config.d/99-xcp-custom.conf") {
			t.Errorf("%+v", i)
		}
	}
	if strings.Join(ids, " ") != "sshd dovecot php-8.3 php-8.4" {
		t.Errorf("%v", ids)
	}
	for _, id := range []string{"", "root", "../x", "php-8.3/../../x", "apache"} {
		if _, err := o.Get(id); err == nil {
			t.Errorf("%q is a target", id)
		}
	}
}

func TestSetOverride(t *testing.T) {
	o, svc, root := overridesEnv(t)
	ctx := context.Background()
	file := filepath.Join(root, "/etc/ssh/sshd_config.d/99-xcp-custom.conf")
	checked := 0
	o.Check = func(context.Context, OverrideTarget) error { checked++; return nil }

	if changed, err := o.Set(ctx, "sshd", "ClientAliveInterval 60\r\nClientAliveCountMax 3\r\n"); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	b, _ := os.ReadFile(file)
	if string(b) != "# Managed by XCP: the admin's SSH overrides (ADM-SRV-11). Settings XCP manages itself win over these.\nClientAliveInterval 60\nClientAliveCountMax 3\n" {
		t.Errorf("file: %q", b)
	}
	if got, _ := o.Get("sshd"); got != "ClientAliveInterval 60\nClientAliveCountMax 3" {
		t.Errorf("read back: %q", got)
	}
	if checked != 1 || len(svc.did) != 1 || svc.did[0] != "reload-or-restart ssh.service" {
		t.Errorf("checked %d, did %v", checked, svc.did)
	}
	// The same again: nothing is checked or reloaded.
	if changed, err := o.Set(ctx, "sshd", "ClientAliveInterval 60\nClientAliveCountMax 3"); err != nil || changed || checked != 1 || len(svc.did) != 1 {
		t.Errorf("the same: %v %v %d %v", changed, err, checked, svc.did)
	}
	if list := o.List(); list[0].Size == 0 {
		t.Errorf("size: %+v", list[0])
	}

	// A check that fails puts the old file back.
	o.Check = func(context.Context, OverrideTarget) error {
		return errors.New("line 3: Bad configuration option: Foo")
	}
	_, err := o.Set(ctx, "sshd", "Foo bar")
	var vf *ValidationFailedError
	if !errors.As(err, &vf) || !strings.Contains(vf.Output, "Bad configuration option") {
		t.Fatalf("%v", err)
	}
	if got, _ := o.Get("sshd"); got != "ClientAliveInterval 60\nClientAliveCountMax 3" {
		t.Errorf("not restored: %q", got)
	}
	// A new file that fails is removed again.
	if _, err := o.Set(ctx, "dovecot", "bad"); !errors.As(err, &vf) {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "/etc/dovecot/xcp/99-xcp-custom.conf")); !os.IsNotExist(err) {
		t.Error("a refused file stayed")
	}
	// A reload that fails puts it back too, and the service is reloaded again.
	o.Check = func(context.Context, OverrideTarget) error { return nil }
	svc.fail = true
	svc.did = nil
	if _, err := o.Set(ctx, "sshd", "ClientAliveInterval 10"); !errors.As(err, &vf) {
		t.Fatalf("%v", err)
	}
	svc.fail = false
	if got, _ := o.Get("sshd"); got != "ClientAliveInterval 60\nClientAliveCountMax 3" {
		t.Errorf("after a failed reload: %q", got)
	}
	// Removing.
	if changed, err := o.Set(ctx, "sshd", "  \n"); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("the file is still there")
	}
	if changed, err := o.Set(ctx, "sshd", ""); err != nil || changed {
		t.Errorf("removing nothing: %v %v", changed, err)
	}
}

func TestSetOverrideRefuses(t *testing.T) {
	o, _, _ := overridesEnv(t)
	ctx := context.Background()
	o.Check = func(context.Context, OverrideTarget) error { return nil }
	for name, s := range map[string]string{"control": "a\x00b", "invalid utf8": "a\xffb", "long": strings.Repeat("x", MaxOverride+1)} {
		if _, err := o.Set(ctx, "sshd", s); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := o.Set(ctx, "nginx", "x"); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("unknown: %v", err)
	}
	// A service that is not installed.
	if _, err := o.Set(ctx, "php-8.4", "memory_limit=1G"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("not installed: %v", err)
	}
	if _, err := o.Get("php-8.4"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("get, not installed: %v", err)
	}
	// A PHP override has its own comment and unit.
	if changed, err := o.Set(ctx, "php-8.3", "memory_limit = 512M"); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	if got, _ := o.Get("php-8.3"); got != "memory_limit = 512M" {
		t.Errorf("%q", got)
	}
}

func TestPHPIniError(t *testing.T) {
	out := "PHP:  syntax error, unexpected '=' in /etc/php/8.3/fpm/conf.d/99.ini on line 1\n[07-Dec] NOTICE: test is successful\n"
	if got := phpIniError(out); !strings.HasPrefix(got, "PHP:") {
		t.Fatalf("got %q", got)
	}
	if got := phpIniError("[07-Dec] NOTICE: test is successful\n"); got != "" {
		t.Fatalf("clean output gave %q", got)
	}
}
