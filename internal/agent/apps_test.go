package agent

import (
	"strings"
	"testing"
)

func TestCheckApp(t *testing.T) {
	node := App{ID: "01ABC", Kind: AppKindNode, Root: "apps/web", Entry: "server.js", Port: 20001, Env: map[string]string{"API_KEY": `a "quoted" \ value`}}
	py := App{ID: "01DEF", Kind: AppKindPython, Mode: AppModeWSGI, Root: "py", Entry: "app:application", Port: 29999}
	rb := App{ID: "01GHI", Kind: AppKindRuby, Root: "rb", Entry: "config.ru", Port: 20002}
	for _, a := range []App{node, py, rb} {
		if err := CheckApp(a); err != nil {
			t.Fatalf("%+v: %v", a, err)
		}
	}
	bad := map[string]func(a *App){
		"root escapes":        func(a *App) { a.Root = "../other" },
		"root absolute":       func(a *App) { a.Root = "/etc" },
		"root with space":     func(a *App) { a.Root = "my app" },
		"entry not js":        func(a *App) { a.Entry = "server.sh" },
		"entry option":        func(a *App) { a.Entry = "--inspect=0.0.0.0 x.js" },
		"entry escapes":       func(a *App) { a.Entry = "../../x.js" },
		"port low":            func(a *App) { a.Port = 80 },
		"kind":                func(a *App) { a.Kind = "php" },
		"ruby not .ru":        func(a *App) { a.Kind, a.Entry = AppKindRuby, "app.rb" },
		"ruby option":         func(a *App) { a.Kind, a.Entry = AppKindRuby, "-C/etc/x.ru" },
		"ruby mode":           func(a *App) { a.Kind, a.Mode, a.Entry = AppKindRuby, AppModeWSGI, "config.ru" },
		"node mode":           func(a *App) { a.Mode = AppModeWSGI },
		"env newline":         func(a *App) { a.Env = map[string]string{"X": "a\nExecStart=/bin/sh"} },
		"env key":             func(a *App) { a.Env = map[string]string{"1X": "a"} },
		"env PORT":            func(a *App) { a.Env = map[string]string{"PORT": "80"} },
		"id":                  func(a *App) { a.ID = "../x" },
		"python module":       func(a *App) { a.Kind, a.Mode, a.Entry = AppKindPython, AppModeASGI, "app; rm -rf /" },
		"python no mode":      func(a *App) { a.Kind, a.Mode, a.Entry = AppKindPython, "", "app:app" },
		"python bad callable": func(a *App) { a.Kind, a.Mode, a.Entry = AppKindPython, AppModeWSGI, "app:" },
	}
	for name, change := range bad {
		a := node
		change(&a)
		if CheckApp(a) == nil {
			t.Errorf("%s: accepted %+v", name, a)
		}
	}
}

func TestRenderApp(t *testing.T) {
	a := App{ID: "01ABC", Kind: AppKindNode, Root: "apps/web", Entry: "server.js", Port: 20001}
	u := RenderAppUnit("alice", "/home/alice", "/etc/xcp/apps", a)
	for _, want := range []string{
		"User=alice\n", "Slice=xcp-u-alice.slice\n", "WorkingDirectory=/home/alice/apps/web\n",
		"PORT=20001 HOST=127.0.0.1", "EnvironmentFile=-/etc/xcp/apps/alice-01abc.env\n",
		"ExecStart=/usr/bin/node server.js\n", "NoNewPrivileges=yes\n", "Restart=on-failure\n",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lacks %q:\n%s", want, u)
		}
	}
	a = App{ID: "X", Kind: AppKindPython, Mode: AppModeASGI, Root: "py", Entry: "main:app", Port: 20002}
	if u := RenderAppUnit("bob", "/home/bob", "/e", a); !strings.Contains(u, "ExecStart=/home/bob/py/.venv/bin/uvicorn --host 127.0.0.1 --port 20002 main:app\n") {
		t.Error(u)
	}
	a.Mode = AppModeWSGI
	if u := RenderAppUnit("bob", "/home/bob", "/e", a); !strings.Contains(u, "ExecStart=/home/bob/py/.venv/bin/gunicorn --bind 127.0.0.1:20002 --workers 2 main:app\n") {
		t.Error(u)
	}
	env := RenderAppEnv(map[string]string{"B": `say "hi" \o/`, "A": "1"})
	if env != "# Managed by XCP (ADR-0059).\nA=\"1\"\nB=\"say \\\"hi\\\" \\\\o/\"\n" {
		t.Errorf("%q", env)
	}
	if AppUnit("alice", "01ABC") != "xcp-app-alice-01abc.service" {
		t.Error(AppUnit("alice", "01ABC"))
	}
	if !strings.Contains(appInstallScript(App{Kind: AppKindPython, Mode: AppModeASGI}), "pip install --no-input --disable-pip-version-check uvicorn") {
		t.Error("asgi installs uvicorn")
	}
	a = App{ID: "R", Kind: AppKindRuby, Root: "rb", Entry: "config.ru", Port: 20003}
	if u := RenderAppUnit("bob", "/home/bob", "/e", a); !strings.Contains(u, "ExecStart=/usr/bin/bundle exec puma --bind tcp://127.0.0.1:20003 --environment production config.ru\n") {
		t.Error(u)
	}
	if s := appInstallScript(a); !strings.Contains(s, "config set --local path vendor/bundle\n") || !strings.Contains(s, "bundle install\n") {
		t.Error(s)
	}
}

func TestVhostApp(t *testing.T) {
	s := demoSite()
	s.Vhosts[0].AppPort = 20005
	if err := CheckSite(s); err != nil {
		t.Fatal(err)
	}
	out := string(render(vhostTmpl, testWeb().data(s, false)))
	for _, want := range []string{`ProxyPass "/.well-known/acme-challenge/" !`, `ProxyPass "/" "http://127.0.0.1:20005/" retry=0`, "ProxyPreserveHost On"} {
		if !strings.Contains(out, want) {
			t.Errorf("vhost lacks %s:\n%s", want, out)
		}
	}
	s.Vhosts[0].AppPort = 80
	if err := CheckSite(s); err == nil {
		t.Error("port 80 accepted")
	}
}
