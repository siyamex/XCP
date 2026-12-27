package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/siyamex/XCP/internal/execx"
)

// Composer and WP-CLI as one-click actions (USR-APP-07): a known command
// runs as the account's user, in its slice and limits, in a folder of its
// home; the output comes back.
const (
	ComposerPath   = "/usr/bin/composer"
	WPCLIPath      = "/usr/local/bin/wp"
	ToolMaxRuntime = 10 * time.Minute
	toolOutput     = 64 << 10
)

// ToolActions are the commands each tool may run, by action.
var ToolActions = map[string]map[string][]string{
	"composer": {
		"install":       {"install", "--no-interaction", "--no-ansi", "--no-progress"},
		"update":        {"update", "--no-interaction", "--no-ansi", "--no-progress"},
		"dump-autoload": {"dump-autoload", "--optimize", "--no-ansi"},
		"validate":      {"validate", "--no-ansi"},
		"version":       {"--version", "--no-ansi"},
	},
	"wp": {
		"core-version":   {"core", "version", "--extra"},
		"core-update":    {"core", "update"},
		"core-update-db": {"core", "update-db"},
		"plugin-update":  {"plugin", "update", "--all"},
		"theme-update":   {"theme", "update", "--all"},
		"plugin-list":    {"plugin", "list"},
		"verify":         {"core", "verify-checksums"},
		"cache-flush":    {"cache", "flush"},
		"version":        {"cli", "version"},
	},
}

// ToolResult is how a run went.
type ToolResult struct {
	ExitCode int
	Output   string // the end of stdout and stderr
}

// CheckTool validates a run (the panel uses it too).
func CheckTool(folder, tool, action string) error {
	if _, ok := ToolActions[tool][action]; !ok {
		return invalid("%s %s is not an action XCP runs", tool, action)
	}
	return CheckHomeFolder(folder)
}

func toolBinary(tool string) string {
	if tool == "composer" {
		return ComposerPath
	}
	return WPCLIPath
}

// RunTool runs a Composer or WP-CLI action as the account in a folder of
// its home ("" = the home folder).
func (a *Accounts) RunTool(ctx context.Context, username, folder, tool, action string) (ToolResult, error) {
	if err := CheckTool(folder, tool, action); err != nil {
		return ToolResult{}, err
	}
	bin := toolBinary(tool)
	if _, err := os.Stat(bin); errors.Is(err, os.ErrNotExist) {
		return ToolResult{}, ErrNotInstalled
	}
	home := filepath.Join(a.HomesRoot, username)
	env := []string{"COMPOSER_HOME=" + filepath.Join(home, ".config", "composer")}
	return a.runAsUser(ctx, username, folder, append([]string{bin}, ToolActions[tool][action]...), env, ToolMaxRuntime)
}

// runAsUser runs argv as the account, in its slice and limits, in a folder
// of its home ("" = the home folder), and returns the end of the output.
func (a *Accounts) runAsUser(ctx context.Context, username, folder string, argv, env []string, limit time.Duration) (ToolResult, error) {
	return a.runAsMax(ctx, username, folder, argv, env, nil, limit, toolOutput)
}

// runAsUserStdin is runAsUser with standard input.
func (a *Accounts) runAsUserStdin(ctx context.Context, username, folder string, argv []string, stdin io.Reader, limit time.Duration) (ToolResult, error) {
	return a.runAsMax(ctx, username, folder, argv, nil, stdin, limit, toolOutput)
}

// runAsMax runs argv as the account and keeps the last maxOut bytes of output.
func (a *Accounts) runAsMax(ctx context.Context, username, folder string, argv, env []string, stdin io.Reader, limit time.Duration, maxOut int) (ToolResult, error) {
	return a.runAsWith(ctx, username, folder, argv, env, stdin, limit, maxOut, []string{"NoNewPrivileges=yes"})
}

// runAsWith is runAsMax with the unit's properties given.
func (a *Accounts) runAsWith(ctx context.Context, username, folder string, argv, env []string, stdin io.Reader, limit time.Duration, maxOut int, props []string) (ToolResult, error) {
	u, err := lookup(username)
	if err != nil {
		return ToolResult{}, err
	}
	if u == nil || u.Name != AccountMarker {
		return ToolResult{}, ErrNotOurUser
	}
	home := filepath.Join(a.HomesRoot, username)
	dir := filepath.Join(home, folder)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ToolResult{}, invalid("folder %q does not exist", folder)
	}
	args := []string{
		"--wait", "--pipe", "--quiet", "--collect", "--service-type=exec",
		"--slice=" + SliceName(username), "--uid=" + u.Uid, "--gid=" + u.Gid,
		"--working-directory=" + dir,
		"--property=RuntimeMaxSec=" + strconv.Itoa(int(limit.Seconds())),
		"--setenv=HOME=" + home, "--setenv=USER=" + username, "--setenv=LOGNAME=" + username,
		"--setenv=PATH=/usr/local/bin:/usr/bin:/bin", "--setenv=TERM=dumb",
	}
	for _, p := range props {
		args = append(args, "--property="+p)
	}
	for _, e := range env {
		args = append(args, "--setenv="+e)
	}
	args = append(append(args, "--"), argv...)
	res, err := a.Run.Run(ctx, execx.Cmd{Path: SystemdRunPath, Args: args, Stdin: stdin, Timeout: limit + time.Minute, MaxOutput: maxOut})
	out := ToolResult{Output: tailBytes(string(res.Stdout)+string(res.Stderr), maxOut)}
	var ee *execx.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		out.ExitCode = ee.ExitCode
		if out.Output == "" {
			out.Output = ee.Stderr
		}
	default:
		return ToolResult{}, err
	}
	return out, nil
}

func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
