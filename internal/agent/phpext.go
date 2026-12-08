package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// PHP extensions of one account (USR-WEB-03, ADR-0100). PHP-FPM loads its extensions
// once, in the master process, so an account that turns extensions on or off gets
// a PHP-FPM master of its own for each PHP version it uses (a systemd unit with its
// own folder of ini files); every other account stays in the shared one.

// Limits and names.
const (
	maxPHPExt  = 60
	fpmUnitDir = "/etc/systemd/system"
)

var phpExtRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// CheckPHPExtensions validates an account's lists of extensions to turn on and off.
func CheckPHPExtensions(enable, disable []string) error {
	if len(enable)+len(disable) > maxPHPExt {
		return invalid("at most %d PHP extensions", maxPHPExt)
	}
	for _, n := range slices.Concat(enable, disable) {
		if !phpExtRe.MatchString(n) {
			return invalid("%q is not a PHP extension name", n)
		}
	}
	for _, n := range enable {
		if slices.Contains(disable, n) {
			return invalid("%s is both turned on and off", n)
		}
	}
	return nil
}

func hasCustomExt(s Site) bool { return len(s.PHPEnable)+len(s.PHPDisable) > 0 }

// FPMUnit is the unit of an account's own PHP-FPM master for a version.
func FPMUnit(username, version string) string {
	return "xcp-fpm-" + username + "-" + version + ".service"
}

// fpmBin is the php-fpm program of a version.
func (w *Web) fpmBin(v string) string {
	if w.PHPFPMBin != nil {
		return w.PHPFPMBin(v)
	}
	return "/usr/sbin/php-fpm" + v
}

func (w *Web) fpmDir() string {
	if w.FPMDir != "" {
		return w.FPMDir
	}
	return "/etc/xcp/fpm"
}

func (w *Web) fpmUnitDir() string {
	if w.UnitDir != "" {
		return w.UnitDir
	}
	return fpmUnitDir
}

// iniName splits "20-calendar.ini" into its priority and extension name.
func iniName(file string) (prio, name string, ok bool) {
	base := strings.TrimSuffix(file, ".ini")
	if base == file {
		return "", "", false
	}
	prio, name, ok = strings.Cut(base, "-")
	if !ok || prio == "" || name == "" {
		return "", base, true
	}
	return prio, name, true
}

// ExtensionSet is what a PHP version offers.
type ExtensionSet struct {
	Version   string
	Enabled   []string // loaded by default
	Available []string // can be turned on (installed, not loaded by default)
}

// PHPExtensions lists, for every installed PHP-FPM version, the extensions loaded by
// default and those installed but not loaded.
func (w *Web) PHPExtensions() []ExtensionSet {
	var out []ExtensionSet
	for _, v := range w.PHPVersions() {
		set := ExtensionSet{Version: v}
		loaded := map[string]bool{}
		if es, err := os.ReadDir(filepath.Join(w.PHPDir, v, "fpm", "conf.d")); err == nil {
			for _, e := range es {
				if _, name, ok := iniName(e.Name()); ok {
					loaded[name] = true
					set.Enabled = append(set.Enabled, name)
				}
			}
		}
		if es, err := os.ReadDir(filepath.Join(w.PHPDir, v, "mods-available")); err == nil {
			for _, e := range es {
				if name, ok := strings.CutSuffix(e.Name(), ".ini"); ok && phpExtRe.MatchString(name) && !loaded[name] {
					set.Available = append(set.Available, name)
				}
			}
		}
		slices.Sort(set.Enabled)
		slices.Sort(set.Available)
		out = append(out, set)
	}
	return out
}

// extIni is the ini files an account's version loads: the shared ones without
// the extensions turned off, plus those turned on.
func (w *Web) extIni(v string, enable, disable []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	confd := filepath.Join(w.PHPDir, v, "fpm", "conf.d")
	es, err := os.ReadDir(confd)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, e := range es {
		_, name, ok := iniName(e.Name())
		if !ok {
			continue
		}
		have[name] = true
		if slices.Contains(disable, name) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(confd, e.Name())) // follows the link into mods-available
		if err != nil {
			return nil, err
		}
		out[e.Name()] = b
	}
	for _, name := range enable {
		if have[name] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(w.PHPDir, v, "mods-available", name+".ini"))
		if err != nil {
			return nil, invalid("PHP %s has no extension %s installed", v, name)
		}
		prio := "20"
		for line := range strings.SplitSeq(string(b), "\n") {
			if p, ok := strings.CutPrefix(strings.TrimSpace(line), "; priority="); ok && regexp.MustCompile(`^[0-9]{1,3}$`).MatchString(p) {
				prio = p
			}
		}
		out[prio+"-"+name+".ini"] = b
	}
	return out, nil
}

func masterConf(dir, username, v string) []byte {
	return []byte("; Managed by XCP (ADR-0100): this account's own PHP-FPM master.\n[global]\n" +
		"pid = /run/php/xcp-fpm-" + username + "-" + v + ".pid\n" +
		"error_log = syslog\nsyslog.ident = xcp-fpm-" + username + "\n" +
		"daemonize = no\n" +
		"include = " + dir + "/pool.d/*.conf\n")
}

func masterUnit(username, v, dir string) []byte {
	return []byte("# Managed by XCP (ADR-0100). Do not edit.\n[Unit]\nDescription=XCP PHP-FPM " + v + " for " + username + " (its own extensions)\n" +
		"After=network.target\n\n[Service]\nType=notify\nEnvironment=PHP_INI_SCAN_DIR=" + dir + "/conf.d\n" +
		"ExecStart=/usr/sbin/php-fpm" + v + " --nodaemonize --fpm-config " + dir + "/php-fpm.conf\n" +
		"ExecReload=/bin/kill -USR2 $MAINPID\nRuntimeDirectory=php\nRuntimeDirectoryPreserve=yes\nRestart=on-failure\n\n" +
		"[Install]\nWantedBy=multi-user.target\n")
}

// writeTree makes the folder hold exactly the wanted files; it reports whether anything changed.
func writeTree(dir string, want map[string][]byte, sub string, mode fs.FileMode) (bool, error) {
	full := filepath.Join(dir, sub)
	if err := os.MkdirAll(full, 0o755); err != nil { //nolint:gosec // G301: read by PHP-FPM's workers' master only, root-owned
		return false, err
	}
	root, err := fsx.OpenRoot(full)
	if err != nil {
		return false, err
	}
	defer root.Close()
	changed := false
	es, err := root.ReadDir(".")
	if err != nil {
		return false, err
	}
	for _, e := range es {
		if _, ok := want[e.Name()]; !ok {
			if err := root.Remove(e.Name()); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	for name, content := range want {
		old, err := root.ReadFile(name, MaxManagedFileSize)
		if err == nil && bytes.Equal(old, content) {
			continue
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return changed, err
		}
		if err := root.WriteFileAtomic(name, content, mode); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// syncMaster makes the account's own PHP-FPM master for a version: its ini files, its
// configuration with the pool, and its unit; it is checked with php-fpm itself and
// reloaded (or started) when anything changed.
func (w *Web) syncMaster(ctx context.Context, s Site, v string, pool []byte) error {
	dir := filepath.Join(w.fpmDir(), s.Username, v)
	ini, err := w.extIni(v, s.PHPEnable, s.PHPDisable)
	if err != nil {
		return err
	}
	c1, err := writeTree(dir, ini, "conf.d", 0o644)
	if err != nil {
		return err
	}
	c2, err := writeOne(dir, "php-fpm.conf", masterConf(dir, s.Username, v), 0o644)
	if err != nil {
		return err
	}
	c3, err := writeTree(dir, map[string][]byte{"xcp-" + s.Username + ".conf": pool}, "pool.d", 0o644)
	if err != nil {
		return err
	}
	res, err := w.Run.Run(ctx, execx.Cmd{
		Path: w.fpmBin(v), Args: []string{"-t", "--fpm-config", filepath.Join(dir, "php-fpm.conf")},
		Env: append(slices.Clone(execx.SafeEnv), "PHP_INI_SCAN_DIR="+filepath.Join(dir, "conf.d")),
	})
	var ee *execx.ExitError
	if errors.As(err, &ee) {
		return &ValidationFailedError{Output: strings.TrimSpace(string(res.Stderr) + "\n" + string(res.Stdout))}
	}
	if err != nil {
		return err
	}
	unit := FPMUnit(s.Username, v)
	cu, err := writeOne(w.fpmUnitDir(), unit, masterUnit(s.Username, v, dir), 0o644)
	if err != nil {
		return err
	}
	return w.startMaster(ctx, unit, c1 || c2 || c3 || cu)
}

// startMaster enables and starts the unit, or reloads it when its files changed.
func (w *Web) startMaster(ctx context.Context, unit string, changed bool) error {
	if err := w.Services.Do(ctx, "", ActionDaemonReload); err != nil {
		return err
	}
	if err := w.Services.Do(ctx, unit, ActionEnable); err != nil {
		return err
	}
	act := ActionReloadOrRestart
	if changed {
		act = ActionRestart // new extensions are read at start, not at reload
	}
	if err := w.Services.Do(ctx, unit, act); err != nil {
		return fmt.Errorf("start %s: %w", unit, err)
	}
	return nil
}

// dropMaster stops and removes an account's own master of a version, if it has one.
func (w *Web) dropMaster(ctx context.Context, username, v string) error {
	dir := filepath.Join(w.fpmDir(), username, v)
	unitFile := filepath.Join(w.fpmUnitDir(), FPMUnit(username, v))
	_, derr := os.Lstat(dir)
	_, uerr := os.Lstat(unitFile)
	if errors.Is(derr, fs.ErrNotExist) && errors.Is(uerr, fs.ErrNotExist) {
		return nil
	}
	unit := FPMUnit(username, v)
	_ = w.Services.Do(ctx, unit, ActionStop)
	_ = w.Services.Do(ctx, unit, ActionDisable)
	if err := os.Remove(unitFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(w.fpmDir(), username)) // empty now
	return w.Services.Do(ctx, "", ActionDaemonReload)
}

// writeOne writes one file of a folder if it is not there with that content, without touching the others.
func writeOne(dir, name string, content []byte, mode fs.FileMode) (bool, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: root-owned, read by systemd and PHP-FPM
		return false, err
	}
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	old, err := root.ReadFile(name, MaxManagedFileSize)
	if err == nil && bytes.Equal(old, content) {
		return false, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return true, root.WriteFileAtomic(name, content, mode)
}
