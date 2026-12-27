package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/execx"
)

// Container apps (USR-APP-08, ADR-0201): an image run by rootless Podman as
// the account, in its own unit and slice like the other apps. The image's
// port (the app's Mode) is published on the app's loopback port, which the
// domain proxies to, and the app's folder is the container's /data. The
// container's root is the account itself; its other users are the account's
// own range of subordinate IDs.
const (
	PodmanPath       = "/usr/bin/podman"
	AppKindContainer = "container"
	subIDBase        = 100000
	subIDCount       = 65536
	subIDFile        = "/etc/subuid"
)

// imageRe is a full image name: a registry host (with a dot or a port, or
// localhost), a path, then a tag or digest.
var imageRe = regexp.MustCompile(`^(localhost|[a-z0-9-]+(\.[a-z0-9-]+)+(:[0-9]{1,5})?|[a-z0-9-]+:[0-9]{1,5})(/[a-z0-9]+([._-][a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$`)

func checkContainer(a App) error {
	if p, err := strconv.Atoi(a.Mode); err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != a.Mode {
		return invalid("container port %q: the port the image listens on, 1 to 65535", a.Mode)
	}
	if len(a.Entry) > 255 || !imageRe.MatchString(a.Entry) {
		return invalid("image %q: a full name with its registry, like docker.io/library/nginx:1.27", a.Entry)
	}
	return nil
}

// podmanRuntimeDir is the account's runtime folder for Podman, kept while
// its units stop and start (RuntimeDirectoryPreserve).
func podmanRuntimeDir(username string) string { return "xcp-podman/" + username }

func podmanGlobal() string {
	// No systemd session of the account: cgroups and events stay with the unit.
	return PodmanPath + " --cgroup-manager=cgroupfs --events-backend=file"
}

func containerExec(home string, a App) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s run --rm --replace --pull=never --cgroups=disabled --name xcp-%s -p 127.0.0.1:%d:%s --env PORT=%s",
		podmanGlobal(), strings.ToLower(a.ID), a.Port, a.Mode, a.Mode)
	for _, k := range sortedKeys(a.Env) {
		b.WriteString(" --env " + k) // the value comes from the unit's EnvironmentFile
	}
	fmt.Fprintf(&b, " --volume %s/%s:/data %s", home, a.Root, a.Entry)
	return b.String()
}

// renderContainerUnit renders a container app's unit: no NoNewPrivileges,
// as newuidmap must set up the account's subordinate IDs.
func renderContainerUnit(username, home, envDir string, a App) string {
	return fmt.Sprintf(`# Managed by XCP (ADR-0201). Changes are overwritten.
[Unit]
Description=XCP container app %[1]s of %[2]s
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=%[2]s
Slice=%[3]s
WorkingDirectory=%[4]s
Environment=HOME=%[4]s XDG_RUNTIME_DIR=/run/%[6]s
EnvironmentFile=-%[7]s
RuntimeDirectory=%[6]s
RuntimeDirectoryMode=0700
RuntimeDirectoryPreserve=yes
ExecStartPre=/bin/mkdir -p %[4]s/%[5]s
ExecStart=%[8]s
Restart=on-failure
RestartSec=5
TimeoutStopSec=30
PrivateTmp=yes
ProtectSystem=full
UMask=0027

[Install]
WantedBy=multi-user.target
`, a.ID, username, SliceName(username), home, a.Root, podmanRuntimeDir(username), appEnvFile(envDir, username, a.ID), containerExec(home, a))
}

// subIDRange is the account's own range of subordinate IDs, from its uid.
func subIDRange(uid int) (string, error) {
	start := subIDBase + uid*subIDCount
	if uid < 1 || start+subIDCount-1 > 1<<32-2 {
		return "", fmt.Errorf("uid %d is too large for a range of subordinate IDs", uid)
	}
	return fmt.Sprintf("%d-%d", start, start+subIDCount-1), nil
}

// ensureSubIDs gives the account its range in /etc/subuid and /etc/subgid
// when it has none.
func (a *Accounts) ensureSubIDs(ctx context.Context, username string) error {
	b, err := os.ReadFile(subIDFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(line, username+":") {
			return nil
		}
	}
	u, err := user.Lookup(username)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	r, err := subIDRange(uid)
	if err != nil {
		return err
	}
	_, err = a.Run.Run(ctx, execx.Cmd{Path: UsermodPath, Args: []string{"--add-subuids", r, "--add-subgids", r, "--", username}})
	return err
}

// podmanPull fetches a container app's image as the account.
func (a *Accounts) podmanPull(ctx context.Context, username string, app App) (ToolResult, error) {
	if _, err := os.Stat(PodmanPath); err != nil {
		return ToolResult{}, fmt.Errorf("%w: Podman", ErrNotInstalled)
	}
	if err := a.ensureSubIDs(ctx, username); err != nil {
		return ToolResult{}, err
	}
	cmd := podmanGlobal() + " pull --quiet " + app.Entry + " && " + podmanGlobal() + " image inspect --format '{{.Id}}' " + app.Entry
	rt := podmanRuntimeDir(username)
	return a.runAsWith(ctx, username, "", []string{"/bin/sh", "-c", cmd}, []string{"XDG_RUNTIME_DIR=/run/" + rt}, nil, AppInstallTime, toolOutput,
		[]string{"RuntimeDirectory=" + rt, "RuntimeDirectoryMode=0700", "RuntimeDirectoryPreserve=yes"})
}
