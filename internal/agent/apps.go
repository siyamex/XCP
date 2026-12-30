package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
)

// Node.js, Python and Ruby apps (USR-APP-03, 04, 05; ADR-0059, ADR-0194): one systemd unit per
// app, running as the account in its slice, listening on a loopback port
// that the domain's virtual host proxies to.
const (
	NodePath       = "/usr/bin/node"
	NpmPath        = "/usr/bin/npm"
	Python3Path    = "/usr/bin/python3"
	RubyPath       = "/usr/bin/ruby"
	BundlePath     = "/usr/bin/bundle"
	AppEnvDir      = "/etc/xcp/apps"
	AppPortMin     = 20000
	AppPortMax     = 29999
	HomePagePort   = 880 // the panel shows a provider's home page there (ADR-0247)
	AppKindNode    = "node"
	AppKindPython  = "python"
	AppKindRuby    = "ruby"
	AppModeWSGI    = "wsgi"
	AppModeASGI    = "asgi"
	AppMaxEnv      = 50
	AppMaxLogLines = 500
	AppInstallTime = 20 * time.Minute
	appUnitPrefix  = "xcp-app-"
)

// App is one app of an account.
type App struct {
	ID      string
	Kind    string // node, python, ruby or container
	Mode    string // python: wsgi or asgi; container: the port the image listens on
	Root    string // its folder, relative to the home folder
	Entry   string // node: a .js file in Root; python: module:callable; ruby: a .ru file in Root; container: the image
	Port    int
	Env     map[string]string
	Enabled bool // wanted running
}

// AppsState is every app of an account.
type AppsState struct {
	Username  string
	Apps      []App
	Suspended bool // every app stopped
}

var (
	appIDRe     = regexp.MustCompile(`^[0-9A-Za-z]{1,32}$`)
	appPathRe   = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
	appModuleRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*:[A-Za-z_][A-Za-z0-9_]*$`)
	appEnvKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// checkAppPath checks a clean relative path without odd characters.
func checkAppPath(p, what string) error {
	clean := filepath.ToSlash(filepath.Clean(p))
	if p == "" || clean != p || !appPathRe.MatchString(p) || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") {
		return invalid("%s %q: a clean path below the home folder, with a-z, 0-9, ., _, - and /", what, p)
	}
	return nil
}

// CheckApp validates an app (the panel uses it too).
func CheckApp(a App) error {
	if !appIDRe.MatchString(a.ID) {
		return invalid("bad app id %q", a.ID)
	}
	if err := checkAppPath(a.Root, "folder"); err != nil {
		return err
	}
	switch a.Kind {
	case AppKindNode:
		if a.Mode != "" {
			return invalid("a Node.js app has no mode")
		}
		if err := checkAppPath(a.Entry, "entry file"); err != nil {
			return err
		}
		if ext := filepath.Ext(a.Entry); ext != ".js" && ext != ".mjs" && ext != ".cjs" {
			return invalid("entry file %q: a .js, .mjs or .cjs file", a.Entry)
		}
	case AppKindPython:
		if a.Mode != AppModeWSGI && a.Mode != AppModeASGI {
			return invalid("a Python app is wsgi or asgi")
		}
		if !appModuleRe.MatchString(a.Entry) || len(a.Entry) > 200 {
			return invalid("entry %q: module:callable, like app:app", a.Entry)
		}
	case AppKindRuby:
		if a.Mode != "" {
			return invalid("a Ruby app has no mode")
		}
		if err := checkAppPath(a.Entry, "rackup file"); err != nil {
			return err
		}
		if filepath.Ext(a.Entry) != ".ru" {
			return invalid("rackup file %q: a .ru file, like config.ru", a.Entry)
		}
	case AppKindContainer:
		if err := checkContainer(a); err != nil {
			return err
		}
	default:
		return invalid("app kind %q: node, python, ruby or container", a.Kind)
	}
	if a.Port < AppPortMin || a.Port > AppPortMax {
		return invalid("port %d: %d to %d", a.Port, AppPortMin, AppPortMax)
	}
	if len(a.Env) > AppMaxEnv {
		return invalid("at most %d environment variables", AppMaxEnv)
	}
	for k, v := range a.Env {
		if !appEnvKeyRe.MatchString(k) || len(k) > 128 {
			return invalid("environment variable %q: letters, digits and _, not starting with a digit", k)
		}
		if strings.ContainsAny(v, "\x00\r\n") || len(v) > 4096 {
			return invalid("environment variable %s: one line of at most 4096 bytes", k)
		}
		if k == "PORT" || k == "HOST" {
			return invalid("environment variable %s is set by XCP", k)
		}
	}
	return nil
}

// AppUnit is an app's systemd unit name.
func AppUnit(username, id string) string {
	return appUnitPrefix + username + "-" + strings.ToLower(id) + ".service"
}

func appExec(home string, a App) string {
	dir := home + "/" + a.Root
	port := strconv.Itoa(a.Port)
	switch {
	case a.Kind == AppKindNode:
		return NodePath + " " + a.Entry
	case a.Kind == AppKindRuby:
		return BundlePath + " exec puma --bind tcp://127.0.0.1:" + port + " --environment production " + a.Entry
	case a.Mode == AppModeASGI:
		return dir + "/.venv/bin/uvicorn --host 127.0.0.1 --port " + port + " " + a.Entry
	default:
		return dir + "/.venv/bin/gunicorn --bind 127.0.0.1:" + port + " --workers 2 " + a.Entry
	}
}

// RenderAppUnit renders an app's unit.
func RenderAppUnit(username, home, envDir string, a App) string {
	if a.Kind == AppKindContainer {
		return renderContainerUnit(username, home, envDir, a)
	}
	return fmt.Sprintf(`# Managed by XCP (ADR-0059). Changes are overwritten.
[Unit]
Description=XCP app %[1]s of %[2]s
After=network.target

[Service]
Type=simple
User=%[2]s
Slice=%[3]s
WorkingDirectory=%[4]s/%[5]s
Environment=HOME=%[4]s PORT=%[6]d HOST=127.0.0.1 NODE_ENV=production PYTHONUNBUFFERED=1
EnvironmentFile=-%[7]s
ExecStart=%[8]s
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full
UMask=0027

[Install]
WantedBy=multi-user.target
`, a.ID, username, SliceName(username), home, a.Root, a.Port, appEnvFile(envDir, username, a.ID), appExec(home, a))
}

func appEnvFile(dir, username, id string) string {
	return path.Join(dir, username+"-"+strings.ToLower(id)+".env")
}

func (a *Accounts) appEnvDir() string {
	if a.AppEnvDir != "" {
		return a.AppEnvDir
	}
	return AppEnvDir
}

// RenderAppEnv renders an EnvironmentFile: KEY="value", escaped.
func RenderAppEnv(env map[string]string) string {
	var b strings.Builder
	b.WriteString("# Managed by XCP (ADR-0059).\n")
	keys := sortedKeys(env)
	for _, k := range keys {
		v := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(env[k])
		b.WriteString(k + `="` + v + "\"\n")
	}
	return b.String()
}

func (a *Accounts) unitDir() string {
	if a.UnitDir != "" {
		return a.UnitDir
	}
	return "/etc/systemd/system"
}

// ourUser checks that username is an account XCP made.
func ourUser(username string) error {
	u, err := lookup(username)
	if err != nil {
		return err
	}
	if u == nil || u.Name != AccountMarker {
		return ErrNotOurUser
	}
	return nil
}

// ApplyApps makes the server hold an account's apps: units written, the
// enabled ones running (none while suspended), units it was not given
// removed.
func (a *Accounts) ApplyApps(ctx context.Context, st AppsState) error {
	if err := checkPGAccountName(st.Username); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, app := range st.Apps {
		if err := CheckApp(app); err != nil {
			return err
		}
		if seen[strings.ToLower(app.ID)] {
			return invalid("app %s is listed twice", app.ID)
		}
		seen[strings.ToLower(app.ID)] = true
	}
	if !a.SkipUserCheck {
		if err := ourUser(st.Username); err != nil {
			return err
		}
	}
	home := filepath.Join(a.HomesRoot, st.Username)
	envDir := a.appEnvDir()
	if err := os.MkdirAll(envDir, 0o700); err != nil {
		return err
	}
	want := map[string]bool{}
	changed := map[string]bool{}
	reload := false
	for _, app := range st.Apps {
		unit := AppUnit(st.Username, app.ID)
		want[unit] = true
		c1, err := writeFile(a.unitDir(), unit, RenderAppUnit(st.Username, home, envDir, app), 0o644, "")
		if err != nil {
			return err
		}
		c2, err := writeFile(envDir, filepath.Base(appEnvFile(envDir, st.Username, app.ID)), RenderAppEnv(app.Env), 0o600, "")
		if err != nil {
			return err
		}
		changed[unit] = c1 || c2
		reload = reload || c1
	}
	old, _ := filepath.Glob(filepath.Join(a.unitDir(), appUnitPrefix+st.Username+"-*.service"))
	for _, file := range old {
		unit := filepath.Base(file)
		if want[unit] {
			continue
		}
		_ = a.Services.Do(ctx, unit, ActionStop)
		_ = a.Services.Do(ctx, unit, ActionDisable)
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		id := strings.TrimSuffix(strings.TrimPrefix(unit, appUnitPrefix+st.Username+"-"), ".service")
		_ = os.Remove(appEnvFile(envDir, st.Username, id))
		reload = true
	}
	if reload {
		if err := a.Services.Do(ctx, "", ActionDaemonReload); err != nil {
			return err
		}
	}
	var errs []error
	for _, app := range st.Apps {
		unit := AppUnit(st.Username, app.ID)
		if app.Kind == AppKindContainer && app.Enabled && !st.Suspended {
			if err := a.ensureSubIDs(ctx, st.Username); err != nil {
				return err
			}
		}
		if !app.Enabled || st.Suspended {
			errs = append(errs, a.Services.Do(ctx, unit, ActionStop), a.Services.Do(ctx, unit, ActionDisable))
			continue
		}
		act := ActionStart
		if changed[unit] {
			act = ActionRestart
		}
		errs = append(errs, a.Services.Do(ctx, unit, ActionEnable), a.Services.Do(ctx, unit, act))
	}
	return errors.Join(errs...)
}

// AppRestart restarts a running app.
func (a *Accounts) AppRestart(ctx context.Context, username, id string) error {
	if err := errors.Join(checkPGAccountName(username), checkAppID(id)); err != nil {
		return err
	}
	unit := AppUnit(username, id)
	if _, err := os.Stat(filepath.Join(a.unitDir(), unit)); err != nil {
		return invalid("app %s is not set up", id)
	}
	return a.Services.Do(ctx, unit, ActionRestart)
}

func checkAppID(id string) error {
	if !appIDRe.MatchString(id) {
		return invalid("bad app id %q", id)
	}
	return nil
}

// AppState is an app's unit as systemd sees it.
type AppState struct {
	Active string // active, inactive, failed, activating...
	PID    int32
}

// AppStates reports the units of some apps of an account.
func (a *Accounts) AppStates(ctx context.Context, username string, ids []string) (map[string]AppState, error) {
	if err := checkPGAccountName(username); err != nil {
		return nil, err
	}
	out := map[string]AppState{}
	for _, id := range ids {
		if checkAppID(id) != nil {
			continue
		}
		us, err := a.Services.Status(ctx, AppUnit(username, id))
		if err != nil {
			return nil, err
		}
		out[id] = AppState{Active: us.ActiveState, PID: us.MainPID}
	}
	return out, nil
}

// AppLogs returns the last lines of an app's journal.
func (a *Accounts) AppLogs(ctx context.Context, username, id string, lines int) (string, error) {
	if err := errors.Join(checkPGAccountName(username), checkAppID(id)); err != nil {
		return "", err
	}
	lines = min(max(lines, 1), AppMaxLogLines)
	res, err := a.Run.Run(ctx, execx.Cmd{
		Path: JournalctlPath, MaxOutput: 1 << 20,
		Args: []string{"-u", AppUnit(username, id), "-n", strconv.Itoa(lines), "--no-pager", "-o", "short-iso", "-q"},
	})
	if err != nil {
		return "", err
	}
	return string(res.Stdout), nil
}

// appInstallScript is the fixed command that installs an app's dependencies.
func appInstallScript(app App) string {
	switch app.Kind {
	case AppKindNode:
		return "exec " + NpmPath + " install --omit=dev --no-audit --no-fund --no-progress"
	case AppKindRuby:
		// The gems go in the app's folder; puma must be in the Gemfile, as bundle exec runs only its gems.
		return "set -e\n" + BundlePath + " config set --local path vendor/bundle\n" +
			BundlePath + " config set --local without development:test\n" +
			BundlePath + " install\n" +
			"exec " + BundlePath + " exec puma --version\n"
	}
	server := "gunicorn"
	if app.Mode == AppModeASGI {
		server = "uvicorn"
	}
	return "set -e\n" + Python3Path + " -m venv .venv\n" +
		"if [ -f requirements.txt ]; then .venv/bin/pip install --no-input --disable-pip-version-check -r requirements.txt; fi\n" +
		"exec .venv/bin/pip install --no-input --disable-pip-version-check " + server + "\n"
}

// AppInstall installs an app's dependencies as the account, in its folder.
func (a *Accounts) AppInstall(ctx context.Context, username string, app App) (ToolResult, error) {
	if err := errors.Join(checkPGAccountName(username), CheckApp(app)); err != nil {
		return ToolResult{}, err
	}
	if app.Kind == AppKindContainer {
		return a.podmanPull(ctx, username, app)
	}
	bin := map[string]string{AppKindNode: NpmPath, AppKindPython: Python3Path, AppKindRuby: BundlePath}[app.Kind]
	if _, err := os.Stat(bin); err != nil {
		return ToolResult{}, fmt.Errorf("%w: %s", ErrNotInstalled, bin)
	}
	return a.runAsUser(ctx, username, app.Root, []string{"/bin/sh", "-c", appInstallScript(app)}, nil, AppInstallTime)
}

// AppRuntimes reports the versions of Node.js, Python, Ruby and Podman on
// the server ("" when missing).
func (a *Accounts) AppRuntimes(ctx context.Context) (node, python, ruby, podman string) {
	ver := func(bin string) string {
		if _, err := os.Stat(bin); err != nil {
			return ""
		}
		res, err := a.Run.Run(ctx, execx.Cmd{Path: bin, Args: []string{"--version"}, Timeout: 10 * time.Second})
		if err != nil {
			return ""
		}
		v := strings.TrimSpace(string(res.Stdout) + string(res.Stderr))
		v = strings.TrimPrefix(strings.TrimPrefix(v, "Python "), "v")
		if r, ok := strings.CutPrefix(v, "ruby "); ok { // ruby 3.2.3 (2024-01-18 revision 52bb2ac0a6) [x86_64-linux-gnu]
			v, _, _ = strings.Cut(r, " ")
		}
		return strings.TrimPrefix(v, "podman version ")
	}
	return ver(NodePath), ver(Python3Path), ver(RubyPath), ver(PodmanPath)
}

// RemoveApps removes every app of an account (when it is terminated).
func (a *Accounts) RemoveApps(ctx context.Context, username string) (int, error) {
	if err := checkPGAccountName(username); err != nil {
		return 0, err
	}
	old, _ := filepath.Glob(filepath.Join(a.unitDir(), appUnitPrefix+username+"-*.service"))
	for _, file := range old {
		unit := filepath.Base(file)
		_ = a.Services.Do(ctx, unit, ActionStop)
		_ = a.Services.Do(ctx, unit, ActionDisable)
		_ = os.Remove(file)
		id := strings.TrimSuffix(strings.TrimPrefix(unit, appUnitPrefix+username+"-"), ".service")
		_ = os.Remove(appEnvFile(a.appEnvDir(), username, id))
	}
	if len(old) > 0 {
		if err := a.Services.Do(ctx, "", ActionDaemonReload); err != nil {
			return len(old), err
		}
	}
	return len(old), nil
}
