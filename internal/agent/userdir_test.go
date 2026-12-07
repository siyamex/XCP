package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserDirRendering(t *testing.T) {
	w := testWeb()
	s := demoSite()
	if got := string(render(vhostTmpl, w.data(s, false))); strings.Contains(got, "UserDir") {
		t.Fatalf("~user off still renders UserDir:\n%s", got)
	}
	s.UserDir = true
	got := string(render(vhostTmpl, w.data(s, false)))
	if !strings.Contains(got, "<IfModule mod_userdir.c>\n    UserDir enabled demo1\n</IfModule>") {
		t.Errorf("no UserDir enabled:\n%s", got)
	}
	if n := strings.Count(got, "        UserDir disabled\n"); n != strings.Count(got, "<VirtualHost ") || n == 0 {
		t.Errorf("UserDir disabled %d times for %d vhosts", n, strings.Count(got, "<VirtualHost "))
	}
	wild := string(render(vhostTmpl, w.data(s, true)))
	if strings.Contains(wild, "UserDir enabled") || !strings.Contains(wild, "UserDir disabled") {
		t.Errorf("wildcard file:\n%s", wild)
	}

	for name, change := range map[string]func(*Site){
		"suspended":             func(s *Site) { s.Suspended = true },
		"protected folder":      func(s *Site) { s.Vhosts[0].Web.ProtectedDirs = []ProtectedDir{{Path: "/private"}} },
		"blocked addresses":     func(s *Site) { s.Vhosts[0].Web.Blocked = []string{"192.0.2.1"} },
		"a site in maintenance": func(s *Site) { s.Vhosts[0].Web.Maintenance = Maintenance{Enabled: true} },
		"protected subdomain in public_html": func(s *Site) {
			s.Vhosts = append(s.Vhosts, Vhost{Name: "blog.demo1.example", DocRoot: "public_html/blog", Web: WebOptions{ProtectedDirs: []ProtectedDir{{Path: "/private"}}}})
		},
	} {
		c := demoSite()
		c.UserDir = true
		change(&c)
		if d := w.data(c, false); d.UserDirUser != "" {
			t.Errorf("%s: ~user still on", name)
		}
	}
	// A protected addon domain outside public_html does not matter.
	c := demoSite()
	c.UserDir = true
	c.Vhosts[1].Web.ProtectedDirs = []ProtectedDir{{Path: "/admin"}}
	if d := w.data(c, false); d.UserDirUser != "demo1" {
		t.Error("a protected addon domain turned ~user off")
	}
}

func TestSetUserDir(t *testing.T) {
	dir := t.TempDir()
	vhosts := filepath.Join(dir, "vhosts")
	if err := os.Mkdir(vhosts, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &fakeServices{}
	fail := false
	w := &Web{VhostDir: vhosts, HomesRoot: "/home", Services: svc, versions: func() []string { return nil }, Check: func(context.Context, []string) error {
		if fail {
			return errors.New("apachectl -t: bad")
		}
		return nil
	}}
	ctx := context.Background()
	if changed, err := w.SetUserDir(ctx, true); err != nil || !changed {
		t.Fatalf("on: %v %v", changed, err)
	}
	conf, _ := os.ReadFile(filepath.Join(dir, UserDirConf))
	host, _ := os.ReadFile(filepath.Join(dir, UserDirHostConf))
	for _, want := range []string{"LoadModule userdir_module", "UserDir disabled\n", `<Directory "/home/*/public_html">`, "Options SymLinksIfOwnerMatch", "php[0-9]*|phtml"} {
		if !strings.Contains(string(conf), want) {
			t.Errorf("userdir.conf lacks %q:\n%s", want, conf)
		}
	}
	if !strings.Contains(string(host), "Require all denied") || strings.Contains(string(host), "LoadModule") {
		t.Errorf("userdir-host.conf:\n%s", host)
	}
	if strings.Join(svc.did, ",") != "reload-or-restart apache2.service" {
		t.Errorf("reloaded %v", svc.did)
	}
	fail = true
	if _, err := w.SetUserDir(ctx, false); err == nil {
		t.Fatal("a failed check was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, UserDirConf)); err != nil {
		t.Errorf("the old file was not put back: %v", err)
	}
	fail = false
	if _, err := w.SetUserDir(ctx, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{UserDirConf, UserDirHostConf} {
		if _, err := os.Stat(filepath.Join(dir, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left: %v", f, err)
		}
	}
}
