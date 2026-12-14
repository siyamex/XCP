package agent

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// Upgrading MariaDB (ADM-DB-05, ADR-0114). The panel offers what the server's package sources offer (it does not
// change them): a plan, a verified dump of everything, then an upgrade of the MariaDB packages and mariadb-upgrade.
const (
	AptGetPath         = "/usr/bin/apt-get"
	AptCachePath       = "/usr/bin/apt-cache"
	MariaDBUpgradePath = "/usr/bin/mariadb-upgrade"
	// MySQLUpgradeDir keeps the dumps: root's, readable by nobody else, in no folder a backup or a download reaches.
	MySQLUpgradeDir = "/var/backups/xcp-mariadb-upgrade"
	upgradeMaxAge   = 24 * time.Hour
	upgradeKeep     = 3
	upgradeRuntime  = 3 * time.Hour
	dumpMarker      = "-- Dump completed"
)

// ErrUpgrading is returned by MariaDB calls while MariaDB is being upgraded.
var ErrUpgrading = errors.New("MariaDB is being upgraded")

// UpgradeDump is a dump made before an upgrade.
type UpgradeDump struct {
	Name    string
	Bytes   int64
	Created time.Time
}

// UpgradePlan is what an upgrade would start from.
type UpgradePlan struct {
	Installed string
	Candidate string
	Available bool
	DataMB    int64
	FreeMB    int64
	BackupDir string
	Dumps     []UpgradeDump
}

// UpgradeResult is what an upgrade did.
type UpgradeResult struct {
	From, To         string
	PackagesUpgraded bool
	Output           string
}

var dumpNameRe = regexp.MustCompile(`^all-databases-[0-9]{8}T[0-9]{6}Z\.sql\.gz$`)

// mariadbPackages are the only packages an upgrade touches; nothing the caller says reaches apt-get.
var mariadbPackages = []string{"mariadb-server", "mariadb-client"}

func (m *MySQL) upgradeDir() string {
	if m.UpgradeDir != "" {
		return m.UpgradeDir
	}
	return MySQLUpgradeDir
}

// parseAptPolicy reads the installed and candidate versions from "apt-cache policy" output; "" for none.
func parseAptPolicy(out string) (installed, candidate string) {
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "Installed:"); ok {
			installed = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(l, "Candidate:"); ok {
			candidate = strings.TrimSpace(v)
		}
	}
	if installed == "(none)" {
		installed = ""
	}
	if candidate == "(none)" {
		candidate = ""
	}
	return installed, candidate
}

// dirSize adds up the sizes of the files below dir.
func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a file that went away does not count
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func (m *MySQL) dataDir(ctx context.Context, force bool) (version, dir string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	open := m.conn
	if force { // the upgrade itself, while its flag is up
		open = m.connect
	}
	c, err := open(ctx)
	if err != nil {
		return "", "", err
	}
	defer c.Close()
	err = c.QueryRowContext(ctx, "SELECT VERSION(), @@datadir").Scan(&version, &dir)
	return version, dir, err
}

// UpgradePlan reports where an upgrade would start from.
func (m *MySQL) UpgradePlan(ctx context.Context) (UpgradePlan, error) {
	return m.upgradePlan(ctx, false)
}

func (m *MySQL) upgradePlan(ctx context.Context, force bool) (UpgradePlan, error) {
	version, dir, err := m.dataDir(ctx, force)
	if err != nil {
		return UpgradePlan{}, err
	}
	p := UpgradePlan{Installed: version, BackupDir: m.upgradeDir(), DataMB: dirSize(dir) >> 20}
	if m.Run != nil {
		res, err := m.Run.Run(ctx, execx.Cmd{Path: AptCachePath, Args: append([]string{"policy"}, mariadbPackages[0]), Timeout: time.Minute, MaxOutput: 64 << 10})
		if err != nil {
			return p, fmt.Errorf("apt-cache: %w", err)
		}
		inst, cand := parseAptPolicy(string(res.Stdout))
		p.Candidate = cand
		p.Available = cand != "" && cand != inst
	}
	if free, ok := diskFreeBytes(existingParent(p.BackupDir)); ok {
		p.FreeMB = int64(free >> 20) //nolint:gosec // G115: a size in MB fits
	}
	p.Dumps, _ = m.listDumps()
	return p, nil
}

// existingParent is dir, or the nearest folder above it that exists.
func existingParent(dir string) string {
	for dir != "/" && dir != "." {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return dir
}

func (m *MySQL) listDumps() ([]UpgradeDump, error) {
	root, err := fsx.OpenRoot(m.upgradeDir())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer root.Close()
	ents, err := root.ReadDir(".")
	if err != nil {
		return nil, err
	}
	var out []UpgradeDump
	for _, e := range ents {
		if !dumpNameRe.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			out = append(out, UpgradeDump{Name: e.Name(), Bytes: fi.Size(), Created: fi.ModTime().UTC()})
		}
	}
	slices.SortFunc(out, func(a, b UpgradeDump) int { return b.Created.Compare(a.Created) })
	return out, nil
}

// checkDump tells whether a file is a complete dump: a gzip stream that ends with mysqldump's completion marker.
func checkDump(r io.Reader) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("the dump is not readable: %w", err)
	}
	defer zr.Close()
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 1<<20), 512<<20) // a line of a dump can be as long as a row
	var last string
	var n int
	for sc.Scan() {
		n++
		if t := sc.Text(); strings.HasPrefix(t, "--") {
			last = t
		} else if t != "" {
			last = ""
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("the dump is not readable: %w", err)
	}
	if n < 5 || !strings.HasPrefix(last, dumpMarker) {
		return errors.New("the dump is not complete")
	}
	return nil
}

// UpgradeBackup writes a dump of everything in MariaDB (the accounts' databases and the system ones, with the users) and checks it.
func (m *MySQL) UpgradeBackup(ctx context.Context) (UpgradeDump, error) {
	if m.Run == nil {
		return UpgradeDump{}, errors.New("no way to run MariaDB's tools")
	}
	plan, err := m.UpgradePlan(ctx)
	if err != nil {
		return UpgradeDump{}, err
	}
	if plan.FreeMB < plan.DataMB+256 {
		return UpgradeDump{}, &ValidationFailedError{Output: fmt.Sprintf("not enough free space for a dump: %d MB free, the data is %d MB", plan.FreeMB, plan.DataMB)}
	}
	if err := os.MkdirAll(m.upgradeDir(), 0o700); err != nil { //nolint:forbidigo,gosec // G302: a folder; fixed and root-only
		return UpgradeDump{}, err
	}
	if err := os.Chmod(m.upgradeDir(), 0o700); err != nil { //nolint:forbidigo,gosec // G302: a folder; fixed and root-only
		return UpgradeDump{}, err
	}
	root, err := fsx.OpenRoot(m.upgradeDir())
	if err != nil {
		return UpgradeDump{}, err
	}
	defer root.Close()
	name := "all-databases-" + m.now().UTC().Format("20060102T150405Z") + ".sql.gz"
	tmp := name + ".part"
	f, err := root.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return UpgradeDump{}, err
	}
	fail := func(err error) (UpgradeDump, error) {
		f.Close()
		_ = root.Remove(tmp)
		return UpgradeDump{}, err
	}
	gz := gzip.NewWriter(f)
	res, err := m.Run.Run(ctx, execx.Cmd{
		Path: MariaDBDumpPath, Timeout: upgradeRuntime, Stdout: gz, MaxOutput: 64 << 10,
		Args: []string{"--all-databases", "--single-transaction", "--routines", "--triggers", "--events", "--hex-blob", "--default-character-set=utf8mb4", "--protocol=SOCKET", "--socket=" + m.Socket},
	})
	if err != nil {
		return fail(fmt.Errorf("%w: %s", err, strings.TrimSpace(string(res.Stderr))))
	}
	if err := gz.Close(); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	if err := checkDump(f); err != nil {
		return fail(err)
	}
	fi, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	f.Close()
	if err := root.Rename(tmp, name); err != nil {
		_ = root.Remove(tmp)
		return UpgradeDump{}, err
	}
	m.pruneDumps(root, name)
	return UpgradeDump{Name: name, Bytes: fi.Size(), Created: fi.ModTime().UTC()}, nil
}

// pruneDumps keeps the newest few dumps (each holds all the data).
func (m *MySQL) pruneDumps(root *fsx.Root, keepName string) {
	ds, err := m.listDumps()
	if err != nil {
		return
	}
	for i, d := range ds {
		if i >= upgradeKeep && d.Name != keepName {
			_ = root.Remove(d.Name)
		}
	}
}

func lastBytes(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		s = "…" + s[len(s)-n:]
	}
	return s
}

// UpgradeRun upgrades the MariaDB packages when the sources offer newer ones and runs mariadb-upgrade. It needs a dump
// of the last day (made by UpgradeBackup), checked again here. MariaDB calls fail with ErrUpgrading until it ends.
func (m *MySQL) UpgradeRun(ctx context.Context, backupName string) (UpgradeResult, error) {
	if m.Run == nil {
		return UpgradeResult{}, errors.New("no way to run MariaDB's tools")
	}
	if !dumpNameRe.MatchString(backupName) {
		return UpgradeResult{}, invalid("not a dump made for an upgrade")
	}
	root, err := fsx.OpenRoot(m.upgradeDir())
	if err != nil {
		return UpgradeResult{}, invalid("there is no dump: make one first")
	}
	defer root.Close()
	f, err := root.Open(backupName)
	if err != nil {
		return UpgradeResult{}, invalid("there is no such dump: make one first")
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || m.now().Sub(fi.ModTime()) > upgradeMaxAge {
		f.Close()
		return UpgradeResult{}, invalid("the dump is more than a day old: make a new one")
	}
	err = checkDump(f)
	f.Close()
	if err != nil {
		return UpgradeResult{}, invalid("%v", err)
	}
	if !m.upgradeBusy.CompareAndSwap(false, true) {
		return UpgradeResult{}, ErrUpgrading
	}
	defer m.upgradeBusy.Store(false)
	plan, err := m.UpgradePlan(ctx)
	if err != nil {
		return UpgradeResult{}, err
	}
	m.upgrading.Store(true)
	defer m.upgrading.Store(false)
	m.mu.Lock()
	if m.db != nil {
		_ = m.db.Close()
		m.db = nil
	}
	m.mu.Unlock()
	res := UpgradeResult{From: plan.Installed}
	var out strings.Builder
	env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=a")
	if plan.Available {
		for _, args := range [][]string{
			{"update", "-q"},
			append([]string{"install", "-y", "-q", "--only-upgrade", "-o", "Dpkg::Options::=--force-confold"}, mariadbPackages...),
		} {
			r, err := m.Run.Run(ctx, execx.Cmd{Path: AptGetPath, Args: args, Env: env, Timeout: upgradeRuntime, MaxOutput: 256 << 10})
			fmt.Fprintf(&out, "$ apt-get %s\n%s\n", args[0], lastBytes(r.Stdout, 1500))
			if err != nil {
				res.Output = lastBytes([]byte(out.String()), 4000)
				return res, fmt.Errorf("apt-get %s: %w: %s", args[0], err, lastBytes(r.Stderr, 1500))
			}
		}
		res.PackagesUpgraded = true
	}
	// The package restarts MariaDB; make sure it is up, then bring the system tables to this version.
	if err := m.Services.Do(ctx, MySQLUnit, ActionStart); err != nil {
		res.Output = lastBytes([]byte(out.String()), 4000)
		return res, fmt.Errorf("MariaDB does not start: %w", err)
	}
	if err := m.waitSocket(ctx); err != nil {
		res.Output = lastBytes([]byte(out.String()), 4000)
		return res, err
	}
	r, err := m.Run.Run(ctx, execx.Cmd{Path: MariaDBUpgradePath, Args: []string{"--protocol=SOCKET", "--socket=" + m.Socket}, Timeout: upgradeRuntime, MaxOutput: 256 << 10})
	fmt.Fprintf(&out, "$ mariadb-upgrade\n%s\n", lastBytes(append(r.Stdout, r.Stderr...), 2000))
	res.Output = lastBytes([]byte(out.String()), 4000)
	if err != nil {
		return res, fmt.Errorf("mariadb-upgrade: %w", err)
	}
	after, _, err := m.dataDir(ctx, true)
	if err != nil {
		return res, fmt.Errorf("MariaDB does not answer after the upgrade: %w", err)
	}
	res.To = after
	return res, nil
}

// waitSocket waits for MariaDB to accept a connection.
func (m *MySQL) waitSocket(ctx context.Context) error {
	deadline := time.Now().Add(5 * time.Minute)
	for {
		m.mu.Lock()
		if m.db != nil {
			_ = m.db.Close()
			m.db = nil
		}
		m.mu.Unlock()
		_, _, err := m.dataDir(ctx, true)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("MariaDB does not answer: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
