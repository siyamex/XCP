package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// The resolvers the server itself uses (ADM-SRV-03) and its clock's network
// time (ADM-SRV-04), through systemd-resolved and systemd-timesyncd: XCP
// writes a drop-in of its own and restarts the service.
const (
	ResolvedConfDir  = "/etc/systemd/resolved.conf.d"
	ResolvedRunConf  = "/run/systemd/resolve/resolv.conf" // the upstream servers in use
	TimesyncdConfDir = "/etc/systemd/timesyncd.conf.d"
	dropInName       = "xcp.conf"
	resolvedService  = "systemd-resolved.service"
	timesyncdService = "systemd-timesyncd.service"
	MaxResolvers     = 3
	MaxNTPServers    = 4
)

func (h *HostConfig) resolvedDir() string {
	if h.ResolvedDir != "" {
		return h.ResolvedDir
	}
	return ResolvedConfDir
}

func (h *HostConfig) resolvRun() string {
	if h.ResolvRun != "" {
		return h.ResolvRun
	}
	return ResolvedRunConf
}

func (h *HostConfig) timesyncdDir() string {
	if h.TimesyncdDir != "" {
		return h.TimesyncdDir
	}
	return TimesyncdConfDir
}

// Resolvers are the server's own DNS resolvers.
type Resolvers struct {
	Configured []string // XCP's choice; none: the system's (DHCP, cloud image)
	InUse      []string // what systemd-resolved uses now
}

// dropInValues reads "Key=a b c" from an XCP drop-in.
func dropInValues(dir, key string) []string {
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	b, err := root.ReadFile(dropInName, 64<<10)
	if err != nil {
		return nil
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok {
			return strings.Fields(v)
		}
	}
	return nil
}

// Resolvers returns the configured and the effective resolvers.
func (h *HostConfig) Resolvers() Resolvers {
	r := Resolvers{Configured: dropInValues(h.resolvedDir(), "DNS"), InUse: []string{}}
	if b, err := os.ReadFile(h.resolvRun()); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] == "nameserver" {
				r.InUse = append(r.InUse, f[1])
			}
		}
	}
	if r.Configured == nil {
		r.Configured = []string{}
	}
	return r
}

// CheckResolvers validates resolver addresses (the panel uses it too).
func CheckResolvers(servers []string) error {
	if len(servers) > MaxResolvers {
		return invalid("at most %d resolvers", MaxResolvers)
	}
	seen := map[string]bool{}
	for _, s := range servers {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() || a.String() != s {
			return invalid("%q is not an IP address", s)
		}
		if seen[s] {
			return invalid("%s is listed twice", s)
		}
		seen[s] = true
	}
	return nil
}

// SetResolvers makes systemd-resolved use these servers (none: the
// system's again) and restarts it.
func (h *HostConfig) SetResolvers(ctx context.Context, servers []string) (bool, error) {
	if err := CheckResolvers(servers); err != nil {
		return false, err
	}
	if len(servers) > 0 && !unitInstalled(resolvedService) {
		return false, fmt.Errorf("%w: systemd-resolved is not installed on this server", ErrNotInstalled)
	}
	content := ""
	if len(servers) > 0 {
		content = "# Managed by XCP (ADM-SRV-03). Changes are overwritten.\n[Resolve]\nDNS=" + strings.Join(servers, " ") + "\n"
	}
	return h.dropIn(ctx, h.resolvedDir(), content, resolvedService)
}

// systemUnitDirs are where systemd looks for installed units (tests change it).
var systemUnitDirs = []string{"/usr/lib/systemd/system", "/lib/systemd/system", "/etc/systemd/system"}

// unitInstalled reports whether a service's unit file is on this server. A
// minimal image, such as a container's, may have no systemd-resolved or
// systemd-timesyncd.
func unitInstalled(unit string) bool {
	for _, d := range systemUnitDirs {
		if _, err := os.Stat(filepath.Join(d, unit)); err == nil {
			return true
		}
	}
	return false
}

// dropIn writes (or with no content removes) an XCP drop-in and restarts
// the service when it changed.
func (h *HostConfig) dropIn(ctx context.Context, dir, content, service string) (bool, error) {
	var changed bool
	if content == "" {
		err := os.Remove(filepath.Join(dir, dropInName))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		changed = err == nil
	} else {
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: systemd-resolved and -timesyncd run as their own users and read it
			return false, err
		}
		var err error
		if changed, err = writeFile(dir, dropInName, content, 0o644, ""); err != nil {
			return false, err
		}
	}
	if !changed || h.Run == nil {
		return changed, nil
	}
	if !unitInstalled(service) {
		return true, nil // nothing to restart: the drop-in was only removed
	}
	if _, err := h.Run.Run(ctx, execx.Cmd{Path: SystemctlPath, Args: []string{"restart", service}}); err != nil {
		return true, err
	}
	return true, nil
}

// TimeSync is the clock's network time.
type TimeSync struct {
	Enabled      bool // timesyncd keeps the clock
	Synchronized bool
	CanNTP       bool // a network time service is installed
	Server       string
	Address      string
	Poll         string // how often it asks, like "34min 8s"
	Servers      []string
	Now          time.Time
	Timezone     string
}

func keyValues(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			m[k] = v
		}
	}
	return m
}

// TimeSync reads timedatectl's view of the clock.
func (h *HostConfig) TimeSync(ctx context.Context) (TimeSync, error) {
	t := TimeSync{Now: time.Now(), Servers: dropInValues(h.timesyncdDir(), "NTP")}
	if t.Servers == nil {
		t.Servers = []string{}
	}
	res, err := h.Run.Run(ctx, execx.Cmd{Path: TimedatectlPath, Args: []string{"show"}})
	if err != nil {
		return t, err
	}
	m := keyValues(string(res.Stdout))
	t.Enabled, t.Synchronized, t.CanNTP, t.Timezone = m["NTP"] == "yes", m["NTPSynchronized"] == "yes", m["CanNTP"] == "yes", m["Timezone"]
	if res, err := h.Run.Run(ctx, execx.Cmd{Path: TimedatectlPath, Args: []string{"show-timesync"}}); err == nil {
		m := keyValues(string(res.Stdout))
		t.Server, t.Address, t.Poll = m["ServerName"], m["ServerAddress"], m["PollIntervalUSec"]
	}
	return t, nil
}

// CheckNTPServers validates time server names or addresses.
func CheckNTPServers(servers []string) error {
	if len(servers) > MaxNTPServers {
		return invalid("at most %d time servers", MaxNTPServers)
	}
	for _, s := range servers {
		if a, err := netip.ParseAddr(s); err == nil && a.String() == s && a.Zone() == "" {
			continue
		}
		if n, err := validate.Domain(s); err != nil || n != s {
			return invalid("%q is not a host name or IP address", s)
		}
	}
	return nil
}

// SetTimeSync turns network time on or off and sets its servers (none:
// the system's).
func (h *HostConfig) SetTimeSync(ctx context.Context, enabled bool, servers []string) (bool, error) {
	if err := CheckNTPServers(servers); err != nil {
		return false, err
	}
	if !unitInstalled(timesyncdService) {
		return false, fmt.Errorf("%w: systemd-timesyncd is not installed on this server", ErrNotInstalled)
	}
	content := ""
	if len(servers) > 0 {
		content = "# Managed by XCP (ADM-SRV-04). Changes are overwritten.\n[Time]\nNTP=" + strings.Join(servers, " ") + "\n"
	}
	changed, err := h.dropIn(ctx, h.timesyncdDir(), content, timesyncdService)
	if err != nil {
		return changed, err
	}
	cur, err := h.TimeSync(ctx)
	if err != nil {
		return changed, err
	}
	if cur.Enabled != enabled {
		v := "false"
		if enabled {
			v = "true"
		}
		if _, err := h.Run.Run(ctx, execx.Cmd{Path: TimedatectlPath, Args: []string{"set-ntp", v}}); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}
