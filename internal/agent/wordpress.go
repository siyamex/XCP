package agent

import (
	"context"
	"errors"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/fsx"
)

// WordPress manager (USR-APP-02, ADR-0061): sites are found by reading
// files; every action is WP-CLI run as the account in the site's folder.
const (
	WPMaxDepth  = 4
	WPMaxSites  = 100
	WPOutputMax = 64 << 10
	wpTimeout   = 15 * time.Minute
)

// WPSite is a WordPress found in a home.
type WPSite struct {
	Folder  string // relative to the home; "" never (a site in the home itself is not looked for)
	Version string
}

var wpVersionRe = regexp.MustCompile(`\$wp_version\s*=\s*'([0-9A-Za-z.\-]{1,30})'`)

// wpSkip are folders a search does not enter.
func wpSkip(name string) bool {
	return strings.HasPrefix(name, ".") || name == "mail" || name == "node_modules" || name == "wp-content" || name == "logs" || name == "tmp"
}

// DetectWordPress finds the WordPress sites of an account.
func (a *Accounts) DetectWordPress(_ context.Context, username string) ([]WPSite, error) {
	if err := checkPGAccountName(username); err != nil {
		return nil, err
	}
	root, err := fsx.OpenRoot(filepath.Join(a.HomesRoot, username))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var out []WPSite
	var visit func(dir string, depth int)
	visit = func(dir string, depth int) {
		if len(out) >= WPMaxSites {
			return
		}
		ents, err := root.ReadDir(dir)
		if err != nil {
			return
		}
		hasConfig := false
		for _, e := range ents {
			if e.Name() == "wp-config.php" && e.Type().IsRegular() {
				hasConfig = true
			}
		}
		if hasConfig && dir != "." {
			if b, err := root.ReadFile(path.Join(dir, "wp-includes", "version.php"), 64<<10); err == nil {
				if m := wpVersionRe.FindSubmatch(b); m != nil {
					out = append(out, WPSite{Folder: dir, Version: string(m[1])})
					return // a site's own folders hold no other site
				}
			}
		}
		if depth >= WPMaxDepth {
			return
		}
		for _, e := range ents {
			if e.IsDir() && !wpSkip(e.Name()) {
				visit(path.Join(dir, e.Name()), depth+1)
			}
		}
	}
	visit(".", 0)
	for i := range out {
		out[i].Folder = strings.TrimPrefix(out[i].Folder, "./")
	}
	return out, nil
}

// WP actions and their parameters.
const (
	WPCoreUpdate     = "core-update"
	WPPluginsUpdate  = "plugins-update"
	WPThemesUpdate   = "themes-update"
	WPMaintenanceOn  = "maintenance-on"
	WPMaintenanceOff = "maintenance-off"
	WPDebugOn        = "debug-on"
	WPDebugOff       = "debug-off"
	WPResetPassword  = "reset-password" // params: user; stdin: the password
	WPSearchReplace  = "search-replace" // params: from, to (http(s) URLs)
	WPHardenOn       = "harden-on"
	WPHardenOff      = "harden-off"
	WPAutoCore       = "auto-core"    // params: minor, true or false
	WPAutoPlugins    = "auto-plugins" // params: on or off
	WPAutoThemes     = "auto-themes"  // params: on or off
	WPVerify         = "verify"
	WPCacheFlush     = "cache-flush"
)

var wpUserRe = regexp.MustCompile(`^[A-Za-z0-9_.@ -]{1,60}$`)

func checkWPURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		len(s) > 300 || strings.ContainsAny(s, " \t\r\n\x00") {
		return invalid("%q: an http or https address without query", s)
	}
	return nil
}

func wpOnOff(params []string) (bool, error) {
	if len(params) == 1 && (params[0] == "on" || params[0] == "off") {
		return params[0] == "on", nil
	}
	return false, invalid("on or off")
}

// WPArgv turns an action into the WP-CLI calls it makes (without the
// binary). The panel uses it to check a request too.
func WPArgv(action string, params []string, stdin string) ([][]string, error) {
	safe := []string{"--skip-plugins", "--skip-themes"}
	with := func(args ...string) []string { return append(args, safe...) }
	need := func(n int) error {
		if len(params) != n {
			return invalid("%s takes %d parameter(s)", action, n)
		}
		return nil
	}
	if action != WPResetPassword && stdin != "" {
		return nil, invalid("%s takes no input", action)
	}
	switch action {
	case WPCoreUpdate:
		return [][]string{with("core", "update"), with("core", "update-db")}, need(0)
	case WPPluginsUpdate:
		return [][]string{{"plugin", "update", "--all"}, with("core", "update-db")}, need(0)
	case WPThemesUpdate:
		return [][]string{{"theme", "update", "--all"}}, need(0)
	case WPMaintenanceOn:
		return [][]string{with("maintenance-mode", "activate")}, need(0)
	case WPMaintenanceOff:
		return [][]string{with("maintenance-mode", "deactivate")}, need(0)
	case WPDebugOn:
		return [][]string{
			with("config", "set", "WP_DEBUG", "true", "--raw"),
			with("config", "set", "WP_DEBUG_LOG", "true", "--raw"),
			with("config", "set", "WP_DEBUG_DISPLAY", "false", "--raw"),
		}, need(0)
	case WPDebugOff:
		return [][]string{with("config", "set", "WP_DEBUG", "false", "--raw")}, need(0)
	case WPResetPassword:
		if err := need(1); err != nil {
			return nil, err
		}
		if !wpUserRe.MatchString(params[0]) {
			return nil, invalid("user %q: a login name", params[0])
		}
		if len(stdin) < 10 || len(stdin) > 200 || strings.ContainsAny(stdin, "\x00\r\n") {
			return nil, invalid("the password: 10 to 200 characters on one line")
		}
		return [][]string{with("user", "update", params[0], "--prompt=user_pass", "--skip-email")}, nil
	case WPSearchReplace:
		if err := need(2); err != nil {
			return nil, err
		}
		if err := errors.Join(checkWPURL(params[0]), checkWPURL(params[1])); err != nil {
			return nil, err
		}
		if params[0] == params[1] {
			return nil, invalid("the two addresses are the same")
		}
		return [][]string{with("search-replace", params[0], params[1], "--all-tables-with-prefix", "--skip-columns=guid", "--precise", "--report-changed-only")}, nil
	case WPHardenOn:
		return [][]string{with("config", "set", "DISALLOW_FILE_EDIT", "true", "--raw")}, need(0)
	case WPHardenOff:
		return [][]string{with("config", "set", "DISALLOW_FILE_EDIT", "false", "--raw")}, need(0)
	case WPAutoCore:
		if err := need(1); err != nil {
			return nil, err
		}
		switch params[0] {
		case "minor":
			return [][]string{with("config", "set", "WP_AUTO_UPDATE_CORE", "minor")}, nil
		case "true", "false":
			return [][]string{with("config", "set", "WP_AUTO_UPDATE_CORE", params[0], "--raw")}, nil
		}
		return nil, invalid("core updates: minor, true or false")
	case WPAutoPlugins, WPAutoThemes:
		on, err := wpOnOff(params)
		if err != nil {
			return nil, err
		}
		what, verb := "plugin", "disable"
		if action == WPAutoThemes {
			what = "theme"
		}
		if on {
			verb = "enable"
		}
		return [][]string{with(what, "auto-updates", verb, "--all")}, nil
	case WPVerify:
		return [][]string{with("core", "verify-checksums")}, need(0)
	case WPCacheFlush:
		return [][]string{with("cache", "flush")}, need(0)
	}
	return nil, invalid("%q is not a WordPress action", action)
}

// isWPFolder checks that folder holds a WordPress the detection finds.
func (a *Accounts) isWPFolder(ctx context.Context, username, folder string) error {
	if err := checkRecipeFolder(folder); err != nil {
		return err
	}
	sites, err := a.DetectWordPress(ctx, username)
	if err != nil {
		return err
	}
	for _, s := range sites {
		if s.Folder == folder {
			return nil
		}
	}
	return invalid("~/%s is not a WordPress site", folder)
}

// WPAction runs an action in a site, stopping at the first call that fails.
func (a *Accounts) WPAction(ctx context.Context, username, folder, action string, params []string, stdin string) (ToolResult, error) {
	calls, err := WPArgv(action, params, stdin)
	if err != nil {
		return ToolResult{}, err
	}
	if err := a.isWPFolder(ctx, username, folder); err != nil {
		return ToolResult{}, err
	}
	var out strings.Builder
	for _, c := range calls {
		var in io.Reader
		if stdin != "" {
			in = strings.NewReader(stdin + "\n")
		}
		res, err := a.runAsUserStdin(ctx, username, folder, append([]string{WPCLIPath}, c...), in, wpTimeout)
		if err != nil {
			return ToolResult{}, err
		}
		out.WriteString(res.Output)
		if res.ExitCode != 0 {
			return ToolResult{ExitCode: res.ExitCode, Output: tailBytes(out.String(), WPOutputMax)}, nil
		}
	}
	return ToolResult{Output: tailBytes(out.String(), WPOutputMax)}, nil
}

// WPInfo is what the manager shows of a site.
type WPInfo struct {
	URL             string
	PluginUpdates   int // -1: unknown
	ThemeUpdates    int
	Maintenance     bool
	Debug           bool
	FileEditBlocked bool
	AutoCore        string // minor, true, false or "" (WordPress's default)
}

// WPDetails reads a site's state with a few WP-CLI calls.
func (a *Accounts) WPDetails(ctx context.Context, username, folder string) (WPInfo, error) {
	if err := a.isWPFolder(ctx, username, folder); err != nil {
		return WPInfo{}, err
	}
	run := func(args ...string) (string, int) {
		argv := append([]string{WPCLIPath}, args...)
		res, err := a.runAsUser(ctx, username, folder, append(argv, "--skip-plugins", "--skip-themes"), nil, time.Minute)
		if err != nil {
			return "", -1
		}
		return strings.TrimSpace(res.Output), res.ExitCode
	}
	count := func(what string) int {
		out, code := run(what, "list", "--update=available", "--format=count")
		if code != 0 {
			return -1
		}
		n := 0
		for _, c := range out {
			if c < '0' || c > '9' {
				return -1
			}
			n = n*10 + int(c-'0')
		}
		return n
	}
	var info WPInfo
	info.URL, _ = run("option", "get", "siteurl")
	info.PluginUpdates, info.ThemeUpdates = count("plugin"), count("theme")
	_, code := run("maintenance-mode", "is-active")
	info.Maintenance = code == 0
	v, code := run("config", "get", "WP_DEBUG")
	info.Debug = code == 0 && (v == "1" || v == "true")
	v, code = run("config", "get", "DISALLOW_FILE_EDIT")
	info.FileEditBlocked = code == 0 && (v == "1" || v == "true")
	if v, code = run("config", "get", "WP_AUTO_UPDATE_CORE"); code == 0 {
		switch v {
		case "1", "true":
			info.AutoCore = "true"
		case "", "false":
			info.AutoCore = "false"
		default:
			info.AutoCore = v
		}
	}
	if len(info.URL) > 300 || strings.ContainsAny(info.URL, "\n\r") {
		info.URL = ""
	}
	return info, nil
}
