package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// Git deploys (USR-APP-06): repositories live in ~/repositories/<name>; the
// agent clones or makes them, and deploys them (fetch, reset to the branch,
// then the deploy commands of .xcp.yml), always as the account's user in
// its slice. A deploy key, when given, is written to the account's ~/.ssh
// for the run.
const (
	GitPath        = "/usr/bin/git"
	GitRepoDir     = "repositories"
	GitMaxRuntime  = 15 * time.Minute
	gitOutput      = 64 << 10
	gitMaxTasks    = 50
	gitConfigFile  = ".xcp.yml"
	gitMaxConfig   = 64 << 10
	commitMarker   = "XCP-COMMIT "
	gitKnownHosts  = ".ssh/xcp_known_hosts"
	gitKeyFileBase = ".ssh/xcp_deploy_"
)

// Git actions.
const (
	GitClone  = "clone"  // clone Remote into the folder (or make it empty when Remote is "")
	GitDeploy = "deploy" // fetch and reset to Branch (when there is a remote), then the deploy commands
)

var (
	gitNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	gitURLRe    = regexp.MustCompile(`^(https://[A-Za-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9._~/%+-]+|ssh://[A-Za-z0-9._-]+@[A-Za-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9._~/+-]+|[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/+-]+)$`)
)

// GitRequest is one run.
type GitRequest struct {
	Username, Name, Action, Remote, Branch, ID string
	PrivateKey                                 string // OpenSSH PEM; "" = none
}

// GitResult is how it went.
type GitResult struct {
	ExitCode int
	Output   string
	Commit   string // "abc1234 subject" after it; "" if unknown
}

// CheckGit validates a run (the panel uses it too). A local remote is a
// path in the account's home (~/...).
func CheckGit(r GitRequest) error {
	switch {
	case !gitNameRe.MatchString(r.Name) || strings.Contains(r.Name, ".."):
		return invalid("a repository name is lower-case letters, digits, dot, dash and underscore")
	case !gitBranchRe.MatchString(r.Branch) || strings.Contains(r.Branch, ".."):
		return invalid("%q is not a branch name", r.Branch)
	case r.Action != GitClone && r.Action != GitDeploy:
		return invalid("unknown git action %q", r.Action)
	case r.Remote != "" && !gitURLRe.MatchString(r.Remote) && !localRemote(r.Remote):
		return invalid("the remote is an https:// or ssh:// URL, user@host:path, or a path in your home (~/...)")
	case !regexp.MustCompile(`^[A-Za-z0-9]{1,40}$`).MatchString(r.ID):
		return invalid("bad repository id")
	}
	return nil
}

func localRemote(s string) bool {
	if !strings.HasPrefix(s, "~/") {
		return false
	}
	clean := path.Clean(s[2:])
	return clean != "." && !strings.HasPrefix(clean, "..") && !strings.ContainsAny(s, "\x00\n\r'\"\\$`")
}

// DeployConfig is .xcp.yml.
type DeployConfig struct {
	Deploy []string `yaml:"deploy"`
}

// readDeployConfig reads a repository's .xcp.yml, safely (no symlinks out).
func (a *Accounts) readDeployConfig(home, rel string) ([]string, error) {
	root, err := fsx.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := root.ReadFile(path.Join(rel, gitConfigFile), gitMaxConfig)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", gitConfigFile, err)
	}
	var c DeployConfig
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, invalid("%s is not valid YAML: %v", gitConfigFile, err)
	}
	if len(c.Deploy) > gitMaxTasks {
		return nil, invalid("%s has more than %d deploy commands", gitConfigFile, gitMaxTasks)
	}
	for _, t := range c.Deploy {
		if strings.ContainsAny(t, "\x00\n\r") {
			return nil, invalid("a deploy command is one line")
		}
	}
	return c.Deploy, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// gitScript is the shell script of a run.
func gitScript(r GitRequest, home, dir string, tasks []string, hasKey bool) string {
	var b strings.Builder
	b.WriteString("set -e\n")
	if hasKey {
		key := filepath.Join(home, gitKeyFileBase+r.ID)
		fmt.Fprintf(&b, "export GIT_SSH_COMMAND=%s\n", shellQuote("ssh -i "+key+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="+filepath.Join(home, gitKnownHosts)))
	}
	remote := r.Remote
	if localRemote(remote) {
		remote = filepath.Join(home, path.Clean(remote[2:]))
	}
	switch r.Action {
	case GitClone:
		fmt.Fprintf(&b, "mkdir -p %s\n", shellQuote(filepath.Dir(dir)))
		if remote == "" {
			fmt.Fprintf(&b, "git init -q -b %s %s\ngit -C %s config receive.denyCurrentBranch updateInstead\n", shellQuote(r.Branch), shellQuote(dir), shellQuote(dir))
		} else {
			fmt.Fprintf(&b, "git clone -q --branch %s -- %s %s\n", shellQuote(r.Branch), shellQuote(remote), shellQuote(dir))
		}
	case GitDeploy:
		fmt.Fprintf(&b, "cd %s\n", shellQuote(dir))
		if remote != "" {
			fmt.Fprintf(&b, "git fetch -q origin %s\ngit reset -q --hard FETCH_HEAD\n", shellQuote(r.Branch))
		}
		for _, t := range tasks {
			fmt.Fprintf(&b, "echo %s\n%s\n", shellQuote("$ "+t), t)
		}
	}
	fmt.Fprintf(&b, "git -C %s log -1 --format=%s 2>/dev/null || true\n", shellQuote(dir), shellQuote(commitMarker+"%h %s"))
	return b.String()
}

// RunGit clones or deploys a repository as the account.
func (a *Accounts) RunGit(ctx context.Context, r GitRequest) (GitResult, error) {
	if err := CheckGit(r); err != nil {
		return GitResult{}, err
	}
	u, err := lookup(r.Username)
	if err != nil {
		return GitResult{}, err
	}
	if u == nil || u.Name != AccountMarker {
		return GitResult{}, ErrNotOurUser
	}
	if _, err := os.Stat(GitPath); err != nil {
		return GitResult{}, ErrNotInstalled
	}
	home := filepath.Join(a.HomesRoot, r.Username)
	rel := path.Join(GitRepoDir, r.Name)
	dir := filepath.Join(home, GitRepoDir, r.Name)
	_, statErr := os.Stat(dir)
	switch {
	case r.Action == GitClone && statErr == nil:
		return GitResult{}, invalid("~/%s exists already", rel)
	case r.Action == GitDeploy && statErr != nil:
		return GitResult{}, invalid("~/%s is not there", rel)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	hasKey := r.PrivateKey != ""
	if hasKey {
		if err := writeUserFile(home, gitKeyFileBase+r.ID, []byte(r.PrivateKey), 0o600, uid, gid); err != nil {
			return GitResult{}, err
		}
	}
	if r.Action == GitClone {
		return a.gitRun(ctx, r, home, dir, uid, gid, gitScript(r, home, dir, nil, hasKey))
	}
	// A deploy: first the fetch and reset, then the commands of .xcp.yml as
	// the fetch left it (read by the agent without following links out).
	res, err := a.gitRun(ctx, r, home, dir, uid, gid, gitScript(r, home, dir, nil, hasKey))
	if err != nil || res.ExitCode != 0 {
		return res, err
	}
	tasks, err := a.readDeployConfig(home, rel)
	if err != nil {
		// A bad .xcp.yml is the deploy's failure, shown in its output.
		return GitResult{ExitCode: 1, Output: res.Output + err.Error() + "\n", Commit: res.Commit}, nil //nolint:nilerr // see above
	}
	if len(tasks) == 0 {
		res.Output += "no deploy commands in " + gitConfigFile + "\n"
		return res, nil
	}
	local := GitRequest{Username: r.Username, Name: r.Name, Action: GitDeploy, Branch: r.Branch, ID: r.ID}
	res2, err := a.gitRun(ctx, r, home, dir, uid, gid, gitScript(local, home, dir, tasks, false))
	res2.Output = res.Output + res2.Output
	if res2.Commit == "" {
		res2.Commit = res.Commit
	}
	return res2, err
}

func (a *Accounts) gitRun(ctx context.Context, r GitRequest, home, dir string, uid, gid int, script string) (GitResult, error) {
	wd := home
	if _, err := os.Stat(dir); err == nil {
		wd = dir
	}
	args := []string{
		"--wait", "--pipe", "--quiet", "--collect", "--service-type=exec",
		"--slice=" + SliceName(r.Username), "--uid=" + strconv.Itoa(uid), "--gid=" + strconv.Itoa(gid),
		"--working-directory=" + wd, "--property=NoNewPrivileges=yes",
		"--property=RuntimeMaxSec=" + strconv.Itoa(int(GitMaxRuntime.Seconds())),
		"--setenv=HOME=" + home, "--setenv=USER=" + r.Username, "--setenv=LOGNAME=" + r.Username,
		"--setenv=PATH=/usr/local/bin:/usr/bin:/bin", "--setenv=TERM=dumb", "--setenv=GIT_TERMINAL_PROMPT=0",
		"--setenv=COMPOSER_HOME=" + filepath.Join(home, ".config", "composer"),
		"--", "/bin/sh", "-c", script,
	}
	res, err := a.Run.Run(ctx, execx.Cmd{Path: SystemdRunPath, Args: args, Timeout: GitMaxRuntime + time.Minute, MaxOutput: gitOutput})
	out := GitResult{}
	text := string(res.Stdout) + string(res.Stderr)
	var ee *execx.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		out.ExitCode = ee.ExitCode
		if text == "" {
			text = ee.Stderr
		}
	default:
		return GitResult{}, err
	}
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if c, ok := strings.CutPrefix(l, commitMarker); ok {
			out.Commit = c
			continue
		}
		lines = append(lines, l)
	}
	out.Output = tailBytes(strings.Join(lines, "\n"), gitOutput)
	return out, nil
}

// writeUserFile writes a file in a user's home as that user (the folders
// are made as needed), refusing symlinks on the way.
func writeUserFile(home, rel string, data []byte, mode os.FileMode, uid, gid int) error {
	root, err := fsx.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := path.Dir(rel)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := root.Chown(dir, uid, gid); err != nil && os.Geteuid() == 0 {
		return err
	}
	if err := root.WriteFileAtomic(rel, data, mode); err != nil {
		return err
	}
	if err := root.Chown(rel, uid, gid); err != nil && os.Geteuid() == 0 {
		return err
	}
	return nil
}
