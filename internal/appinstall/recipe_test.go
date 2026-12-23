package appinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
)

func TestRecipesLoad(t *testing.T) {
	rs, err := LoadRecipes()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rs {
		found = found || (r.ID == "wordpress" && r.CanUpdate)
	}
	if !found {
		t.Fatalf("recipes: %+v", rs)
	}
}

func TestRecipeChecks(t *testing.T) {
	base := func() Recipe {
		return Recipe{
			ID: "x", Name: "X", Version: "1", Category: "Test",
			Archive: Archive{URL: "https://example.com/x.tar.gz", SHA256: strings.Repeat("a", 64)},
			Inputs:  []Input{{Name: "title", Label: "T", Pattern: "^.{1,9}$"}, {Name: "pw", Label: "P", Secret: true}},
			Install: []Step{{Argv: []string{"wp", "--title={{title}}"}, Stdin: "{{pw}}"}},
		}
	}
	r := base()
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(r *Recipe){
		"secret on the command line": func(r *Recipe) { r.Install[0].Argv = []string{"wp", "--pass={{pw}}"} },
		"db password on the line":    func(r *Recipe) { r.Install[0].Argv = []string{"wp", "--dbpass={{db.password}}"} },
		"whole argument":             func(r *Recipe) { r.Install[0].Argv = []string{"wp", "{{title}}"} },
		"unknown value":              func(r *Recipe) { r.Install[0].Argv = []string{"wp", "--x={{nope}}"} },
		"tool":                       func(r *Recipe) { r.Install[0].Argv = []string{"bash", "-c", "x"} },
		"a dollar first":             func(r *Recipe) { r.Install[0].Argv = []string{"php", "-r", "$p = 1;"} },
		"unanchored pattern":         func(r *Recipe) { r.Inputs[0].Pattern = ".*" },
		"http archive":               func(r *Recipe) { r.Archive.URL = "http://example.com/x.tar.gz" },
		"no steps":                   func(r *Recipe) { r.Install = nil },
		"input named db":             func(r *Recipe) { r.Inputs[0].Name = "dbx" },
		"clone steps, not cloneable": func(r *Recipe) { r.Clone = []Step{{Argv: []string{"wp", "x"}}} },
		"a database, no clone steps": func(r *Recipe) { r.Database, r.Cloneable = "mysql", true },
		"secret clone step":          func(r *Recipe) { r.Cloneable, r.Clone = true, []Step{{Argv: []string{"wp", "--p={{db.password}}"}}} },
		"a file path with a value": func(r *Recipe) {
			r.Install = []Step{{Write: &FileWrite{Path: "{{title}}", Content: "x", Mode: "0600"}}}
		},
		"a file and a command": func(r *Recipe) {
			r.Install = []Step{{Argv: []string{"php"}, Write: &FileWrite{Path: "a.php", Content: "x", Mode: "0600"}}}
		},
		"a file mode of 0777":      func(r *Recipe) { r.Install = []Step{{Write: &FileWrite{Path: "a.php", Content: "x", Mode: "0777"}}} },
		"a file out of the folder": func(r *Recipe) { r.Install = []Step{{Write: &FileWrite{Path: "../a.php", Content: "x", Mode: "0600"}}} },
		"an unknown value in a file": func(r *Recipe) {
			r.Install = []Step{{Write: &FileWrite{Path: "a.php", Content: "{{nope}}", Mode: "0600"}}}
		},
		"php_min that is no version": func(r *Recipe) { r.PHPMin = "eight" },
	} {
		r := base()
		change(&r)
		if r.check() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestInputsAndFill(t *testing.T) {
	rs, _ := LoadRecipes()
	var wp *Recipe
	for _, r := range rs {
		if r.ID == "wordpress" {
			wp = r
		}
	}
	vals, field, err := wp.checkInputs(map[string]string{"admin_password": "long enough pw", "admin_email": "me@example.com"})
	if err != nil || vals["title"] != "My WordPress site" || vals["admin_user"] != "admin" {
		t.Fatalf("%v %s %v", vals, field, err)
	}
	for in, want := range map[string]map[string]string{
		"admin_password": {"admin_password": "short", "admin_email": "me@example.com"},
		"admin_email":    {"admin_password": "long enough pw", "admin_email": "not an email"},
		"admin_user":     {"admin_password": "long enough pw", "admin_email": "me@example.com", "admin_user": "a b"},
		"title":          {"admin_password": "long enough pw", "admin_email": "me@example.com", "title": "line\nbreak"},
		"extra":          {"admin_password": "long enough pw", "admin_email": "me@example.com", "extra": "x"},
	} {
		if _, f, err := wp.checkInputs(want); err == nil || f != in {
			t.Errorf("%s: field %q err %v", in, f, err)
		}
	}
	if _, f, err := wp.checkInputs(map[string]string{"admin_password": "long enough pw", "admin_email": "a${x}@example.com"}); err == nil || f != "admin_email" {
		t.Errorf("an address that PHP would read inside a string: %q %v", f, err) // valid email, but recipes put it in PHP code
	}
	vals["db.name"], vals["db.user"], vals["db.password"], vals["url"] = "alice_wp", "alice_wp", "dbsecret", "https://alice.example"
	steps := fill(wp.Install, vals)
	line := strings.Join(steps[0].Argv, " ") + " " + strings.Join(steps[1].Argv, " ")
	if !strings.Contains(line, "--dbname=alice_wp") || !strings.Contains(line, "--url=https://alice.example") || strings.Contains(line, "dbsecret") || strings.Contains(line, "long enough") {
		t.Fatalf("argv: %s", line)
	}
	if steps[0].Stdin != "dbsecret" || steps[1].Stdin != "long enough pw" {
		t.Fatalf("stdin: %q %q", steps[0].Stdin, steps[1].Stdin)
	}
}

func TestAFileStepMayHoldSecrets(t *testing.T) {
	r := Recipe{
		ID: "x", Name: "X", Version: "1", Category: "Test", Database: "mysql",
		Archive: Archive{URL: "https://example.com/x.tar.gz", SHA256: strings.Repeat("a", 64)},
		Inputs:  []Input{{Name: "pw", Label: "P", Secret: true}},
		Install: []Step{{Write: &FileWrite{Path: "config/db.php", Content: "<?php $pw='{{db.password}}'; $admin='{{pw}}';", Mode: "0600"}}},
	}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	got := fill(r.Install, map[string]string{"db.password": "dbsecret", "pw": "adminsecret"})
	if len(got) != 1 || got[0].WritePath != "config/db.php" || got[0].WriteMode != 0o600 || !strings.Contains(got[0].WriteContent, "dbsecret") || !strings.Contains(got[0].WriteContent, "adminsecret") {
		t.Errorf("%+v", got)
	}
}

func TestSecretMax(t *testing.T) {
	r := Recipe{
		ID: "x", Name: "X", Version: "1", Category: "Test",
		Archive: Archive{URL: "https://example.com/x.tar.gz", SHA256: strings.Repeat("a", 64)},
		Inputs:  []Input{{Name: "pw", Label: "P", Secret: true, Max: 20}},
		Install: []Step{{Argv: []string{"php", "x.php"}, Stdin: "{{pw}}"}},
	}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.checkInputs(map[string]string{"pw": strings.Repeat("p", 20)}); err != nil {
		t.Error(err)
	}
	if _, f, err := r.checkInputs(map[string]string{"pw": strings.Repeat("p", 21)}); err == nil || f != "pw" {
		t.Errorf("21 characters: %q %v", f, err)
	}
	r.Inputs[0].Max = 5
	if r.check() == nil {
		t.Error("a max below the shortest secret")
	}
}

func TestRecipeCron(t *testing.T) {
	r := Recipe{
		ID: "x", Name: "X", Version: "1", Category: "Test",
		Archive: Archive{URL: "https://example.com/x.tar.gz", SHA256: strings.Repeat("a", 64)},
		Install: []Step{{Argv: []string{"php", "x.php"}}},
		Cron:    &Cron{Schedule: "*/5 * * * *", Argv: []string{"php", "-f", "cron.php"}},
	}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	if got := r.Cron.command("public_html/it's"); got != `cd 'public_html/it'\''s' && php -f cron.php` {
		t.Errorf("command: %s", got)
	}
	for _, bad := range []*Cron{
		{Schedule: "often", Argv: []string{"php", "cron.php"}},
		{Schedule: "* * * * *", Argv: []string{"sh", "cron.sh"}},
		{Schedule: "* * * * *", Argv: []string{"php", "cron.php;", "id"}},
		{Schedule: "* * * * *", Argv: []string{"php", "$(id)"}},
	} {
		r.Cron = bad
		if r.check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	r.Cron, r.Cloneable = &Cron{Schedule: "* * * * *", Argv: []string{"php", "cron.php"}}, true
	if r.check() == nil {
		t.Error("a cloneable app with a cron job")
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		have, want string
		older      bool
	}{{"6.9", "6.10", true}, {"6.10", "6.9", false}, {"7.1.5", "7.1.5", false}, {"7.1", "7.1.1", true}, {"35.0.4", "35.0.10", true}, {"", "1.0", false}, {"1.0-beta", "1.0", false}, {"8.0.1", "7.9", false}} {
		if older(c.have, c.want) != c.older {
			t.Errorf("%q %q", c.have, c.want)
		}
	}
}

func TestPHPAtLeast(t *testing.T) {
	for _, c := range []struct {
		have, want string
		ok         bool
	}{{"8.3", "8.1", true}, {"8.1", "8.1", true}, {"7.4", "8.1", false}, {"", "8.1", true}, {"8.0", "", true}, {"10.0", "8.3", true}} {
		if phpAtLeast(c.have, c.want) != c.ok {
			t.Errorf("%s %s", c.have, c.want)
		}
	}
}

func TestDropInRecipes(t *testing.T) {
	built, err := LoadRecipes()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	good, err := os.ReadFile("recipes/phpmyadmin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	mine := strings.NewReplacer("id: phpmyadmin", "id: mine", "name: phpMyAdmin", "name: Mine").Replace(string(good))
	for name, body := range map[string]string{
		"mine.yaml":       mine,
		"phpmyadmin.yaml": string(good), // id taken
		"broken.yaml":     "id: broken\nbogus: 1\n",
		"wrongname.yaml":  mine,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rs, bad := AddDropIns(built, dir)
	if len(rs) != len(built)+1 || len(bad) != 3 {
		t.Fatalf("recipes %d (built-in %d), skipped %v", len(rs), len(built), bad)
	}
	if rs2, bad := AddDropIns(built, filepath.Join(dir, "none")); len(rs2) != len(built) || bad != nil {
		t.Fatal("a missing folder must add nothing")
	}
}

func TestNeedExtensions(t *testing.T) {
	s := &Service{agent: agentrpc.NewFake()} // the fake's PHP 8.3 has gd and zip loaded, imagick installed but off
	ctx := context.Background()
	ok := &Recipe{Name: "App", PHPExt: []string{"gd", "zip"}}
	if err := s.needExtensions(ctx, "8.3", ok); err != nil {
		t.Fatal(err)
	}
	if err := s.needExtensions(ctx, "8.3", &Recipe{Name: "App"}); err != nil {
		t.Fatal("no extension needed must always pass")
	}
	var c *apperr.Conflict
	if err := s.needExtensions(ctx, "8.3", &Recipe{Name: "App", PHPExt: []string{"gd", "nope"}}); !errors.As(err, &c) || c.Code != "php_extension_missing" || !strings.Contains(c.Message, "nope") || strings.Contains(c.Message, "gd,") {
		t.Fatalf("%v", err)
	}
	if err := s.needExtensions(ctx, "8.3", &Recipe{Name: "App", PHPExt: []string{"imagick"}}); !errors.As(err, &c) || c.Code != "php_extension_off" {
		t.Fatalf("%v", err)
	}
	if err := (&Recipe{}).check(); err == nil {
		t.Fatal("an empty recipe passed")
	}
	bad := func() Recipe {
		r := Recipe{ID: "x", Name: "X", Version: "1", Category: "T", Archive: Archive{URL: "https://example.com/x.zip", SHA256: strings.Repeat("a", 64)}, Install: []Step{{Write: &FileWrite{Path: "a", Content: "b", Mode: "0644"}}}}
		return r
	}
	good := bad()
	if err := good.check(); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"G D", "../x", "", "1gd"} {
		r := bad()
		r.PHPExt = []string{e}
		if r.check() == nil {
			t.Errorf("php_ext %q accepted", e)
		}
	}
}

func TestHideSecrets(t *testing.T) {
	steps := []agent.RecipeStep{{Argv: []string{"wp"}, Stdin: "s3cret pass\n"}, {Argv: []string{"wp"}}}
	out := hideSecrets("wp core install --admin_password='s3cret pass'\nSuccess", steps)
	if strings.Contains(out, "s3cret") || !strings.Contains(out, "--admin_password='[hidden]'") {
		t.Fatalf("%q", out)
	}
}
