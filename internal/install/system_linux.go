//go:build linux

package install

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/execx"
)

// Programs the installer runs.
const (
	useraddPath   = "/usr/sbin/useradd"
	usermodPath   = "/usr/sbin/usermod"
	idPath        = "/usr/bin/id"
	systemctlPath = "/usr/bin/systemctl"
	xcpctlPath    = "/usr/bin/xcpctl"
	aptGetPath    = "/usr/bin/apt-get"
	a2enmodPath   = "/usr/sbin/a2enmod"
	a2ensitePath  = "/usr/sbin/a2ensite"
	runuserPath   = "/usr/sbin/runuser"
	phpPath       = "/usr/bin/php"
)

// LinuxSystem is the real System for Ubuntu/Debian.
type LinuxSystem struct {
	run  *execx.Runner
	rhel bool // AlmaLinux or Rocky Linux 9 (ADR-0167)
}

// NewLinuxSystem returns the production System.
func NewLinuxSystem() (*LinuxSystem, error) {
	r, err := execx.NewRunner(useraddPath, usermodPath, idPath, systemctlPath, xcpctlPath, aptGetPath, a2enmodPath, a2ensitePath, runuserPath, dnfPath, tmpfilesPath, python3Path, radicaleVenv+"/bin/pip")
	if err != nil {
		return nil, err
	}
	syscall.Umask(0o022) // a stricter one of the root shell would hide phpMyAdmin, webmail and wp from Apache and the accounts
	return &LinuxSystem{run: r, rhel: isRHEL()}, nil
}

// EnsureSystemUser implements System.
func (s *LinuxSystem) EnsureSystemUser(ctx context.Context, name, home string) (bool, error) {
	if _, err := user.Lookup(name); err == nil {
		return false, nil
	}
	_, err := s.run.Run(ctx, execx.Cmd{Path: useraddPath, Args: []string{
		"--system", "--user-group", "--no-create-home", "--home-dir", home,
		"--shell", "/usr/sbin/nologin", "--comment", "XCP panel", "--", name,
	}})
	return err == nil, err
}

// LookupIDs implements System.
func (s *LinuxSystem) LookupIDs(name string) (int, int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return -1, -1, err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	return uid, gid, errors.Join(err1, err2)
}

// LookupGroup implements System.
func (s *LinuxSystem) LookupGroup(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return -1, err
	}
	return strconv.Atoi(g.Gid)
}

// Chown implements System. It never follows symlinks.
func (s *LinuxSystem) Chown(path string, uid, gid int) error { return os.Lchown(path, uid, gid) }

// Systemctl implements System.
func (s *LinuxSystem) Systemctl(ctx context.Context, args ...string) error {
	if s.rhel {
		args = rhelUnits(args)
	}
	_, err := s.run.Run(ctx, execx.Cmd{Path: systemctlPath, Args: args, Timeout: 2 * time.Minute})
	return err
}

// CreateFirstAdmin implements System via `xcpctl admin create --if-none`,
// which switches to the service user before touching the database.
func (s *LinuxSystem) CreateFirstAdmin(ctx context.Context, username, password string, mustChange bool) (bool, error) {
	args := []string{"admin", "create", "--config", ConfigFile, "--username", username, "--if-none"}
	if mustChange {
		args = append(args, "--must-change")
	}
	res, err := s.run.Run(ctx, execx.Cmd{Path: xcpctlPath, Args: args, Stdin: strings.NewReader(password + "\n")})
	if err != nil {
		return false, err
	}
	return strings.Contains(string(res.Stdout), "created admin login"), nil
}

// WaitHealthy implements System: it polls the health URL for up to a minute.
func (s *LinuxSystem) WaitHealthy(ctx context.Context, url string, caPEM []byte) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return errors.New("panel certificate is not valid PEM")
	}
	hc := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool},
	}}
	deadline := time.Now().Add(time.Minute)
	var last error
	for time.Now().Before(deadline) {
		resp, err := hc.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("status %s", resp.Status)
		}
		last = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("xcp-api did not become healthy at %s: %w (see: journalctl -u xcp-api)", url, last)
}

// fpmUnits returns the systemd units of the installed PHP-FPM versions.
func fpmUnits() []string {
	var units []string
	bins, _ := filepath.Glob("/usr/sbin/php-fpm[0-9]*")
	for _, b := range bins {
		units = append(units, "php"+strings.TrimPrefix(filepath.Base(b), "php-fpm")+"-fpm.service")
	}
	return units
}

// webStackInstalled reports whether Apache and at least one PHP-FPM exist.
func webStackInstalled() bool {
	if _, err := os.Stat("/usr/sbin/apachectl"); err != nil {
		return false
	}
	return len(fpmUnits()) > 0
}

// InstallWebStack implements System.
func (s *LinuxSystem) InstallWebStack(ctx context.Context) (bool, error) {
	if s.rhel {
		return s.installWebStackRHEL(ctx)
	}
	installed := false
	if !webStackInstalled() {
		env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
		// On a freshly booted server unattended-upgrades often holds the
		// package lock for a few minutes: wait for it instead of failing.
		lock := []string{"-o", "DPkg::Lock::Timeout=600"}
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(lock, "update", "-q"), Env: env, Timeout: 20 * time.Minute,
		}); err != nil {
			return false, fmt.Errorf("apt-get update: %w", err)
		}
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(lock, "install", "-y", "-q", "--no-install-recommends", "apache2", "php-fpm"),
			Env: env, Timeout: 30 * time.Minute,
		}); err != nil {
			return false, fmt.Errorf("apt-get install apache2 php-fpm: %w", err)
		}
		installed = true
	}
	s.installDevTools(ctx)
	mods := []string{"-q", "proxy_fcgi", "setenvif", "rewrite", "headers", "ssl", "deflate", "expires", "proxy_http", "status"}
	if _, err := os.Stat(agent.ModSecModule); err != nil {
		// The web application firewall, off until a site turns it on (ADR-0064).
		env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: []string{"-o", "DPkg::Lock::Timeout=600", "install", "-y", "-q", "--no-install-recommends", "libapache2-mod-security2", "modsecurity-crs"},
			Env: env, Timeout: 30 * time.Minute,
		}); err != nil {
			return installed, fmt.Errorf("apt-get install libapache2-mod-security2 modsecurity-crs: %w", err)
		}
		installed = true
	}
	mods = append(mods, "security2")
	if _, err := s.run.Run(ctx, execx.Cmd{Path: a2enmodPath, Args: mods}); err != nil {
		return installed, fmt.Errorf("a2enmod: %w", err)
	}
	// Packages normally start their services, but not where a policy-rc.d
	// forbids it (containers, some images), and an admin may have stopped one.
	return installed, s.Systemctl(ctx, append([]string{"enable", "--now", "apache2.service"}, fpmUnits()...)...)
}

// pdnsSchema comes with pdns-backend-sqlite3.
const pdnsSchema = "/usr/share/pdns-backend-sqlite3/schema/schema.sqlite3.sql"

// InstallDNSServer implements System.
func (s *LinuxSystem) InstallDNSServer(ctx context.Context) (bool, error) {
	if s.rhel {
		return s.installDNSRHEL(ctx)
	}
	if _, err := os.Stat("/usr/sbin/pdns_server"); err == nil {
		if _, err := os.Stat(pdnsSchema); err == nil {
			return false, nil
		}
	}
	env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: []string{"-o", "DPkg::Lock::Timeout=600", "update", "-q"}, Env: env, Timeout: 20 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get update: %w", err)
	}
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: []string{"-o", "DPkg::Lock::Timeout=600", "install", "-y", "-q", "--no-install-recommends", "pdns-server", "pdns-backend-sqlite3"},
		Env: env, Timeout: 30 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get install pdns-server pdns-backend-sqlite3: %w", err)
	}
	return true, nil
}

// InstallBind implements System.
func (s *LinuxSystem) InstallBind(ctx context.Context) (bool, error) {
	if _, err := os.Stat("/usr/sbin/named"); err == nil {
		if _, err := os.Stat("/usr/bin/named-checkzone"); err == nil {
			return false, nil
		}
	}
	env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: []string{"-o", "DPkg::Lock::Timeout=600", "update", "-q"}, Env: env, Timeout: 20 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get update: %w", err)
	}
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: []string{"-o", "DPkg::Lock::Timeout=600", "install", "-y", "-q", "--no-install-recommends", "bind9", "bind9-utils"},
		Env: env, Timeout: 30 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get install bind9 bind9-utils: %w", err)
	}
	return true, nil
}

// PDNSSchema implements System.
func (s *LinuxSystem) PDNSSchema() ([]byte, error) {
	for _, p := range pdnsSchemas {
		if b, err := os.ReadFile(p); err == nil {
			return b, nil
		}
	}
	return nil, fmt.Errorf("no PowerDNS SQLite schema in %s", strings.Join(pdnsSchemas, ", "))
}

// EnableApacheSite implements System.
func (s *LinuxSystem) EnableApacheSite(ctx context.Context) error {
	if s.rhel { // httpd includes the site already (ADR-0167)
		return s.Systemctl(ctx, "reload-or-restart", "apache2.service")
	}
	if _, err := s.run.Run(ctx, execx.Cmd{Path: a2ensitePath, Args: []string{"-q", "xcp"}}); err != nil {
		return fmt.Errorf("a2ensite xcp: %w", err)
	}
	return s.Systemctl(ctx, "reload-or-restart", "apache2.service")
}

// databaseInstalled reports whether MariaDB and PHP's MySQL extension exist.
func databaseInstalled() bool {
	if _, err := os.Stat("/usr/sbin/mariadbd"); err != nil {
		return false
	}
	ini, _ := filepath.Glob("/etc/php/*/mods-available/mysqli.ini")
	return len(ini) > 0
}

// InstallDatabaseServer implements System.
func (s *LinuxSystem) InstallDatabaseServer(ctx context.Context) (bool, error) {
	if s.rhel {
		return s.installDatabaseRHEL(ctx)
	}
	installed := false
	if !databaseInstalled() {
		env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
		lock := []string{"-o", "DPkg::Lock::Timeout=600"}
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(lock, "update", "-q"), Env: env, Timeout: 20 * time.Minute,
		}); err != nil {
			return false, fmt.Errorf("apt-get update: %w", err)
		}
		pkgs := []string{"mariadb-server", "php-mysql", "php-mbstring", "php-xml", "php-gd", "php-zip", "php-curl", "php-intl"}
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(append(lock, "install", "-y", "-q", "--no-install-recommends"), pkgs...),
			Env: env, Timeout: 30 * time.Minute,
		}); err != nil {
			return false, fmt.Errorf("apt-get install %s: %w", strings.Join(pkgs, " "), err)
		}
		installed = true
		// PHP-FPM loads new extensions only when it restarts.
		if units := fpmUnits(); len(units) > 0 {
			if err := s.Systemctl(ctx, append([]string{"reload-or-restart"}, units...)...); err != nil {
				return installed, err
			}
		}
	}
	return installed, s.Systemctl(ctx, "enable", "--now", "mariadb.service")
}

// InstallBase implements System. Minimal images (containers) lack D-Bus;
// Ubuntu servers have it.
func (s *LinuxSystem) InstallBase(ctx context.Context) (bool, error) {
	if s.rhel {
		return s.installBaseRHEL(ctx)
	}
	installed := false
	var pkgs []string
	if _, err := os.Stat("/usr/bin/dbus-daemon"); err != nil {
		pkgs = append(pkgs, "dbus")
	}
	if _, err := os.Stat("/usr/sbin/nft"); err != nil {
		pkgs = append(pkgs, "nftables") // the firewall (ADR-0017)
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		pkgs = append(pkgs, "bubblewrap") // the jailed shell (ADR-0041)
	}
	if _, err := os.Stat("/usr/bin/goaccess"); err != nil {
		pkgs = append(pkgs, "goaccess") // visitor reports (ADR-0049)
	}
	if _, err := os.Stat("/usr/bin/rclone"); err != nil {
		pkgs = append(pkgs, "rclone") // FTP, Google Drive and Dropbox backup destinations (ADR-0052)
	}
	if _, err := os.Stat(agent.GitPath); err != nil {
		pkgs = append(pkgs, "git") // Git deployment (USR-APP-06)
	}
	newNginx := false
	if _, err := os.Stat(agent.NginxBin); err != nil {
		pkgs = append(pkgs, "nginx") // Nginx in front of Apache, off until the admin turns it on (ADM-WEB-01)
		newNginx = true
	}
	if _, err := os.Stat(agent.NodePath); err != nil {
		pkgs = append(pkgs, "nodejs", "npm") // Node.js apps (ADR-0059)
	}
	if _, err := os.Stat("/usr/lib/python3/dist-packages/pip"); err != nil {
		pkgs = append(pkgs, "python3-venv", "python3-pip") // Python apps (ADR-0059)
	}
	if _, err := os.Stat(agent.BundlePath); err != nil {
		pkgs = append(pkgs, "ruby", "ruby-bundler", "ruby-dev", "build-essential") // Ruby apps; puma and other gems build C code (ADR-0194)
	}
	if _, err := os.Stat(agent.PodmanPath); err != nil {
		pkgs = append(pkgs, "podman", "uidmap", "slirp4netns", "passt") // container apps, rootless as the account (ADR-0201)
	}
	newRedis := false
	if _, err := os.Stat(agent.RedisServerPath); err != nil {
		pkgs = append(pkgs, "redis-server") // a Redis per account (ADR-0065); the shared one stays off
		newRedis = true
	}
	if m, _ := filepath.Glob("/etc/php/*/mods-available/redis.ini"); len(m) == 0 {
		pkgs = append(pkgs, "php-redis") // PHP's client for it
	}
	newMemcached := false
	if _, err := os.Stat(agent.MemcachedPath); err != nil {
		pkgs = append(pkgs, "memcached") // or a Memcached per account (ADR-0240); the shared one stays off
		newMemcached = true
	}
	if m, _ := filepath.Glob("/etc/php/*/mods-available/memcached.ini"); len(m) == 0 {
		pkgs = append(pkgs, "php-memcached")
	}
	if m, _ := filepath.Glob("/etc/php/*/mods-available/pgsql.ini"); len(m) == 0 {
		pkgs = append(pkgs, "php-pgsql") // for the accounts' sites and Adminer
	}
	newPG := false
	if _, err := os.Stat(agent.PsqlPath); err != nil {
		pkgs = append(pkgs, "postgresql") // PostgreSQL, off until the admin turns it on (ADR-0058)
		newPG = true
	}
	newClam := false
	if _, err := os.Stat(agent.ClamdBin); err != nil {
		pkgs = append(pkgs, "clamav-daemon", "clamav-freshclam") // mail antivirus, off until the admin turns it on (ADM-MAIL-06)
		newClam = true
	}
	if _, err := os.Stat(agent.ClamdscanPath); err != nil {
		pkgs = append(pkgs, "clamdscan") // the malware scanner's client (ADR-0066)
	}
	if len(pkgs) > 0 {
		env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
		lock := []string{"-o", "DPkg::Lock::Timeout=600"}
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(lock, "update", "-q"), Env: env, Timeout: 20 * time.Minute,
		}); err != nil {
			return false, fmt.Errorf("apt-get update: %w", err)
		}
		// Nginx's package would start it on port 80, which Apache has:
		// keep packages from starting services while they install.
		policy := "/usr/sbin/policy-rc.d"
		ownPolicy := false
		if _, err := os.Stat(policy); (newNginx || newPG) && errors.Is(err, os.ErrNotExist) {
			if err := os.WriteFile(policy, []byte("#!/bin/sh\n# Written by xcp-install for one apt-get run.\nexit 101\n"), 0o755); err != nil { //nolint:forbidigo,gosec // G306: a script apt runs
				return false, err
			}
			ownPolicy = true
		}
		_, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(append(lock, "install", "-y", "-q", "--no-install-recommends"), pkgs...), Env: env, Timeout: 30 * time.Minute,
		})
		if ownPolicy {
			_ = os.Remove(policy)
		}
		if err != nil {
			return false, fmt.Errorf("apt-get install %v: %w", pkgs, err)
		}
		installed = true
		if newNginx {
			_ = os.Remove("/etc/nginx/sites-enabled/default") // XCP writes its own when it is turned on
			if err := s.Systemctl(ctx, "disable", "--now", agent.NginxUnit); err != nil {
				return true, err
			}
		}
		if newRedis {
			if err := s.Systemctl(ctx, "disable", "--now", "redis-server.service"); err != nil {
				return true, err
			}
		}
		if newMemcached {
			if err := s.Systemctl(ctx, "disable", "--now", "memcached.service"); err != nil {
				return true, err
			}
		}
		if newPG {
			// The package makes the main cluster; it stays off until the database settings turn it on.
			if err := s.Systemctl(ctx, "disable", "--now", agent.PGUnit); err != nil {
				return true, err
			}
		}
		if newClam {
			// The packages start ClamAV; it stays off until the mail settings turn it on.
			if err := s.Systemctl(ctx, "disable", "--now", agent.ClamdUnit, agent.FreshclamUnit); err != nil {
				return true, err
			}
		}
	}
	return installed, s.Systemctl(ctx, "start", "dbus.socket", "dbus.service")
}

// PHPFPMVersions implements System.
func (s *LinuxSystem) PHPFPMVersions() []string {
	var out []string
	bins, _ := filepath.Glob("/usr/sbin/php-fpm[0-9]*")
	for _, b := range bins {
		out = append(out, strings.TrimPrefix(filepath.Base(b), "php-fpm"))
	}
	return out
}

// Download implements System.
func (s *LinuxSystem) Download(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	// Some servers label a .tar.gz as gzip encoding; without this Go would unpack it on the way.
	req.Header.Set("Accept-Encoding", "identity")
	hc := &http.Client{Timeout: 10 * time.Minute}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("download %s: larger than %d bytes", url, maxBytes)
	}
	return b, nil
}

// InstallMailman implements System: the core and its REST API only (the web interface and archives need Django and a database of their
// own). Postfix joins Mailman's group to read the map of list addresses, which Mailman keeps readable for that group only.
func (s *LinuxSystem) InstallMailman(ctx context.Context) (bool, error) {
	installed := false
	if _, err := os.Stat("/usr/bin/mailman"); err != nil {
		env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
		lock := []string{"-o", "DPkg::Lock::Timeout=600"}
		if _, err := s.run.Run(ctx, execx.Cmd{Path: aptGetPath, Args: append(lock, "update", "-q"), Env: env, Timeout: 20 * time.Minute}); err != nil {
			return false, fmt.Errorf("apt-get update: %w", err)
		}
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: append(lock, "install", "-y", "-q", "--no-install-recommends", "mailman3"), Env: env, Timeout: 30 * time.Minute,
		}); err != nil {
			return false, fmt.Errorf("apt-get install mailman3: %w", err)
		}
		installed = true
	}
	if out, err := s.run.Run(ctx, execx.Cmd{Path: idPath, Args: []string{"-nG", "postfix"}}); err == nil && !slices.Contains(strings.Fields(string(out.Stdout)), "list") {
		if _, err := s.run.Run(ctx, execx.Cmd{Path: usermodPath, Args: []string{"-aG", "list", "postfix"}}); err != nil {
			return installed, fmt.Errorf("usermod -aG list postfix: %w", err)
		}
		installed = true // Postfix must restart to have the group
	}
	return installed, nil
}

// InstallMailServer implements System. Postfix's own setup questions are
// skipped: XCP writes its whole configuration.
func (s *LinuxSystem) InstallMailServer(ctx context.Context) (bool, error) {
	if s.rhel {
		return s.installMailRHEL(ctx)
	}
	have := true
	for _, p := range []string{"/usr/sbin/postfix", "/usr/bin/rspamd", "/usr/lib/dovecot/lmtp", "/usr/lib/dovecot/imap", "/usr/lib/dovecot/pop3", "/usr/bin/redis-server", "/usr/bin/sievec", "/usr/bin/radicale"} {
		if _, err := os.Stat(p); err != nil {
			have = false
		}
	}
	for _, ext := range []string{"intl", "pdo_sqlite", "mbstring", "dom"} {
		if ini, _ := filepath.Glob("/etc/php/*/mods-available/" + ext + ".ini"); len(ini) == 0 {
			have = false
		}
	}
	if have {
		return false, nil
	}
	env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
	lock := []string{"-o", "DPkg::Lock::Timeout=600"}
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: append(lock, "update", "-q"), Env: env, Timeout: 20 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get update: %w", err)
	}
	pkgs := []string{
		"postfix", "dovecot-core", "dovecot-imapd", "dovecot-pop3d", "dovecot-lmtpd", "dovecot-sieve", "rspamd", "redis-server",
		"php-intl", "php-sqlite3", "php-mbstring", "php-xml", // for Roundcube
		"radicale", // calendars and contacts (CalDAV, CardDAV)
	}
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: append(append(lock, "install", "-y", "-q", "--no-install-recommends"), pkgs...),
		Env: env, Timeout: 30 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get install %s: %w", strings.Join(pkgs, " "), err)
	}
	// PHP-FPM loads new extensions only when it restarts.
	if units := fpmUnits(); len(units) > 0 {
		if err := s.Systemctl(ctx, append([]string{"reload-or-restart"}, units...)...); err != nil {
			return true, err
		}
	}
	return true, nil
}

const inetdPath = "/usr/sbin/inetd"

// InstallFTPServer implements System. The package starts Pure-FTPd through
// its SysV script and pulls in openbsd-inetd; both are stopped, XCP's own
// unit runs Pure-FTPd (ADR-0010).
func (s *LinuxSystem) InstallFTPServer(ctx context.Context) (bool, error) {
	if s.rhel {
		if _, err := os.Stat(agent.FTPBinary); err == nil {
			return false, nil
		}
		return s.installFTPRHEL(ctx)
	}
	if _, err := os.Stat(agent.FTPBinary); err == nil {
		return false, nil
	}
	_, err := os.Stat(inetdPath)
	hadInetd := err == nil
	env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
	lock := []string{"-o", "DPkg::Lock::Timeout=600"}
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: append(lock, "update", "-q"), Env: env, Timeout: 20 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get update: %w", err)
	}
	if _, err := s.run.Run(ctx, execx.Cmd{
		Path: aptGetPath, Args: append(lock, "install", "-y", "-q", "--no-install-recommends", "pure-ftpd"), Env: env, Timeout: 30 * time.Minute,
	}); err != nil {
		return false, fmt.Errorf("apt-get install pure-ftpd: %w", err)
	}
	if err := s.Systemctl(ctx, "stop", "pure-ftpd.service"); err != nil {
		return true, err
	}
	// inetd came only for the package's dependency: nothing uses it.
	if _, err := os.Stat(inetdPath); err == nil && !hadInetd {
		if err := s.Systemctl(ctx, "disable", "--now", "inetd.service"); err != nil {
			return true, err
		}
	}
	return true, nil
}

// UpdateRoundcubeDB implements System with Roundcube's own updater.
func (s *LinuxSystem) UpdateRoundcubeDB(ctx context.Context) error {
	_, err := s.run.Run(ctx, execx.Cmd{
		Path: runuserPath, Timeout: 10 * time.Minute,
		Args: []string{"-u", agent.WebmailUser, "--", phpPath, RCDir + "/bin/updatedb.sh", "--package=roundcube", "--dir=" + RCDir + "/SQL"},
	})
	if err != nil {
		return fmt.Errorf("update Roundcube's database: %w", err)
	}
	return nil
}
