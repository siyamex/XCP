package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/osinfo"
)

// AlmaLinux 9 and Rocky Linux 9, stage 1 (ADR-0167): the web server (httpd), PHP-FPM from Remi's repository, MariaDB and phpMyAdmin. Rather than a
// second layout throughout the agent, the installer gives these systems the layout the agent already uses: Apache's XCP files stay under
// /etc/apache2 and httpd includes them; Remi's PHP-FPM also reads its pools and its ini files from /etc/php/<version>/fpm; /usr/sbin/php-fpm<version>
// is Remi's binary; systemd aliases name httpd apache2.service and Remi's units php<version>-fpm.service; httpd runs as www-data; MariaDB listens on
// Debian's socket and reads XCP's files from /etc/mysql/mariadb.conf.d. Mail, DNS and FTP are not installed there yet.

const (
	dnfPath        = "/usr/bin/dnf"
	tmpfilesPath   = "/usr/bin/systemd-tmpfiles"
	rhelPHP        = "8.3"                                                     // the one PHP version installed
	rhelRemiRPM    = "https://rpms.remirepo.net/enterprise/remi-release-9.rpm" // Remi's repository definition
	rhelHTTPDConf  = "/etc/httpd/conf/httpd.conf"
	rhelXCPInclude = "/etc/httpd/conf.d/zz-xcp.conf"
	rhelSSLConf    = "/etc/httpd/conf.d/ssl.conf"
)

func isRHEL() bool { return osinfo.RHEL() }

// remiName is Remi's name of a PHP version: 8.3 is php83.
func remiName(v string) string { return "php" + strings.ReplaceAll(v, ".", "") }

// rhelAliases are the Debian unit names XCP links to the real ones; systemctl
// enable and disable refuse a linked name, so they get the real one.
var rhelAliases = map[string]string{
	"apache2.service":                "httpd.service",
	"redis-server.service":           "redis.service",
	"ssh.service":                    "sshd.service", // B10: the agent manages SSH and cron by their Debian names
	"cron.service":                   "crond.service",
	"php" + rhelPHP + "-fpm.service": remiName(rhelPHP) + "-php-fpm.service",
}

func rhelUnits(args []string) []string {
	if len(args) == 0 || args[0] != "enable" && args[0] != "disable" {
		return args
	}
	out := slices.Clone(args)
	for i, a := range out {
		if name, ok := rhelAliases[a]; ok {
			out[i] = name
		}
	}
	return out
}

// dnf installs packages; with lenient, those the repositories do not have are left out instead of failing the run.
func (s *LinuxSystem) dnf(ctx context.Context, lenient bool, pkgs ...string) error {
	args := []string{"-y", "-q", "--setopt=install_weak_deps=False"}
	if lenient {
		args = append(args, "--setopt=strict=0")
	}
	_, err := s.run.Run(ctx, execx.Cmd{Path: dnfPath, Args: append(append(args, "install"), pkgs...), Env: execx.SafeEnv, Timeout: 30 * time.Minute})
	if err != nil {
		return fmt.Errorf("dnf install %s: %w", strings.Join(pkgs, " "), err)
	}
	return nil
}

func rhelWebInstalled() bool {
	_, e1 := os.Stat("/usr/sbin/httpd")
	_, e2 := os.Stat("/opt/remi/" + remiName(rhelPHP) + "/root/usr/sbin/php-fpm")
	return e1 == nil && e2 == nil
}

// installWebStackRHEL installs httpd and Remi's PHP-FPM and gives them the agent's layout.
func (s *LinuxSystem) installWebStackRHEL(ctx context.Context) (bool, error) {
	installed := false
	if !rhelWebInstalled() {
		if err := s.dnf(ctx, false, "epel-release"); err != nil {
			return false, err
		}
		if _, err := os.Stat("/etc/yum.repos.d/remi.repo"); errors.Is(err, fs.ErrNotExist) {
			if err := s.dnf(ctx, false, rhelRemiRPM); err != nil {
				return false, err
			}
		}
		r := remiName(rhelPHP)
		if err := s.dnf(ctx, false, "httpd", "mod_ssl", r, r+"-php-fpm", r+"-php-cli", r+"-php-mbstring", r+"-php-xml", r+"-php-gd", r+"-php-zip",
			r+"-php-intl", r+"-php-mysqlnd", r+"-php-opcache", r+"-php-process"); err != nil {
			return false, err
		}
		installed = true
	}
	if err := s.rhelWebLayout(ctx); err != nil {
		return installed, err
	}
	if err := s.Systemctl(ctx, "daemon-reload"); err != nil {
		return installed, err
	}
	// XCP has its own firewall (ADR-0017); firewalld, on by default here, would keep the panel's and the websites' ports shut.
	_ = s.Systemctl(ctx, "disable", "--now", "firewalld.service")
	return installed, s.Systemctl(ctx, "enable", "--now", "apache2.service", "php"+rhelPHP+"-fpm.service")
}

// writeIfChanged writes a root-owned file when its content differs.
func writeIfChanged(path string, content []byte, mode os.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, content) { //nolint:gosec // G304: the installer's own paths
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: like the rest of /etc
		return err
	}
	return os.WriteFile(path, content, mode) //nolint:forbidigo,gosec // the installer writes system configuration as root; G306: read by the services
}

// link makes path a symlink to target, replacing a link that points elsewhere; a real file in the way is an error.
func link(target, path string) error {
	if cur, err := os.Readlink(path); err == nil {
		if cur == target {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s is in the way of a link to %s", path, target)
	}
	return os.Symlink(target, path)
}

// rhelWebLayout gives httpd and Remi's PHP-FPM the paths, unit names and user the agent uses on Debian and Ubuntu.
func (s *LinuxSystem) rhelWebLayout(ctx context.Context) error {
	if _, err := s.EnsureSystemUser(ctx, "www-data", "/var/www"); err != nil { // the web server's user, as on Debian
		return err
	}
	// XCP's PHP-FPM pools listen in /run/php, which Debian's package makes and Remi's does not.
	if err := writeIfChanged("/etc/tmpfiles.d/xcp-php.conf", []byte("d /run/php 0755 root root -\n"), 0o644); err != nil {
		return err
	}
	if _, err := s.run.Run(ctx, execx.Cmd{Path: tmpfilesPath, Args: []string{"--create", "/etc/tmpfiles.d/xcp-php.conf"}}); err != nil {
		return err
	}
	conf, err := os.ReadFile(rhelHTTPDConf)
	if err != nil {
		return err
	}
	c := strings.Replace(strings.Replace(string(conf), "\nUser apache\n", "\nUser www-data\n", 1), "\nGroup apache\n", "\nGroup www-data\n", 1)
	if err := writeIfChanged(rhelHTTPDConf, []byte(c), 0o644); err != nil {
		return err
	}
	for _, d := range []string{"/etc/apache2/sites-available", "/etc/apache2/xcp/vhosts", "/etc/apache2/xcp/wildcards", SiteLogDir} {
		if err := os.MkdirAll(d, 0o755); err != nil { //nolint:gosec // G301: read by the web server
			return err
		}
	}
	r := remiName(rhelPHP)
	pool, ini := "/etc/php/"+rhelPHP+"/fpm/pool.d", "/etc/php/"+rhelPHP+"/fpm/conf.d"
	for _, d := range []string{pool, ini} {
		if err := os.MkdirAll(d, 0o755); err != nil { //nolint:gosec // G301: read by PHP-FPM
			return err
		}
	}
	fpmConf := "/etc/opt/remi/" + r + "/php-fpm.conf"
	b, err := os.ReadFile(fpmConf) //nolint:gosec // G304: Remi's file
	if err != nil {
		return err
	}
	if include := "include=" + pool + "/*.conf"; !strings.Contains(string(b), include) {
		if err := writeIfChanged(fpmConf, append(b, []byte("\n; XCP's pools (xcp-install, ADR-0167)\n"+include+"\n")...), 0o644); err != nil {
			return err
		}
	}
	// PHP reads XCP's ini files after Remi's own.
	dropIn := "[Service]\nEnvironment=PHP_INI_SCAN_DIR=/etc/opt/remi/" + r + "/php.d:" + ini + "\n"
	if err := writeIfChanged("/etc/systemd/system/"+r+"-php-fpm.service.d/xcp.conf", []byte(dropIn), 0o644); err != nil {
		return err
	}
	for target, path := range map[string]string{
		"/opt/remi/" + r + "/root/usr/sbin/php-fpm": "/usr/sbin/php-fpm" + rhelPHP,
		"/usr/bin/" + r:                                     "/usr/bin/php",
		"/usr/lib/systemd/system/httpd.service":             "/etc/systemd/system/apache2.service",
		"/usr/lib/systemd/system/sshd.service":              "/etc/systemd/system/ssh.service",
		"/usr/lib/systemd/system/crond.service":             "/etc/systemd/system/cron.service",
		"/usr/lib/systemd/system/" + r + "-php-fpm.service": "/etc/systemd/system/php" + rhelPHP + "-fpm.service",
	} {
		if err := link(target, path); err != nil {
			return err
		}
	}
	// mod_ssl's own *:443 host comes first and would answer unknown names with localhost.crt; keep only its global lines.
	if err := writeIfChanged(rhelSSLConf, []byte(rhelSSLConfText), 0o644); err != nil {
		return err
	}
	// httpd loads XCP's site; its modules (rewrite, headers, deflate, expires, proxy_fcgi, setenvif, status, ssl) are loaded by default.
	// ${APACHE_RUN_DIR} is Debian's; XCP's global settings name it (OCSP stapling's cache).
	// The first *:80 host answers unknown names: Debian's 000-default.conf there, this one here, so it is never a customer's site.
	return writeIfChanged(rhelXCPInclude, []byte("# Managed by XCP (xcp-install, ADR-0167).\nDefine APACHE_RUN_DIR /run/httpd\n"+
		"<VirtualHost *:80>\n    DocumentRoot /var/www/html\n</VirtualHost>\nIncludeOptional "+ApacheConf+"\n"), 0o644)
}

// installDatabaseRHEL installs MariaDB with Debian's socket and configuration folder.
func (s *LinuxSystem) installDatabaseRHEL(ctx context.Context) (bool, error) {
	installed := false
	if _, err := os.Stat("/usr/libexec/mariadbd"); err != nil {
		if err := s.dnf(ctx, false, "mariadb-server"); err != nil {
			return false, err
		}
		installed = true
	}
	if err := writeIfChanged("/etc/tmpfiles.d/xcp-mysqld.conf", []byte("d /run/mysqld 0755 mysql mysql -\n"), 0o644); err != nil {
		return installed, err
	}
	if _, err := s.run.Run(ctx, execx.Cmd{Path: tmpfilesPath, Args: []string{"--create", "/etc/tmpfiles.d/xcp-mysqld.conf"}}); err != nil {
		return installed, err
	}
	if err := os.MkdirAll(filepath.Dir(MariaDBConf), 0o755); err != nil { //nolint:gosec // G301: like the rest of /etc
		return installed, err
	}
	inc := "# Managed by XCP (xcp-install, ADR-0167): MariaDB here listens where the agent and PHP look, and reads XCP's settings.\n" +
		"[client-server]\nsocket = " + agent.MySQLSocket + "\n!includedir " + filepath.Dir(MariaDBConf) + "\n"
	if err := writeIfChanged("/etc/my.cnf.d/zz-xcp.cnf", []byte(inc), 0o644); err != nil {
		return installed, err
	}
	return installed, s.Systemctl(ctx, "enable", "--now", "mariadb.service")
}

// installBaseRHEL installs the base tools that the repositories have (stage 1: not Nginx, Redis, PostgreSQL, ClamAV, Node.js or Python's tools).
func (s *LinuxSystem) installBaseRHEL(ctx context.Context) (bool, error) {
	if err := s.dnf(ctx, false, "epel-release"); err != nil {
		return false, err
	}
	if err := s.dnf(ctx, true, "dbus", "nftables", "bubblewrap", "git", "goaccess", "rclone", "tar", "procps-ng"); err != nil {
		return false, err
	}
	return true, s.Systemctl(ctx, "start", "dbus.socket", "dbus.service")
}

// Stage 2 (ADR-0168): mail, DNS and FTP on the RHEL family.

const (
	rspamdRepo     = "/etc/yum.repos.d/rspamd.repo"
	python3Path    = "/usr/bin/python3"
	radicaleVenv   = "/usr/local/lib/xcp-radicale"
	radicalePinned = "radicale==3.2.3" // when the repositories have no Radicale 3
)

// rspamdRepoFile is Rspamd's own stable repository: the RHEL family does not package Rspamd.
const rspamdRepoFile = `# Managed by XCP (xcp-install, ADR-0168).
[rspamd]
name=Rspamd stable
baseurl=https://rspamd.com/rpm-stable/centos-9/$basearch/
enabled=1
gpgcheck=1
gpgkey=https://rspamd.com/rpm/gpg.key
`

// radicaleUnit runs a Radicale installed from PyPI, as the package's unit would.
const radicaleUnit = `# Managed by XCP (xcp-install, ADR-0168): Radicale from PyPI, where the repositories have none.
[Unit]
Description=Radicale CalDAV and CardDAV server
After=network.target

[Service]
User=radicale
Group=radicale
ExecStart=/usr/bin/radicale --config /etc/radicale/config
Restart=on-failure

[Install]
WantedBy=multi-user.target
`

func rhelMailInstalled() bool {
	for _, p := range []string{"/usr/sbin/postfix", "/usr/bin/rspamd", "/usr/libexec/dovecot/lmtp", "/usr/libexec/dovecot/imap", "/usr/bin/redis-server", "/usr/bin/sievec", "/usr/bin/radicale"} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return true
}

// installMailRHEL installs Postfix, Dovecot with Pigeonhole, Rspamd (its own repository), Redis, Roundcube's PHP extensions and Radicale.
func (s *LinuxSystem) installMailRHEL(ctx context.Context) (bool, error) {
	installed := false
	if !rhelMailInstalled() {
		if err := s.dnf(ctx, false, "epel-release"); err != nil {
			return false, err
		}
		if err := writeIfChanged(rspamdRepo, []byte(rspamdRepoFile), 0o644); err != nil {
			return false, err
		}
		r := remiName(rhelPHP)
		if err := s.dnf(ctx, false, "postfix", "dovecot", "dovecot-pigeonhole", "rspamd", "redis", r+"-php-intl", r+"-php-pdo", r+"-php-mbstring", r+"-php-xml"); err != nil {
			return false, err
		}
		if err := s.ensureRadicale(ctx); err != nil {
			return false, err
		}
		installed = true
		// PHP-FPM loads new extensions only when it restarts.
		if err := s.Systemctl(ctx, "reload-or-restart", "php"+rhelPHP+"-fpm.service"); err != nil {
			return true, err
		}
	}
	// The installer and the agent know Redis as redis-server.service, its Debian name.
	if err := link("/usr/lib/systemd/system/redis.service", "/etc/systemd/system/redis-server.service"); err != nil {
		return installed, err
	}
	return installed, s.Systemctl(ctx, "daemon-reload")
}

// ensureRadicale installs Radicale 3: from the repositories when they have it, else a pinned release from PyPI in its own virtualenv, with the user
// and the unit the package would have made.
func (s *LinuxSystem) ensureRadicale(ctx context.Context) error {
	if _, err := os.Stat("/usr/bin/radicale"); err == nil {
		return nil
	}
	if err := s.dnf(ctx, true, "radicale3"); err != nil {
		return err
	}
	if _, err := os.Stat("/usr/bin/radicale"); err == nil {
		return nil
	}
	if _, err := s.run.Run(ctx, execx.Cmd{Path: python3Path, Args: []string{"-m", "venv", radicaleVenv}, Timeout: 5 * time.Minute}); err != nil {
		return fmt.Errorf("make Radicale's virtualenv: %w", err)
	}
	if _, err := s.run.Run(ctx, execx.Cmd{Path: radicaleVenv + "/bin/pip", Args: []string{"install", "-q", radicalePinned}, Env: execx.SafeEnv, Timeout: 15 * time.Minute}); err != nil {
		return fmt.Errorf("pip install %s: %w", radicalePinned, err)
	}
	if err := link(radicaleVenv+"/bin/radicale", "/usr/bin/radicale"); err != nil {
		return err
	}
	if _, err := s.EnsureSystemUser(ctx, "radicale", "/var/lib/radicale"); err != nil {
		return err
	}
	return writeIfChanged("/etc/systemd/system/radicale.service", []byte(radicaleUnit), 0o644)
}

// installFTPRHEL installs Pure-FTPd from EPEL; XCP's own unit and configuration file replace the package's, as on Debian.
func (s *LinuxSystem) installFTPRHEL(ctx context.Context) (bool, error) {
	if err := s.dnf(ctx, false, "epel-release"); err != nil {
		return false, err
	}
	if err := s.dnf(ctx, false, "pure-ftpd"); err != nil {
		return false, err
	}
	return true, s.Systemctl(ctx, "stop", "pure-ftpd.service")
}

// rhelPDNSConf is PowerDNS's main file on the RHEL family: it reads XCP's file from Debian's folder.
const rhelPDNSConf = `# Managed by XCP (xcp-install, ADR-0168).
setuid=pdns
setgid=pdns
include-dir=/etc/powerdns/pdns.d
`

// installDNSRHEL installs PowerDNS with its SQLite backend from EPEL and points its main file at XCP's.
func (s *LinuxSystem) installDNSRHEL(ctx context.Context) (bool, error) {
	installed := false
	if _, err := os.Stat("/usr/sbin/pdns_server"); err != nil {
		if err := s.dnf(ctx, false, "epel-release"); err != nil {
			return false, err
		}
		// The SQLite schema ships as documentation, which minimal images (tsflags=nodocs) leave out.
		if err := s.dnf(ctx, false, "--setopt=tsflags=", "pdns", "pdns-backend-sqlite"); err != nil {
			return false, err
		}
		installed = true
	}
	// Debian's package makes this folder for PowerDNS; SQLite writes its journal next to the database.
	if err := os.MkdirAll("/var/lib/powerdns", 0o750); err != nil {
		return installed, err
	}
	uid, gid, err := s.LookupIDs("pdns")
	if err != nil {
		return installed, err
	}
	if err := os.Chown("/var/lib/powerdns", uid, gid); err != nil {
		return installed, err
	}
	return installed, writeIfChanged("/etc/pdns/pdns.conf", []byte(rhelPDNSConf), 0o640)
}

// pdnsSchemas are where PowerDNS's SQLite schema is: Debian's package, then EPEL's documentation folder.
var pdnsSchemas = []string{pdnsSchema, "/usr/share/doc/pdns-backend-sqlite/schema.sqlite3.sql", "/usr/share/doc/pdns/schema.sqlite3.sql"}

const rhelSSLConfText = "# Managed by XCP (xcp-install): mod_ssl's default host removed, XCP's own answers unknown names.\n" +
	"Listen 443 https\n" +
	"SSLPassPhraseDialog exec:/usr/libexec/httpd-ssl-pass-dialog\n" +
	"SSLSessionCache shmcb:/run/httpd/sslcache(512000)\n" +
	"SSLSessionCacheTimeout 300\n"
