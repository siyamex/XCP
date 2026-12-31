// Package install turns a fresh server into an XCP server (P0 task 10).
// Every step is idempotent: re-running the installer upgrades binaries and
// unit files, keeps the existing config, key, certificate and database, and
// only restarts services when something changed.
package install

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/config"
	"github.com/siyamex/XCP/internal/secretbox"
)

//go:embed units/*
var units embed.FS

// ServiceUser is the account xcp-api and xcp-worker run as.
const ServiceUser = "xcp"

// Binaries copied from Options.BinDir, with their install paths.
var Binaries = map[string]string{
	"xcp-agent":      "/usr/sbin/xcp-agent",
	"xcp-api":        "/usr/sbin/xcp-api",
	"xcpctl":         "/usr/bin/xcpctl",
	"xcp-userd":      "/usr/sbin/xcp-userd",
	"xcp-ftpauth":    "/usr/sbin/xcp-ftpauth",
	"xcp-cronrun":    "/usr/sbin/xcp-cronrun",
	"xcp-logd":       "/usr/sbin/xcp-logd",
	"xcp-mailpolicy": "/usr/sbin/xcp-mailpolicy",
	"xcp-mailauth":   "/usr/sbin/xcp-mailauth", // Dovecot's checkpassword program where it cannot check Argon2id (ADR-0168)
}

// Well-known paths (without Options.Root).
const (
	ConfigFile = "/etc/xcp/xcp.toml"
	SecretsDir = "/etc/xcp/secrets" //nolint:gosec // G101: a directory path, not a credential
	SSLDir     = "/etc/xcp/ssl"
	CertFile   = SSLDir + "/panel.crt"
	KeyFile    = SSLDir + "/panel.key"
	StateDir   = "/var/lib/xcp"
	UnitDir    = "/etc/systemd/system"
	PanelPort  = 2443
)

// System performs the changes that are not plain file writes.
type System interface {
	EnsureSystemUser(ctx context.Context, name, home string) (created bool, err error)
	LookupIDs(name string) (uid, gid int, err error)
	// LookupGroup returns a group's ID.
	LookupGroup(name string) (gid int, err error)
	Chown(path string, uid, gid int) error
	Systemctl(ctx context.Context, args ...string) error
	// CreateFirstAdmin runs `xcpctl admin create --if-none`; it reports whether a login was created.
	CreateFirstAdmin(ctx context.Context, username, password string, mustChange bool) (created bool, err error)
	WaitHealthy(ctx context.Context, url string, caPEM []byte) error
	// InstallBase installs what XCP itself needs from the system (D-Bus,
	// which systemd-run needs for cron jobs) and starts it; it reports
	// whether anything was installed.
	InstallBase(ctx context.Context) (installed bool, err error)
	// InstallWebStack installs Apache and PHP-FPM, enables the Apache modules
	// XCP needs and makes sure both services run at boot and now. It reports
	// whether anything was installed.
	InstallWebStack(ctx context.Context) (installed bool, err error)
	// EnableApacheSite enables sites-available/xcp.conf and reloads Apache.
	EnableApacheSite(ctx context.Context) error
	// InstallDNSServer installs PowerDNS with its SQLite backend; it reports
	// whether anything was installed.
	InstallDNSServer(ctx context.Context) (installed bool, err error)
	// PDNSSchema returns the SQLite schema that comes with PowerDNS.
	PDNSSchema() ([]byte, error)
	// InstallBind installs BIND (bind9 and its tools) instead of PowerDNS; it reports whether anything was installed.
	InstallBind(ctx context.Context) (installed bool, err error)
	// InstallDatabaseServer installs MariaDB and PHP's MySQL extension and
	// makes sure MariaDB runs; it reports whether anything was installed.
	InstallDatabaseServer(ctx context.Context) (installed bool, err error)
	// InstallMailman installs Mailman 3 (its core and REST API, no web interface) and lets Postfix read its files; it reports whether
	// anything was installed.
	InstallMailman(ctx context.Context) (installed bool, err error)
	// InstallMailServer installs Postfix, Dovecot, Rspamd and Redis; it
	// reports whether anything was installed.
	InstallMailServer(ctx context.Context) (installed bool, err error)
	// InstallFTPServer installs Pure-FTPd and stops what its package
	// started; it reports whether anything was installed.
	InstallFTPServer(ctx context.Context) (installed bool, err error)
	// UpdateRoundcubeDB brings Roundcube's database schema up to the
	// installed release, as Roundcube's own user.
	UpdateRoundcubeDB(ctx context.Context) error
	// PHPFPMVersions lists the installed PHP-FPM versions ("8.3").
	PHPFPMVersions() []string
	// Download fetches a URL over HTTPS, at most maxBytes.
	Download(ctx context.Context, url string, maxBytes int64) ([]byte, error)
}

// Options configure an install.
type Options struct {
	Root          string   // filesystem prefix: "/" on a server, a temp dir in tests
	BinDir        string   // directory holding xcp-agent, xcp-api and xcpctl
	Hostname      string   // for the panel URL and certificate
	IPs           []string // extra IPs for the certificate (the server's addresses)
	AdminUser     string
	AdminPassword string // empty: generate one and print it once
	NoWeb         bool   // skip installing Apache and PHP-FPM
	NoDNS         bool   // skip installing PowerDNS
	DNSDriver     string // "powerdns" or "bind"; empty keeps the one already installed, else powerdns
	NoDB          bool   // skip installing MariaDB and phpMyAdmin
	NoMail        bool   // skip installing the mail server
	NoFTP         bool   // skip installing the FTP server
	Node          bool   // set the server up as a node of another panel (ADR-0119): the agent, the web, database, FTP and mail servers (ADR-0160); no panel, no admin, no DNS
	NodeBundle    string // path of the bundle the panel made for the node (certificate, key, authority)
	MailingLists  bool   // install Mailman 3 for mailing lists (a server that has it keeps it)
	DryRun        bool
	Out           io.Writer
	Sys           System
}

// Result summarises what the installer did.
type Result struct {
	URL               string
	AdminCreated      bool
	GeneratedPassword string
	Changed           []string
}

type installer struct {
	o           Options
	res         Result
	uid         int // service user, -1 in dry runs before it exists
	gid         int
	frontKey    string // shared by Apache and the panel
	pdnsGID     int    // PowerDNS's group, once it is installed
	pmaUID      int    // phpMyAdmin's user, once it exists
	pmaGID      int
	rcUID       int // Roundcube's user, once it exists
	rcGID       int
	mailGIDs    map[owner]int // dovecot's, rspamd's and radicale's groups, once installed
	radicaleUID int
	restart     bool // binaries or units changed: restart services
	reload      bool // units changed: daemon-reload
}

// Run performs the installation.
func Run(ctx context.Context, o Options) (*Result, error) {
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Node {
		o.NoDNS = true // a node serves its accounts' mail (ADR-0160); --no-mail leaves it out
	}
	in := &installer{o: o, uid: -1, gid: -1}
	steps := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"service user", in.user},
		{"directories", in.dirs},
		{"binaries", in.binaries},
		{"config", in.config},
		{"master key", in.masterKey},
		{"key shared with the web server", in.makeFrontKey},
		{"TLS certificate", in.certificate},
		{"systemd units", in.units},
		{"base packages (D-Bus)", in.base},
		// Restart right after binaries and units: a later failure (the web
		// step needs the network) must not leave the old binaries running,
		// because a re-run sees the files unchanged and would not restart.
		{"services", in.services},
		{"web server (Apache + PHP-FPM)", in.web},
		{"internal services closed to accounts", in.isolation},
		{"DNS server (PowerDNS or BIND)", in.dns},
		{"database server (MariaDB + phpMyAdmin)", in.database},
		{"mail server (Postfix + Dovecot + Rspamd)", in.mail},
		{"FTP server (Pure-FTPd)", in.ftp},
		{"first admin", in.admin},
	}
	for _, s := range steps {
		in.logf("==> %s", s.name)
		if err := s.fn(ctx); err != nil {
			return &in.res, fmt.Errorf("%s: %w", s.name, err)
		}
	}
	in.res.URL = fmt.Sprintf("https://%s:%d", o.Hostname, PanelPort)
	return &in.res, nil
}

func (in *installer) logf(format string, args ...any) {
	fmt.Fprintf(in.o.Out, format+"\n", args...)
}

// path maps an absolute server path into Options.Root.
func (in *installer) path(p string) string {
	return filepath.Join(in.o.Root, filepath.FromSlash(p))
}

func (in *installer) changed(what string) {
	in.res.Changed = append(in.res.Changed, what)
	if in.o.DryRun {
		in.logf("    would change: %s", what)
	} else {
		in.logf("    changed: %s", what)
	}
}

func (in *installer) user(ctx context.Context) error {
	if in.o.DryRun {
		if uid, gid, err := in.o.Sys.LookupIDs(ServiceUser); err == nil {
			in.uid, in.gid = uid, gid
		} else {
			in.changed("create system user " + ServiceUser)
		}
		return nil
	}
	created, err := in.o.Sys.EnsureSystemUser(ctx, ServiceUser, StateDir)
	if err != nil {
		return err
	}
	if created {
		in.changed("created system user " + ServiceUser)
	}
	in.uid, in.gid, err = in.o.Sys.LookupIDs(ServiceUser)
	return err
}

type owner int

const (
	rootRoot     owner = iota // root:root
	rootSvc                   // root:xcp (service can read)
	svcSvc                    // xcp:xcp (service owns)
	rootPDNS                  // root:pdns (PowerDNS can read)
	rootPMA                   // root:xcp-pma (phpMyAdmin can read)
	pmaPMA                    // xcp-pma:xcp-pma (phpMyAdmin owns)
	rootDovecot               // root:dovecot (Dovecot can read)
	rootRspamd                // root:_rspamd (Rspamd can read)
	rootRedis                 // root:redis (the mail filter's Redis can read)
	rootRC                    // root:xcp-rc (Roundcube can read)
	rcRC                      // xcp-rc:xcp-rc (Roundcube owns)
	rootAdm                   // root:adm (xcp-logd and admins can read logs)
	svcRadicale               // xcp:radicale (the panel owns it, Radicale reads it)
	radicaleSelf              // radicale:radicale (Radicale owns it)
	rootList                  // root:list (Mailman reads it)
)

func (in *installer) chown(p string, o owner) error {
	if in.o.DryRun || o == rootRoot && os.Geteuid() != 0 {
		return nil
	}
	switch o {
	case rootSvc:
		return in.o.Sys.Chown(p, 0, in.gid)
	case svcSvc:
		return in.o.Sys.Chown(p, in.uid, in.gid)
	case rootPDNS:
		return in.o.Sys.Chown(p, 0, in.pdnsGID)
	case rootPMA:
		return in.o.Sys.Chown(p, 0, in.pmaGID)
	case pmaPMA:
		return in.o.Sys.Chown(p, in.pmaUID, in.pmaGID)
	case rootRC:
		return in.o.Sys.Chown(p, 0, in.rcGID)
	case rcRC:
		return in.o.Sys.Chown(p, in.rcUID, in.rcGID)
	case rootDovecot, rootRspamd, rootRedis, rootList:
		return in.o.Sys.Chown(p, 0, in.mailGIDs[o])
	case svcRadicale:
		return in.o.Sys.Chown(p, in.uid, in.mailGIDs[svcRadicale])
	case radicaleSelf:
		return in.o.Sys.Chown(p, in.radicaleUID, in.mailGIDs[svcRadicale])
	case rootAdm:
		gid, err := in.o.Sys.LookupGroup(LogGroup)
		if err != nil {
			return err
		}
		return in.o.Sys.Chown(p, 0, gid)
	}
	return in.o.Sys.Chown(p, 0, 0)
}

type dirSpec struct {
	path string
	mode fs.FileMode
	own  owner
}

func (in *installer) dirs(context.Context) error {
	return in.makeDirs([]dirSpec{
		{"/etc/xcp", 0o755, rootRoot},
		{SecretsDir, 0o750, rootSvc},
		{SSLDir, 0o750, rootSvc},
		{"/etc/xcp/generated", 0o755, rootRoot},
		{StateDir, 0o750, svcSvc},
		{ChallengeDir, 0o755, svcSvc}, // read by Apache
		{UnitDir, 0o755, rootRoot},
		{"/usr/sbin", 0o755, rootRoot},
		{"/usr/bin", 0o755, rootRoot},
		{agent.UserHelperDir, 0o750, rootSvc},              // file helper sockets (ADR-0009)
		{path.Dir(agent.CronFragmentDir), 0o700, rootRoot}, // cron jobs (ADR-0011)
		{agent.CronFragmentDir, 0o700, rootRoot},
		{agent.CronStateDir, 0o700, rootRoot},
		{path.Dir(agent.BackupDir), 0o755, rootRoot},
		{agent.BackupDir, 0o700, rootRoot}, // account backups, root only (ADR-0013)
		{"/etc/tmpfiles.d", 0o755, rootRoot},
		{"/etc/logrotate.d", 0o755, rootRoot},
	})
}

// makeDirs creates directories with their mode and owner, or fixes both.
func (in *installer) makeDirs(dirs []dirSpec) error {
	for _, d := range dirs {
		p := in.path(d.path)
		fi, err := os.Stat(p)
		if err == nil && fi.IsDir() && (fi.Mode().Perm() == d.mode || os.PathSeparator != '/') {
			if err := in.chown(p, d.own); err != nil {
				return err
			}
			continue
		}
		in.changed("directory " + d.path)
		if in.o.DryRun {
			continue
		}
		if err := os.MkdirAll(p, d.mode); err != nil {
			return err
		}
		if err := os.Chmod(p, d.mode); err != nil {
			return err
		}
		if err := in.chown(p, d.own); err != nil {
			return err
		}
	}
	return nil
}

// writeFile writes data if the file is missing or different (or only if
// missing when keep is set). It reports whether it wrote.
func (in *installer) writeFile(p string, data []byte, mode fs.FileMode, own owner, keep bool) (bool, error) {
	full := in.path(p)
	old, err := os.ReadFile(full) //nolint:gosec // installer-controlled paths
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if exists && (keep || bytes.Equal(old, data)) {
		if !in.o.DryRun {
			if err := os.Chmod(full, mode); err != nil {
				return false, err
			}
			return false, in.chown(full, own)
		}
		return false, nil
	}
	in.changed("file " + p)
	if in.o.DryRun {
		return true, nil
	}
	// full is Options.Root joined with one of this package's constant paths.
	tmp := full + ".xcp-install.tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil { //nolint:forbidigo,gosec // installer writes system files as root; G703 see above
		return false, err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return false, err
	}
	if err := in.chown(tmp, own); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, full)
}

func (in *installer) binaries(context.Context) error {
	for name, dst := range Binaries {
		data, err := os.ReadFile(filepath.Join(in.o.BinDir, name)) //nolint:gosec // operator-chosen --from dir
		if err != nil {
			return fmt.Errorf("read %s from %s: %w", name, in.o.BinDir, err)
		}
		wrote, err := in.writeFile(dst, data, 0o755, rootRoot, false)
		if err != nil {
			return err
		}
		in.restart = in.restart || wrote
	}
	return nil
}

const configTemplate = `# XCP configuration (written by xcp-install; your edits are kept on re-install).
# Reference: docs/plan/01-architecture.md

[api]
listen = ":%d"
tls_cert = %q
tls_key = %q

[agent]
socket = "/run/xcp/agent.sock"
api_user = %q

[db]
path = %q

[log]
level = "info"
format = "json"
`

func (in *installer) config(context.Context) error {
	cfg := fmt.Sprintf(configTemplate, PanelPort, CertFile, KeyFile, ServiceUser, StateDir+"/xcp.db")
	if _, err := in.writeFile(ConfigFile, []byte(cfg), 0o644, rootRoot, true); err != nil {
		return err
	}
	if in.o.Node {
		return in.nodeSetup()
	}
	return nil
}

// apacheStatus writes the status page's location with a new secret, once;
// root only, as the secret lets a local client read it.
func (in *installer) apacheStatus() error {
	if err := in.makeDirs([]dirSpec{{path.Dir(ApacheStatusConf), 0o755, rootRoot}}); err != nil {
		return err
	}
	if _, err := os.Stat(in.path(ApacheStatusConf)); err == nil {
		_, err := in.writeFile(ApacheStatusConf, nil, 0o600, rootRoot, true) // fix mode/owner only
		return err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	_, err := in.writeFile(ApacheStatusConf, []byte(agent.RenderApacheStatusConf(hex.EncodeToString(b))), 0o600, rootRoot, true)
	return err
}

// makeFrontKey makes the key Apache and the panel share, once. The panel reads it when it starts, so it is made before the services
// start (ADR-0260).
func (in *installer) makeFrontKey(context.Context) error {
	if in.o.Node {
		return nil // no panel here
	}
	p := SecretsDir + "/" + config.FrontKeyName
	key, err := os.ReadFile(in.path(p))
	if err != nil {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		key = []byte(hex.EncodeToString(b))
	}
	in.frontKey = strings.TrimSpace(string(key))
	wrote, err := in.writeFile(p, key, 0o640, rootSvc, false)
	in.restart = in.restart || wrote
	return err
}

// apachePanel gives Apache its half of the shared key.
func (in *installer) apachePanel() (bool, error) {
	return in.writeFile(ApachePanelConf, []byte("# Managed by XCP: a secret.\nRequestHeader set "+config.FrontHeader+" \""+in.frontKey+"\"\n"), 0o600, rootRoot, false)
}

func (in *installer) masterKey(context.Context) error {
	p := SecretsDir + "/master.key"
	if _, err := os.Stat(in.path(p)); err == nil {
		_, err := in.writeFile(p, nil, 0o640, rootSvc, true) // fix mode/owner only
		return err
	}
	key := make([]byte, secretbox.KeySize)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	_, err := in.writeFile(p, key, 0o640, rootSvc, true)
	return err
}

func (in *installer) certificate(context.Context) error {
	_, certErr := os.Stat(in.path(CertFile))
	_, keyErr := os.Stat(in.path(KeyFile))
	if certErr == nil && keyErr == nil {
		// Keep the existing pair (it may be a real certificate); fix modes only.
		if _, err := in.writeFile(KeyFile, nil, 0o640, rootSvc, true); err != nil {
			return err
		}
		_, err := in.writeFile(CertFile, nil, 0o644, rootRoot, true)
		return err
	}
	// One of the two is missing: a lone cert or key is useless, so make a new pair.
	certPEM, keyPEM, err := selfSigned(in.o.Hostname, in.o.IPs)
	if err != nil {
		return err
	}
	if _, err := in.writeFile(KeyFile, keyPEM, 0o640, rootSvc, false); err != nil {
		return err
	}
	if _, err = in.writeFile(CertFile, certPEM, 0o644, rootRoot, false); err != nil {
		return err
	}
	in.restart = true // xcp-api must load the new certificate
	return nil
}

// helperTmpfiles makes /run/xcp-userd again after every boot.
const helperTmpfiles = "# Managed by XCP (xcp-install). The file helpers' sockets (ADR-0009).\nd /run/xcp-userd 0750 root xcp -\n"

func (in *installer) units(context.Context) error {
	if _, err := in.writeFile("/etc/tmpfiles.d/xcp-userd.conf", []byte(helperTmpfiles), 0o644, rootRoot, false); err != nil {
		return err
	}
	ents, err := units.ReadDir("units")
	if err != nil {
		return err
	}
	for _, e := range ents {
		data, err := units.ReadFile("units/" + e.Name())
		if err != nil {
			return err
		}
		wrote, err := in.writeFile(UnitDir+"/"+e.Name(), data, 0o644, rootRoot, false)
		if err != nil {
			return err
		}
		in.reload = in.reload || wrote
		in.restart = in.restart || wrote
	}
	return nil
}

// Logs of the accounts' sites and their rotation (ADR-0012).
const (
	SiteLogDir    = "/var/log/apache2/xcp"
	SiteLogrotate = "/etc/logrotate.d/xcp-sites"
	FTPLogrotate  = "/etc/logrotate.d/xcp-pure-ftpd"
	LogGroup      = "adm"
)

// ApacheStatusConf holds the secret of the status page xcp-agent reads.
const ApacheStatusConf = "/etc/apache2/xcp/" + agent.ApacheStatusConf

// ApacheConf includes the per-account virtual hosts the agent writes. It is
// a site, not a conf: Apache reads sites-enabled after conf-enabled and in
// name order, so 000-default stays the default host and a request for an
// unknown name never lands on a customer's site.
const ApacheConf = "/etc/apache2/sites-available/xcp.conf"

// MailAutoconfigAddr is where xcp-api answers mail apps (mail.AutoconfigAddr).
const MailAutoconfigAddr = "127.0.0.1:2444"

// ApachePanelConf adds the key by which xcp-api knows Apache; root only (ADR-0260).
const ApachePanelConf = "/etc/apache2/xcp/panel.conf"

var toolsPort = strconv.Itoa(config.ToolsPort)

// ChallengeDir holds the ACME HTTP-01 answers xcp-api writes; Apache
// serves it for every host name (ADR-0005).
const ChallengeDir = "/var/www/xcp-acme"

// The host name certificate AutoSSL installs (ADR-0005); Apache uses it
// for the host name once it exists.
const (
	HostCertFile = SSLDir + "/hostname.crt"
	HostKeyFile  = SSLDir + "/hostname.key"
)

// apacheConf is the site that includes the per-account virtual hosts. Its
// default HTTPS host comes first, so a name without a certificate here gets
// an error, never a customer's site (like 000-default on port 80). That
// host is the server's own name: it passes everything to the panel
// (ADR-0260). phpMyAdmin (ADR-0006), Adminer and webmail are on a port, so
// an origin, of their own.
func apacheConf(hostname string) string {
	return "# Managed by XCP: per-account virtual hosts written by xcp-agent.\n" +
		"# Server-wide settings from the panel (ADM-WEB-02).\n" +
		"IncludeOptional /etc/apache2/xcp/global.conf\n" +
		"# Nginx in front: the client's address (ADM-WEB-01).\n" +
		"IncludeOptional /etc/apache2/xcp/front.conf\n" +
		"# The status page, for xcp-agent only (ADM-WEB-07).\n" +
		"IncludeOptional " + ApacheStatusConf + "\n" +
		"# Certificates are validated over HTTP for every host name (ADR-0005).\n" +
		"Alias /.well-known/acme-challenge/ " + ChallengeDir + "/\n" +
		"# Mail apps find their settings on every site (USR-MAIL-12, ADR-0050).\n" +
		"ProxyPass /.well-known/autoconfig/mail/config-v1.1.xml http://" + MailAutoconfigAddr + "/autoconfig\n" +
		"ProxyPass /mail/config-v1.1.xml http://" + MailAutoconfigAddr + "/autoconfig\n" +
		"ProxyPassMatch \"(?i)^/autodiscover/autodiscover\\.xml$\" http://" + MailAutoconfigAddr + "/autodiscover\n" +
		"# ~user URLs, when the admin turns them on (ADM-WEB-10, ADR-0051).\n" +
		"IncludeOptional /etc/apache2/xcp/userdir.conf\n" +
		"<Directory " + ChallengeDir + ">\n" +
		"    Options None\n" +
		"    AllowOverride None\n" +
		"    Require all granted\n" +
		"</Directory>\n" +
		"<Directory " + PMADir + ">\n" +
		"    Options None\n" +
		"    AllowOverride None\n" +
		"    DirectoryIndex index.php\n" +
		"    <FilesMatch \"\\.php$\">\n" +
		"        SetHandler \"proxy:unix:" + PMASocket + "|fcgi://" + pmaPool + "\"\n" +
		"    </FilesMatch>\n" +
		"</Directory>\n" +
		"<Directory " + AdminerDir + "/public>\n" +
		"    Options None\n" +
		"    AllowOverride None\n" +
		"    DirectoryIndex index.php\n" +
		"    <FilesMatch \"\\.php$\">\n" +
		"        SetHandler \"proxy:unix:" + PMASocket + "|fcgi://" + pmaPool + "\"\n" +
		"    </FilesMatch>\n" +
		"</Directory>\n" +
		"<Directory " + RCDir + "/public_html>\n" +
		"    Options None\n" +
		"    AllowOverride None\n" +
		"    AcceptPathInfo On\n" +
		"    DirectoryIndex index.php\n" +
		"    <FilesMatch \"\\.php$\">\n" +
		"        SetHandler \"proxy:unix:" + RCSocket + "|fcgi://" + rcPool + "\"\n" +
		"    </FilesMatch>\n" +
		"</Directory>\n" +
		"<IfModule ssl_module>\n" +
		"<VirtualHost *:443>\n" +
		"    ServerName " + hostname + "\n" +
		"    SSLEngine on\n" +
		"    <IfFile " + HostCertFile + ">\n" +
		"        SSLCertificateFile " + HostCertFile + "\n" +
		"        SSLCertificateKeyFile " + HostKeyFile + "\n" +
		"    </IfFile>\n" +
		"    <IfFile !" + HostCertFile + ">\n" +
		"        SSLCertificateFile " + CertFile + "\n" +
		"        SSLCertificateKeyFile " + KeyFile + "\n" +
		"    </IfFile>\n" +
		"    # The panel, without a port in its address (ADR-0260), for the server's own name and its addresses; other names get nothing.\n" +
		"    <Location />\n" +
		"        Require expr \"tolower(%{SERVER_NAME}) == '" + strings.ToLower(hostname) + "' || %{SERVER_NAME} == 'localhost' || %{SERVER_NAME} =~ /^[0-9.]+$|:/\"\n" +
		"        LimitRequestBody 0\n" +
		"    </Location>\n" +
		"    # Other programs and the customers' ~user pages have an origin of their own: a script there must not reach the panel.\n" +
		"    RewriteEngine On\n" +
		"    RewriteRule \"^/(phpmyadmin|adminer|webmail|~)\" \"https://%{SERVER_NAME}:" + toolsPort + "%{REQUEST_URI}\" [R=302,L,NE]\n" +
		"    ProxyPreserveHost On\n" +
		"    ProxyTimeout 600\n" +
		"    # Proves to the panel that the visitor's address comes from this web server.\n" +
		"    IncludeOptional " + ApachePanelConf + "\n" +
		"    ProxyPassMatch \"(?i)^/(?!(?:\\.well-known/(?:acme-challenge|autoconfig)|mail/config-v1|autodiscover))(.*)$\" \"http://" + config.FrontAddr + "/$1\" retry=0 ttl=60 upgrade=websocket\n" +
		"</VirtualHost>\n" +
		"Listen " + toolsPort + "\n" +
		"<VirtualHost *:" + toolsPort + ">\n" +
		"    ServerName " + hostname + "\n" +
		"    SSLEngine on\n" +
		"    <IfFile " + HostCertFile + ">\n" +
		"        SSLCertificateFile " + HostCertFile + "\n" +
		"        SSLCertificateKeyFile " + HostKeyFile + "\n" +
		"    </IfFile>\n" +
		"    <IfFile !" + HostCertFile + ">\n" +
		"        SSLCertificateFile " + CertFile + "\n" +
		"        SSLCertificateKeyFile " + KeyFile + "\n" +
		"    </IfFile>\n" +
		"    <Location />\n" +
		"        Require expr \"tolower(%{SERVER_NAME}) == '" + strings.ToLower(hostname) + "'\"\n" +
		"    </Location>\n" +
		"    # Anything else here is the panel's.\n" +
		"    RewriteEngine On\n" +
		"    RewriteRule \"^/$\" \"https://%{SERVER_NAME}/\" [R=302,L]\n" +
		"    # Cookies ignore ports: the panel's session is not for these pages.\n" +
		"    RequestHeader edit* Cookie \"(^|;\\s*)(__Host-)?xcp_session=[^;]*\" \"\"\n" +
		"    IncludeOptional /etc/apache2/xcp/userdir-host.conf\n" +
		"    <IfFile " + PMADir + "/index.php>\n" +
		"        Alias /phpmyadmin " + PMADir + "\n" +
		"        <Location /phpmyadmin>\n" +
		"            Require all granted\n" +
		"            # Names without an HTTPS host of their own land here too; phpMyAdmin\n" +
		"            # answers only for this server's name, localhost and addresses.\n" +
		"            <If \"%{SERVER_NAME} != '" + hostname + "' && %{SERVER_NAME} != 'localhost' && %{SERVER_NAME} !~ /^[0-9.]+$|:/\">\n" +
		"                Require all denied\n" +
		"            </If>\n" +
		"            # Cookies ignore ports: the panel's session must not reach phpMyAdmin.\n" +
		"            RequestHeader edit* Cookie \"(^|;\\s*)(__Host-)?xcp_session=[^;]*\" \"\"\n" +
		"        </Location>\n" +
		"        <LocationMatch \"^/phpmyadmin/(libraries|templates|vendor|sql|locale|\\.)\">\n" +
		"            Require all denied\n" +
		"        </LocationMatch>\n" +
		"    </IfFile>\n" +
		"    <IfFile " + AdminerDir + "/public/index.php>\n" +
		"        Alias /adminer " + AdminerDir + "/public\n" +
		"        <Location /adminer>\n" +
		"            Require all granted\n" +
		"            <If \"%{SERVER_NAME} != '" + hostname + "' && %{SERVER_NAME} != 'localhost' && %{SERVER_NAME} !~ /^[0-9.]+$|:/\">\n" +
		"                Require all denied\n" +
		"            </If>\n" +
		"            RequestHeader edit* Cookie \"(^|;\\s*)(__Host-)?xcp_session=[^;]*\" \"\"\n" +
		"        </Location>\n" +
		"    </IfFile>\n" +
		"    <IfFile " + RCDir + "/public_html/index.php>\n" +
		"        Alias /webmail " + RCDir + "/public_html\n" +
		"        <Location /webmail>\n" +
		"            Require all granted\n" +
		"            <If \"%{SERVER_NAME} != '" + hostname + "' && %{SERVER_NAME} != 'localhost' && %{SERVER_NAME} !~ /^[0-9.]+$|:/\">\n" +
		"                Require all denied\n" +
		"            </If>\n" +
		"            RequestHeader edit* Cookie \"(^|;\\s*)(__Host-)?xcp_session=[^;]*\" \"\"\n" +
		"        </Location>\n" +
		"    </IfFile>\n" +
		"</VirtualHost>\n" +
		"</IfModule>\n" +
		"IncludeOptional /etc/apache2/xcp/vhosts/*.conf\n" +
		"# After the websites, so 000-default stays the first: http://<this server> leads to its https page once it has a real certificate.\n" +
		"<IfFile " + HostCertFile + ">\n" +
		"# Debian's 000-default has no name and would take this server's own.\n" +
		"ServerName localhost\n" +
		"<VirtualHost *:80>\n" +
		"    ServerName " + hostname + "\n" +
		"    RewriteEngine On\n" +
		"    RewriteCond %{REQUEST_URI} \"!^/(\\.well-known|mail/config-v1|autodiscover|~)\" [NC]\n" +
		"    RewriteRule ^ https://" + hostname + "%{REQUEST_URI} [R=302,L]\n" +
		"</VirtualHost>\n" +
		"</IfFile>\n" +
		"# Wildcard subdomains last, so they never catch a name another virtual host serves.\n" +
		"IncludeOptional /etc/apache2/xcp/wildcards/*.conf\n"
}

func (in *installer) base(ctx context.Context) error {
	if in.o.DryRun {
		in.logf("    would install dbus, nftables and bubblewrap if missing, and write %s", JailShell)
		return nil
	}
	installed, err := in.o.Sys.InstallBase(ctx)
	if installed {
		in.changed("installed dbus, nftables and bubblewrap")
	}
	if err != nil {
		return err
	}
	_, err = in.writeFile(JailShell, []byte(jailShell), 0o755, rootRoot, false)
	return err
}

func (in *installer) web(ctx context.Context) error {
	if in.o.NoWeb {
		in.logf("    skipped (--no-web)")
		return nil
	}
	if in.o.DryRun {
		in.logf("    would install apache2 and php-fpm if missing, enable proxy_fcgi, setenvif, rewrite, headers, deflate, expires, start both")
		_, err := in.writeFile(ApacheConf, []byte(apacheConf(in.o.Hostname)), 0o644, rootRoot, false)
		return err
	}
	installed, err := in.o.Sys.InstallWebStack(ctx)
	if err != nil {
		return err
	}
	if installed {
		in.changed("installed apache2 and php-fpm")
	}
	// Apache's own config folder: world-readable like the rest of /etc/apache2.
	if err := os.MkdirAll(in.path(path.Dir(ApacheConf)), 0o755); err != nil { //nolint:gosec // G301: see above
		return err
	}
	wrote, err := in.writeFile(ApacheConf, []byte(apacheConf(in.o.Hostname)), 0o644, rootRoot, false)
	if err != nil {
		return err
	}
	// The accounts' logs: only root and adm (xcp-logd) may read them (ADR-0012).
	if err := in.makeDirs([]dirSpec{{SiteLogDir, 0o750, rootAdm}}); err != nil {
		return err
	}
	// Kept once written: the admin sets the rotation in the panel (ADM-WEB-08).
	if _, err := in.writeFile(SiteLogrotate, []byte(agent.RenderSiteLogrotate(agent.DefaultLogRotation.Web)), 0o644, rootRoot, true); err != nil {
		return err
	}
	if err := in.apacheStatus(); err != nil {
		return err
	}
	if !in.o.Node {
		w, err := in.apachePanel()
		if err != nil {
			return err
		}
		wrote = wrote || w
	}
	// ModSecurity's configuration: XCP's, the engine off (ADR-0064).
	if _, err := os.Stat(in.path(path.Dir(agent.ModSecConf))); err == nil {
		w, err := in.writeFile(agent.ModSecConf, []byte(agent.ModSecConfig), 0o644, rootRoot, false)
		if err != nil {
			return err
		}
		wrote = wrote || w
	}
	if wrote || installed {
		return in.o.Sys.EnableApacheSite(ctx)
	}
	return nil
}

func (in *installer) services(ctx context.Context) error {
	sys := in.o.Sys
	if in.o.Node {
		return in.nodeServices(ctx)
	}
	if in.o.DryRun {
		in.logf("    would run: systemctl daemon-reload; systemctl enable --now xcp-agent xcp-api")
		return nil
	}
	if in.reload {
		if err := sys.Systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	if err := sys.Systemctl(ctx, "enable", "--now", "xcp-agent.service", "xcp-api.service", "xcp-logd.service", "xcp-firewall.service"); err != nil {
		return err
	}
	if in.restart {
		in.logf("    restarting services (binaries or units changed)")
		if err := sys.Systemctl(ctx, "restart", "xcp-agent.service", "xcp-api.service", "xcp-logd.service"); err != nil {
			return err
		}
	}
	ca, err := os.ReadFile(in.path(CertFile))
	if err != nil {
		return err
	}
	return sys.WaitHealthy(ctx, fmt.Sprintf("https://127.0.0.1:%d/api/v1/health", PanelPort), ca)
}

func (in *installer) admin(ctx context.Context) error {
	if in.o.Node {
		in.logf("    a node has no panel of its own: no admin")
		return nil
	}
	if in.o.DryRun {
		in.logf("    would create admin %q if no login exists", in.o.AdminUser)
		return nil
	}
	pw := in.o.AdminPassword
	generated := pw == ""
	if generated {
		pw = GeneratePassword()
	}
	created, err := in.o.Sys.CreateFirstAdmin(ctx, in.o.AdminUser, pw, generated)
	if err != nil {
		return err
	}
	in.res.AdminCreated = created
	if created && generated {
		in.res.GeneratedPassword = pw
	}
	if created {
		in.changed("admin login " + in.o.AdminUser)
	} else {
		in.logf("    logins already exist; no admin created")
	}
	return nil
}

// GeneratePassword returns a random 20-character password without
// look-alike characters (no 0/O, 1/l/I).
func GeneratePassword() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	// Rejection sampling: only bytes below a multiple of len(alphabet) are
	// used, so every character is equally likely.
	limit := byte(256 - 256%len(alphabet))
	var sb strings.Builder
	buf := make([]byte, 64)
	for sb.Len() < 20 {
		if _, err := rand.Read(buf); err != nil {
			panic("install: crypto/rand failed: " + err.Error())
		}
		for _, c := range buf {
			if c < limit && sb.Len() < 20 {
				sb.WriteByte(alphabet[int(c)%len(alphabet)])
			}
		}
	}
	return sb.String()
}
