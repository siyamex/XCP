package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/tlsx"
	"github.com/siyamex/XCP/internal/validate"
)

// SlowlogTimeout is how long a PHP request runs before PHP-FPM writes its
// stack to the account's slow log (USR-STAT-04).
const SlowlogTimeout = "5s"

// ApachectlPath is Apache's control program, used for "apachectl -t".
const ApachectlPath = "/usr/sbin/apachectl"

// LogGroup may read the accounts' web logs (xcp-logd runs with it).
const LogGroup = "adm"

// PHPFPMPaths lists every php-fpm binary the agent may run (for "-t"); a
// fixed set so the execx allow-list stays static.
func PHPFPMPaths() []string {
	var out []string
	for _, v := range knownPHPVersions() {
		out = append(out, "/usr/sbin/php-fpm"+v)
	}
	return out
}

func knownPHPVersions() []string {
	vs := []string{"5.6"}
	for minor := 0; minor <= 4; minor++ {
		vs = append(vs, fmt.Sprintf("7.%d", minor))
	}
	for minor := 0; minor <= 9; minor++ {
		vs = append(vs, fmt.Sprintf("8.%d", minor))
	}
	return vs
}

var phpVersionRe = regexp.MustCompile(`^[5-9]\.[0-9]$`)

// Site describes one account's websites. The agent renders all config
// itself from these fields (ADR-0004); callers never send config text.
type Site struct {
	Username   string
	UID        uint32
	Vhosts     []Vhost // the primary domain first
	PHPVersion string  // "" = newest installed
	// PHPEnable and PHPDisable are extensions the account turns on and off (USR-WEB-03,
	// ADR-0100); any makes its PHP-FPM master its own.
	PHPEnable, PHPDisable []string
	Suspended             bool
	MaxChildren           uint32 // PHP worker processes; 0 = default
	UploadMB              uint32 // PHP upload limit in MB; 0 = 64
	// Addresses are the account's dedicated IPs (ADR-0043): its virtual
	// hosts listen there as well as on all addresses (*), so they are the
	// sites of those IPs and still reachable by name on the shared ones.
	Addresses []string
	// UserDir: ~user URLs are on for the server (ADM-WEB-10, ADR-0051).
	UserDir bool
	// PHP-FPM pool settings (ADM-WEB-06); zero values are the defaults:
	// ondemand, 30 s idle, 500 requests per worker, no request time limit.
	PM               string
	IdleTimeout      uint32 // seconds
	MaxRequests      uint32
	TerminateTimeout uint32 // seconds; 0: none
	// Include: the admin's custom directives for every vhost of the
	// account (ADM-WEB-03).
	Include string
}

// MaxSiteAddresses bounds a site's dedicated addresses (one per family).
const MaxSiteAddresses = 2

// Vhost is the website of one domain.
type Vhost struct {
	Name        string // "*.example.com" for a wildcard subdomain
	DocRoot     string // relative to the home folder
	Canonical   string // "", CanonicalWWW or CanonicalBare
	Redirects   []Redirect
	TLS         *TLS // served over HTTPS too; nil = HTTP only
	ForceHTTPS  bool // HTTP redirects to HTTPS; needs TLS
	Web         WebOptions
	PHPVersion  string            // "" = the site's
	PHPIni      map[string]string // php.ini values (PHPIniKeys)
	Include     string            // the admin's custom directives for this domain (ADM-WEB-03)
	AppPort     int               // an app or the provider's home page (HomePagePort) answers the domain on 127.0.0.1:AppPort (ADR-0059); 0: none
	WAF         string            // ModSecurity for this site (ADR-0064): WAFOn, WAFDetect or "" (off)
	WAFOff      []int             // CRS rules switched off for it
	PreviewHost string            // a temporary name that shows the site as well (USR-DOM-08); "": none
}

// ModSecurity engine settings of a vhost (ADR-0064).
const (
	WAFOn          = "On"
	WAFDetect      = "DetectionOnly"
	MaxWAFDisabled = 100
)

// TLS is a certificate (followed by its chain) and its private key, PEM.
type TLS struct {
	CertPEM string
	KeyPEM  string
}

// Canonical host choices of a Vhost.
const (
	CanonicalWWW  = "www"  // redirect name to www.name
	CanonicalBare = "bare" // redirect www.name to name
)

// Redirect sends requests for Path and everything below it to Target.
type Redirect struct {
	Path     string // "/" = the whole site
	Target   string
	Code     int
	KeepPath bool // append the rest of the requested path to Target
}

// Bounds of one site.
const (
	MaxSiteDomains    = 200
	MaxVhostRedirects = 100
)

// CheckSite validates a site request. The fake agent uses it too.
func CheckSite(s Site) error {
	if err := CheckAccount(s.Username, s.UID, ""); err != nil {
		return err
	}
	if err := CheckPHPExtensions(s.PHPEnable, s.PHPDisable); err != nil {
		return err
	}
	if len(s.Vhosts) == 0 || len(s.Vhosts) > MaxSiteDomains {
		return invalid("a site needs 1 to %d domains", MaxSiteDomains)
	}
	names := map[string]bool{}
	for _, v := range s.Vhosts {
		if err := checkVhost(v); err != nil {
			return err
		}
		for _, n := range hostNames(v.Name) {
			if names[n] {
				return invalid("domain %q is served twice", n)
			}
			names[n] = true
		}
	}
	if s.PHPVersion != "" && !phpVersionRe.MatchString(s.PHPVersion) {
		return invalid("PHP version %q is not like 8.3", s.PHPVersion)
	}
	if len(s.Addresses) > MaxSiteAddresses {
		return invalid("at most %d dedicated addresses", MaxSiteAddresses)
	}
	for _, ip := range s.Addresses {
		a, err := netip.ParseAddr(ip)
		if err != nil || a.Zone() != "" || !a.IsGlobalUnicast() && !a.IsPrivate() || a.String() != ip {
			return invalid("%q is not a usable address", ip)
		}
	}
	for _, v := range s.Vhosts {
		if v.PHPVersion != "" && !phpVersionRe.MatchString(v.PHPVersion) {
			return invalid("%s: PHP version %q is not like 8.3", v.Name, v.PHPVersion)
		}
		if err := CheckPHPIni(v.PHPIni); err != nil {
			return fmt.Errorf("%s: %w", v.Name, err)
		}
	}
	if s.MaxChildren > 200 {
		return invalid("max_children above 200")
	}
	if err := CheckWebInclude(s.Include); err != nil {
		return err
	}
	for _, v := range s.Vhosts {
		if err := CheckWebInclude(v.Include); err != nil {
			return fmt.Errorf("%s: %w", v.Name, err)
		}
	}
	if err := checkPool(s); err != nil {
		return err
	}
	if s.UploadMB > 2048 {
		return invalid("upload_max_mb above 2048")
	}
	return nil
}

// hostNames are the host names a vhost answers to.
func hostNames(name string) []string {
	if strings.HasPrefix(name, "*.") {
		return []string{name}
	}
	return []string{name, "www." + name}
}

func checkVhost(v Vhost) error {
	if n, err := validate.WildcardDomain(v.Name); err != nil || n != v.Name {
		return invalid("domain %q is not a normalised domain name", v.Name)
	}
	if d, err := validate.DocRoot(v.DocRoot); err != nil || d != v.DocRoot {
		return invalid("document root %q of %s is not a clean folder below the home folder", v.DocRoot, v.Name)
	}
	switch v.Canonical {
	case "":
	case CanonicalWWW, CanonicalBare:
		if strings.HasPrefix(v.Name, "*.") {
			return invalid("wildcard domain %s has no www form", v.Name)
		}
	default:
		return invalid("canonical %q of %s is not www or bare", v.Canonical, v.Name)
	}
	if v.TLS != nil {
		p, err := tlsx.Parse(v.TLS.CertPEM, "", v.TLS.KeyPEM)
		if err != nil {
			return invalid("certificate of %s: %v", v.Name, err)
		}
		if !tlsx.Covers(p.Leaf, v.Name) {
			return invalid("the certificate of %s does not cover that name", v.Name)
		}
	} else if v.ForceHTTPS {
		return invalid("%s cannot force HTTPS without a certificate", v.Name)
	}
	if _, err := v.Web.Clean(); err != nil {
		return invalid("web settings of %s: %v", v.Name, err)
	}
	if v.WAF != "" && v.WAF != WAFOn && v.WAF != WAFDetect {
		return invalid("firewall mode %q of %s", v.WAF, v.Name)
	}
	if len(v.WAFOff) > MaxWAFDisabled {
		return invalid("%s switches off more than %d firewall rules", v.Name, MaxWAFDisabled)
	}
	for _, id := range v.WAFOff {
		if id < 1 || id > 99999999 {
			return invalid("firewall rule %d of %s", id, v.Name)
		}
	}
	if v.AppPort != 0 && v.AppPort != HomePagePort && (v.AppPort < AppPortMin || v.AppPort > AppPortMax) {
		return invalid("app port %d of %s: %d to %d", v.AppPort, v.Name, AppPortMin, AppPortMax)
	}
	if len(v.Redirects) > MaxVhostRedirects {
		return invalid("%s has more than %d redirects", v.Name, MaxVhostRedirects)
	}
	paths := map[string]bool{}
	for _, r := range v.Redirects {
		if p, err := validate.RedirectPath(r.Path); err != nil || p != r.Path {
			return invalid("redirect path %q of %s is not a clean URL path", r.Path, v.Name)
		}
		if t, err := validate.RedirectTarget(r.Target); err != nil || t != r.Target {
			return invalid("redirect target %q of %s is not a valid URL", r.Target, v.Name)
		}
		if err := validate.RedirectCode(r.Code); err != nil {
			return invalid("redirect %s of %s: %v", r.Path, v.Name, err)
		}
		if r.KeepPath && strings.ContainsAny(r.Target, "?#") {
			return invalid("redirect %s of %s keeps the path, so its target cannot have ? or #", r.Path, v.Name)
		}
		if paths[r.Path] {
			return invalid("%s has two redirects for %s", v.Name, r.Path)
		}
		paths[r.Path] = true
	}
	return nil
}

// Web applies Apache virtual hosts and PHP-FPM pools.
type Web struct {
	ModSecModule   string // ModSecModule; tests change it
	ModSecAuditLog string // ModSecAuditLog; tests change it
	Run            *execx.Runner
	Services       ServiceManager
	HomesRoot      string                      // /home
	VhostDir       string                      // /etc/apache2/xcp/vhosts
	WildcardDir    string                      // /etc/apache2/xcp/wildcards, included after VhostDir
	CertDir        string                      // /etc/xcp/ssl/sites: <user>/<domain>.crt and .key, root only
	AuthFileDir    string                      // /etc/xcp/webauth: <user>/<name>.htpasswd, root:web group 0640 (ADR-0025)
	PHPDir         string                      // /etc/php
	FPMDir         string                      // /etc/xcp/fpm: <user>/<version>/ of an account's own PHP-FPM master (ADR-0100); empty: that
	UnitDir        string                      // /etc/systemd/system; empty: that
	PHPFPMBin      func(version string) string // replaces /usr/sbin/php-fpmX.Y (tests)
	SuspendedDir   string                      // /var/www/xcp-suspended
	LogDir         string                      // /var/log/apache2/xcp
	WebUser        string                      // www-data
	StatusURL      string                      // mod_status's address; empty: XCP's location on 127.0.0.1 (tests set it)
	// Nginx in front (ADM-WEB-01); empty paths: the system's (tests set them).
	FrontFile, NginxDir, PortsConf, NginxPath string
	Interfaces                                func() []string // the server's own addresses, where Nginx listens
	DefaultCert, DefaultKey                   string          // what Nginx shows for names without a certificate
	// Check validates the written configuration; nil runs "apachectl -t"
	// and "php-fpmX.Y -t" for every installed version.
	Check func(ctx context.Context, phpVersions []string) error
	mu    sync.Mutex
	// versions replaces the look for installed PHP-FPM versions (tests).
	versions func() []string
	// Installing PHP versions (ADR-0248); empty and nil: the system's (tests set them).
	AptRoot  string
	Codename func() (string, error)
	PHPKey   func(ctx context.Context) ([]byte, error)
	aptMu    sync.Mutex
}

func (w *Web) poolDir(version string) string {
	return filepath.Join(w.PHPDir, version, "fpm", "pool.d")
}

// PHPVersions returns the installed PHP-FPM versions, oldest first.
func (w *Web) PHPVersions() []string {
	if w.versions != nil {
		return w.versions()
	}
	var out []string
	for _, v := range knownPHPVersions() {
		if _, err := os.Stat(w.poolDir(v)); err == nil {
			if _, err := os.Stat("/usr/sbin/php-fpm" + v); err == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

var (
	vhostTmpl = template.Must(template.New("vhost").Parse(`
{{- define "nouserdir"}}
{{- if .S.UserDir}}
    # ~user URLs are for the server's own name only (ADR-0051).
    <IfModule mod_userdir.c>
        UserDir disabled
    </IfModule>
{{- end}}
{{- end}}
{{- define "site"}}
{{- if .S.Suspended}}
    # Account suspended: every request gets the notice page.
    DocumentRoot {{.S.SuspendedDir}}
    <Directory {{.S.SuspendedDir}}>
        Require all granted
    </Directory>
    AliasMatch "^/.*$" "{{.S.SuspendedDir}}/index.html"
{{- else}}
    DocumentRoot {{.DocRoot}}
    # Symlinks in the home folder, the document root itself included, are
    # followed only when the link and its target have the same owner.
    <Directory {{.S.Home}}>
        Options SymLinksIfOwnerMatch
        AllowOverride None
        Require all denied
    </Directory>
    <Directory {{.DocRoot}}>
        Options -Indexes -ExecCGI -Includes +SymLinksIfOwnerMatch
        AllowOverride AuthConfig Indexes Limit Options=Indexes,MultiViews,SymLinksIfOwnerMatch
        AllowOverrideList {{.S.HtaccessList}}
{{- if .Blocked}}
        <RequireAll>
            Require all granted
            Require not ip{{range .Blocked}} {{.}}{{end}}
        </RequireAll>
{{- else}}
        Require all granted
{{- end}}
    </Directory>
{{- range .Listed}}
    <Directory "{{.}}">
        Options +Indexes
    </Directory>
{{- end}}
{{- range .Protected}}
    <Directory "{{.Dir}}">
        AuthType Basic
        AuthName "{{.Realm}}"
        AuthBasicProvider file
        AuthUserFile {{.File}}
        Require valid-user
    </Directory>
{{- end}}
    # A .htaccess can name any PHP socket, another account's too. PHP gets
    # scripts of this account only, and no settings that lift a pool's limits.
    ProxyFCGISetEnvIf "true" "!PHP_VALUE"
    ProxyFCGISetEnvIf "true" "!PHP_ADMIN_VALUE"
    ProxyFCGISetEnvIf "reqenv('SCRIPT_FILENAME') !~ m#^(proxy:fcgi://[^/]*)?{{.S.Home}}/(?!.*\.\w+([/?].*)?{{.S.Home}}/)#" SCRIPT_FILENAME "/dev/null"
    <FilesMatch "\.(php|phtml)$">
        SetHandler "proxy:unix:{{.Socket}}|fcgi://localhost"
    </FilesMatch>
{{- if .Options}}
{{.Options}}
{{- end}}
{{- with .Canonical}}
    RewriteEngine On
    RewriteRule "^/\.well-known/acme-challenge/" - [L]
    RewriteCond %{HTTP_HOST} ^{{.From}}(:[0-9]+)?$ [NC]
    RewriteRule ^ %{REQUEST_SCHEME}://{{.To}}%{REQUEST_URI} [R=301,L]
{{- end}}
{{- range .Redirects}}
    {{.}}
{{- end}}
{{- with .WAF}}
    # The web application firewall of this site (ADR-0064).
    <IfModule security2_module>
        SecRuleEngine {{.}}
{{- range $.WAFOff}}
        SecRuleRemoveById {{.}}
{{- end}}
    </IfModule>
{{- end}}
{{- with .AppPort}}
    # The account's app answers everything but certificate checks (ADR-0059).
    ProxyPreserveHost On
    ProxyPass "/.well-known/acme-challenge/" !
    ProxyPass "/" "http://127.0.0.1:{{.}}/" retry=0
    ProxyPassReverse "/" "http://127.0.0.1:{{.}}/"
    RequestHeader set X-Forwarded-Proto expr=%{REQUEST_SCHEME}
{{- end}}
    IncludeOptional {{.S.GlobalInclude}}
{{- with .S.AccountInclude}}
{{.}}
{{- end}}
{{- with .Include}}
{{.}}
{{- end}}
{{- end}}
    ErrorLog {{.S.LogDir}}/{{.S.Username}}.error.log
    CustomLog {{.S.LogDir}}/{{.S.Username}}.access.log vhost_combined
{{- end -}}
# Managed by XCP. Do not edit: changes are overwritten.
{{- with .UserDirUser}}
<IfModule mod_userdir.c>
    UserDir enabled {{.}}
</IfModule>
{{- end}}
{{- range .Vhosts}}
<VirtualHost {{.S.Bind 80}}>
    ServerName {{.ServerName}}
    ServerAlias {{.Alias}}
{{- template "nouserdir" .}}
{{- if .HTTPSOnly}}
    # HTTPS only; certificates are still validated over HTTP.
    RewriteEngine On
    RewriteRule "^/\.well-known/acme-challenge/" - [L]
    RewriteRule ^ https://%{SERVER_NAME}%{REQUEST_URI} [R=301,L]
    ErrorLog {{.S.LogDir}}/{{.S.Username}}.error.log
    CustomLog {{.S.LogDir}}/{{.S.Username}}.access.log vhost_combined
{{- else}}
{{- template "site" .}}
{{- end}}
</VirtualHost>
{{- if .Preview}}
# A temporary name to look at the site before its DNS points here (USR-DOM-08): over HTTP only, never indexed.
<VirtualHost {{.S.Bind 80}}>
    ServerName {{.Preview}}
{{- template "nouserdir" .}}
    Header set X-Robots-Tag "noindex, nofollow"
{{- template "site" .}}
</VirtualHost>
{{- end}}
{{- if .CertFile}}
<VirtualHost {{.S.Bind 443}}>
    ServerName {{.ServerName}}
    ServerAlias {{.Alias}}
{{- template "nouserdir" .}}
    SSLEngine on
    SSLCertificateFile {{.CertFile}}
    SSLCertificateKeyFile {{.KeyFile}}
{{- with .HSTS}}
    Header always set Strict-Transport-Security "{{.}}"
{{- end}}
{{- template "site" .}}
</VirtualHost>
{{- end}}
{{- end}}
`))
	poolTmpl = template.Must(template.New("pool").Parse(`; Managed by XCP. Do not edit: changes are overwritten.
{{- range .Pools}}
[{{.Name}}]
user = {{$.Username}}
group = {{$.Username}}
listen = {{.Socket}}
listen.owner = {{$.WebUser}}
listen.group = {{$.WebUser}}
listen.mode = 0660
pm = {{$.PM}}
pm.max_children = {{$.MaxChildren}}
{{- if eq $.PM "ondemand"}}
pm.process_idle_timeout = {{$.IdleTimeout}}s
{{- else if eq $.PM "dynamic"}}
pm.start_servers = {{$.StartServers}}
pm.min_spare_servers = {{$.MinSpare}}
pm.max_spare_servers = {{$.MaxSpare}}
{{- end}}
pm.max_requests = {{$.MaxRequests}}
{{- if $.TerminateTimeout}}
request_terminate_timeout = {{$.TerminateTimeout}}s
{{- end}}
chdir = /
security.limit_extensions = .php .phtml{{range $.PHPExts}} .{{.}}{{end}}
php_admin_value[open_basedir] = {{$.Home}}/:/usr/share/php/
php_admin_value[upload_tmp_dir] = {{$.Home}}/tmp
php_admin_value[session.save_path] = {{$.Home}}/tmp
php_admin_value[sys_temp_dir] = {{$.Home}}/tmp
php_admin_flag[allow_url_include] = off
request_slowlog_timeout = {{$.SlowlogTimeout}}
slowlog = {{$.LogDir}}/{{$.Username}}.php-slow.log
php_admin_value[upload_max_filesize] = {{$.UploadMB}}M
php_admin_value[post_max_size] = {{$.PostMB}}M
{{- range .Ini}}
php_value[{{index . 0}}] = {{index . 1}}
{{- end}}
{{- end}}
`))
)

// HtaccessList is what AllowOverride FileInfo allows of the modules XCP loads,
// but for mod_proxy_fcgi's: they could undo the limits in the virtual host (ADR-0267).
const HtaccessList = "AcceptPathInfo AddCharset AddDefaultCharset AddEncoding AddHandler AddInputFilter AddLanguage AddOutputFilter " +
	"AddOutputFilterByType AddType AliasPreservePath BrowserMatch BrowserMatchNoCase CGIVar DefaultLanguage DefaultType EnableMMAP " +
	"EnableSendfile ErrorDocument FileETag ForceLanguagePriority ForceType Header LanguagePriority MultiviewsMatch PassEnv " +
	"QualifyRedirectURL Redirect RedirectMatch RedirectPermanent RedirectRelative RedirectTemp RemoveCharset RemoveEncoding " +
	"RemoveHandler RemoveInputFilter RemoveLanguage RemoveOutputFilter RemoveType RequestHeader RewriteBase RewriteCond " +
	"RewriteEngine RewriteOptions RewriteRule SetEnv SetEnvIf SetEnvIfExpr SetEnvIfNoCase SetHandler SetInputFilter " +
	"SetOutputFilter UnsetEnv"

// HtaccessList is for the template.
func (siteData) HtaccessList() string { return HtaccessList }

// DefaultPool is the file that closes the pool PHP's package brings: it runs as
// the web server without open_basedir, and a .htaccess could use it (ADR-0267).
// It sorts after www.conf, so its lines win; without www.conf it is complete.
const DefaultPool = "xcp_default.conf"

// DefaultPoolConf is that file. A socket of another name, so a reload is enough.
func DefaultPoolConf(version string) []byte {
	return []byte("; Managed by XCP (ADR-0267). Do not edit: changes are overwritten.\n[www]\nuser = 65534\ngroup = 65534\n" +
		"listen = /run/php/xcp_default-" + version + ".sock\nlisten.owner = root\nlisten.group = root\nlisten.mode = 0600\n" +
		"pm = ondemand\npm.max_children = 1\n")
}

type siteData struct {
	Site
	Home, Socket, SuspendedDir, LogDir, WebUser string
	PostMB                                      uint32 // the upload limit plus room for the other fields
	StartServers, MinSpare, MaxSpare            uint32 // dynamic process manager
	SlowlogTimeout                              string // PHP-FPM's request_slowlog_timeout
	Vhosts                                      []vhostData
	Pools                                       []phpPool // all pools, the site's first
	PHPExts                                     []string  // more file types that run as PHP (USR-WEB-07)
	UserDirUser                                 string    // "": no ~user URL for this account
	GlobalInclude                               string    // the file of the global custom directives
	AccountInclude                              string    // the account's, indented
}

type vhostData struct {
	S                          *siteData
	ServerName, Alias, DocRoot string
	Socket                     string // the PHP-FPM pool it uses
	Canonical                  *canonicalRule
	Redirects                  []string // rendered directives
	Options                    string   // rendered web options (ADR-0020)
	Protected                  []protectedData
	Listed                     []string // folders that list their files
	HSTS                       string   // the Strict-Transport-Security value, "" = none
	Blocked                    []string // addresses refused
	Maintenance                bool     // the site answers 503 (USR-WEB-12)
	CertFile, KeyFile          string   // set when also served over HTTPS
	HTTPSOnly                  bool     // HTTP only redirects to HTTPS
	Include                    string   // the domain's custom directives, indented
	AppPort                    int      // proxied to an app on 127.0.0.1 (ADR-0059)
	WAF                        string   // SecRuleEngine; "" leaves the global Off
	Preview                    string   // the temporary name of the site (USR-DOM-08)
	WAFOff                     []int
}

// canonicalRule redirects hosts matching the regex From to the host To.
type canonicalRule struct{ From, To string }

// protectedData is a password-protected folder of a vhost (ADR-0025).
type protectedData struct{ Dir, Realm, File string }

// Bind is the address list of a <VirtualHost> on a port: the dedicated
// addresses, then all addresses.
func (d *siteData) Bind(port int) string {
	var b strings.Builder
	for _, ip := range d.Addresses {
		b.WriteString(netip.AddrPortFrom(netip.MustParseAddr(ip), uint16(port)).String() + " ") //nolint:gosec // G115: 80 or 443
	}
	return b.String() + "*:" + strconv.Itoa(port)
}

// data prepares the template fields for the wildcard or the other vhosts.
// The socket name includes the PHP version: when a site switches version,
// the old FPM unlinks its socket on reload, which must not be the new FPM's.
func (w *Web) data(s Site, wildcards bool) siteData {
	d := &siteData{
		Site: s, Home: path.Join(w.HomesRoot, s.Username),
		Socket:       "/run/php/xcp-" + s.Username + "-" + s.PHPVersion + ".sock",
		SuspendedDir: w.SuspendedDir, LogDir: w.LogDir, WebUser: w.WebUser,
		GlobalInclude: w.includeConf(), AccountInclude: indentInclude(s.Include),
	}
	if d.MaxChildren == 0 {
		d.MaxChildren = 10
	}
	if d.PM == "" {
		d.PM = PMOndemand
	}
	if d.IdleTimeout == 0 {
		d.IdleTimeout = 30
	}
	if d.MaxRequests == 0 {
		d.MaxRequests = 500
	}
	d.MinSpare = 1
	d.MaxSpare = max(2, d.MaxChildren/2)
	d.StartServers = max(1, min(d.MaxSpare, d.MaxChildren/4))
	if d.UploadMB == 0 {
		d.UploadMB = 64
	}
	d.PostMB = d.UploadMB + 8
	d.SlowlogTimeout = SlowlogTimeout
	d.Pools = []phpPool{{Name: "xcp-" + s.Username, Socket: d.Socket, Version: s.PHPVersion}}
	for _, v := range s.Vhosts {
		if o, err := v.Web.Clean(); err == nil {
			for _, e := range o.PHPExtensions() {
				if e != "php" && e != "phtml" && !slices.Contains(d.PHPExts, e) {
					d.PHPExts = append(d.PHPExts, e)
				}
			}
		}
	}
	slices.Sort(d.PHPExts)
	for _, v := range s.Vhosts {
		if p, own := w.poolOf(s, v); own && !slices.ContainsFunc(d.Pools, func(x phpPool) bool { return x.Name == p.Name }) {
			d.Pools = append(d.Pools, p)
		}
	}
	for _, v := range s.Vhosts {
		if strings.HasPrefix(v.Name, "*.") == wildcards {
			d.Vhosts = append(d.Vhosts, w.vhostOf(d, v))
		}
	}
	if !wildcards && w.userDirAllowed(d) {
		d.UserDirUser = s.Username
	}
	return *d
}

// userDirAllowed reports whether the account gets a ~user URL: the server
// has them on, the account is not suspended, and nothing in public_html is
// protected by a vhost rule (a password-protected folder or blocked
// addresses), since the server's own host does not have those rules.
func (w *Web) userDirAllowed(d *siteData) bool {
	if !d.UserDir || d.Suspended {
		return false
	}
	pub := d.Home + "/public_html"
	all := append([]vhostData{}, d.Vhosts...)
	for _, v := range d.Site.Vhosts {
		if strings.HasPrefix(v.Name, "*.") {
			all = append(all, w.vhostOf(d, v))
		}
	}
	for _, v := range all {
		inPub := v.DocRoot == pub || strings.HasPrefix(v.DocRoot, pub+"/") || strings.HasPrefix(pub, v.DocRoot+"/")
		if inPub && (len(v.Blocked) > 0 || v.Maintenance) { // a site in maintenance is not for previews either
			return false
		}
		for _, p := range v.Protected {
			if p.Dir == pub || strings.HasPrefix(p.Dir, pub+"/") || strings.HasPrefix(pub, strings.TrimSuffix(p.Dir, "/")+"/") {
				return false
			}
		}
	}
	return true
}

// certBase names the certificate files of a vhost.
func certBase(name string) string {
	if base, ok := strings.CutPrefix(name, "*."); ok {
		return "_wildcard." + base
	}
	return name
}

// poolOf returns the pool a vhost uses, and whether it is not the site's.
// The socket names the version, like the site's, for the same reason.
func (w *Web) poolOf(s Site, v Vhost) (phpPool, bool) {
	version := v.PHPVersion
	if version == "" {
		version = s.PHPVersion
	}
	if version == s.PHPVersion && len(v.PHPIni) == 0 {
		return phpPool{Name: "xcp-" + s.Username, Socket: "/run/php/xcp-" + s.Username + "-" + s.PHPVersion + ".sock", Version: version}, false
	}
	key := poolKey(version, v.PHPIni)
	return phpPool{
		Name: "xcp-" + s.Username + "-" + key, Socket: "/run/php/xcp-" + s.Username + "-" + version + "-" + key + ".sock",
		Version: version, Ini: sortedIni(v.PHPIni),
	}, true
}

func (w *Web) vhostOf(s *siteData, v Vhost) vhostData {
	d := vhostData{S: s, ServerName: v.Name, Preview: previewName(v.PreviewHost), Alias: "www." + v.Name, DocRoot: s.Home + "/" + v.DocRoot, Include: indentInclude(v.Include), AppPort: v.AppPort, WAF: v.WAF, WAFOff: v.WAFOff}
	p, _ := w.poolOf(s.Site, v)
	d.Socket = p.Socket
	if v.TLS != nil {
		dir := path.Join(w.CertDir, s.Username)
		d.CertFile, d.KeyFile = path.Join(dir, certBase(v.Name)+".crt"), path.Join(dir, certBase(v.Name)+".key")
		d.HTTPSOnly = v.ForceHTTPS && !s.Suspended
	}
	if base, ok := strings.CutPrefix(v.Name, "*."); ok {
		d.ServerName, d.Alias = "wildcard."+base, v.Name
	}
	switch v.Canonical {
	case CanonicalWWW:
		d.Canonical = &canonicalRule{From: regexp.QuoteMeta(v.Name), To: "www." + v.Name}
	case CanonicalBare:
		d.Canonical = &canonicalRule{From: regexp.QuoteMeta("www." + v.Name), To: v.Name}
	}
	if o, err := v.Web.Clean(); err == nil {
		d.Options, d.Blocked = o.directives(v.Name, p.Socket), o.Blocked
		d.Maintenance = o.Maintenance.Enabled
		for _, pd := range o.ProtectedDirs {
			d.Protected = append(d.Protected, protectedData{Dir: d.DocRoot + pd.Path, Realm: pd.Realm, File: path.Join(w.AuthFileDir, s.Username, htpasswdName(v.Name, pd.Path))})
		}
		for _, p := range o.Indexes {
			d.Listed = append(d.Listed, strings.TrimSuffix(d.DocRoot+p, "/"))
		}
		d.HSTS = o.HSTS.header()
	}
	rs := slices.Clone(v.Redirects)
	// Longest path first: Apache uses the first redirect that matches.
	slices.SortStableFunc(rs, func(a, b Redirect) int { return len(b.Path) - len(a.Path) })
	for _, r := range rs {
		d.Redirects = append(d.Redirects, redirectLine(r))
	}
	return d
}

// redirectLine renders a redirect for mod_alias. CheckSite has made sure
// paths and targets hold no quotes, backslashes, spaces or '$'. A redirect
// of the whole site leaves out the path certificates are validated under.
func redirectLine(r Redirect) string {
	const notACME = `(?!\.well-known/acme-challenge/)`
	switch {
	case r.KeepPath && r.Path == "/":
		t := r.Target
		if !strings.HasSuffix(t, "/") {
			t += "/"
		}
		return fmt.Sprintf(`RedirectMatch %d "^/%s(.*)$" "%s$1"`, r.Code, notACME, t)
	case r.KeepPath:
		// Redirect appends what follows the path, starting with "/".
		return fmt.Sprintf(`Redirect %d "%s" "%s"`, r.Code, r.Path, strings.TrimSuffix(r.Target, "/"))
	case r.Path == "/":
		return fmt.Sprintf(`RedirectMatch %d "^/%s" "%s"`, r.Code, notACME, r.Target)
	default:
		return fmt.Sprintf(`RedirectMatch %d "^%s(/.*)?$" "%s"`, r.Code, regexp.QuoteMeta(r.Path), r.Target)
	}
}

func render(t *template.Template, d siteData) []byte {
	var b bytes.Buffer
	if err := t.Execute(&b, d); err != nil {
		panic("agent: template: " + err.Error()) // templates are static and fields validated
	}
	return b.Bytes()
}

// managedFile is one config file the agent writes for a site.
type managedFile struct {
	dir, name string
	content   []byte // nil = must not exist
	unit      string // the service that reads it
	private   bool   // root only (0600): private keys
	gid       int    // not 0: group owner, and 0640 (htpasswd files)
	// restartIf, when set, says that this change of the file needs a full
	// restart of its service, not a graceful reload.
	restartIf func(was, now []byte) bool
}

func (f managedFile) mode() fs.FileMode {
	if f.private {
		return 0o600
	}
	if f.gid != 0 {
		return 0o640
	}
	return 0o644
}

const apacheUnit = "apache2.service"

func fpmUnit(version string) string { return "php" + version + "-fpm.service" }

// SiteResult reports what Apply did.
type SiteResult struct {
	Changed    bool
	PHPVersion string
}

// Apply writes the site's vhost and pool, validates the whole configuration,
// rolls back on failure, and reloads Apache and PHP-FPM gracefully.
func (w *Web) Apply(ctx context.Context, s Site) (SiteResult, error) {
	if err := CheckSite(s); err != nil {
		return SiteResult{}, err
	}
	if _, err := os.Stat(ApachectlPath); err != nil {
		return SiteResult{}, fmt.Errorf("%w: Apache (%s)", ErrNotInstalled, ApachectlPath)
	}
	installed := w.PHPVersions()
	if len(installed) == 0 {
		return SiteResult{}, fmt.Errorf("%w: no PHP-FPM version", ErrNotInstalled)
	}
	version := s.PHPVersion
	if version == "" {
		version = installed[len(installed)-1]
	}
	if !slices.Contains(installed, version) {
		return SiteResult{}, invalid("PHP %s is not installed (installed: %s)", version, strings.Join(installed, ", "))
	}
	s.PHPVersion = version
	d, wild := w.data(s, false), w.data(s, true)
	files := []managedFile{
		{dir: w.VhostDir, name: s.Username + ".conf", content: render(vhostTmpl, d), unit: apacheUnit},
		// Wildcards load after every other vhost, so "*.example.com" never
		// catches a name that another vhost (of any account) serves.
		{dir: w.WildcardDir, name: s.Username + ".conf", unit: apacheUnit},
	}
	if len(wild.Vhosts) > 0 {
		files[1].content = render(vhostTmpl, wild)
	}
	for _, v := range s.Vhosts {
		if v.PHPVersion != "" && !slices.Contains(installed, v.PHPVersion) {
			return SiteResult{}, invalid("%s: PHP %s is not installed (installed: %s)", v.Name, v.PHPVersion, strings.Join(installed, ", "))
		}
	}
	// One file per version, with the pools of that version: the site's, and
	// those of domains with another version or their own php.ini values.
	// An account with extensions of its own has its pools in a PHP-FPM master of its own (ADR-0100).
	own := map[string][]byte{}
	for _, v := range installed {
		f := managedFile{dir: w.poolDir(v), name: "xcp-" + s.Username + ".conf", unit: fpmUnit(v)}
		pv := d
		pv.Pools = slices.DeleteFunc(slices.Clone(d.Pools), func(p phpPool) bool { return p.Version != v })
		if len(pv.Pools) > 0 && !s.Suspended { // a suspended account runs no PHP at all
			if hasCustomExt(s) {
				own[v] = render(poolTmpl, pv)
			} else {
				f.content = render(poolTmpl, pv)
			}
		}
		files = append(files, f)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ensureSupport(); err != nil {
		return SiteResult{}, err
	}
	if err := w.ensureDocRoots(s); err != nil {
		return SiteResult{}, err
	}
	certs, err := w.certFiles(s)
	if err != nil {
		return SiteResult{}, err
	}
	pw, err := w.htpasswdFiles(s)
	if err != nil {
		return SiteResult{}, err
	}
	// A master that is no longer wanted goes before the shared one takes its pools back (they share the sockets' names), and a new one starts after the shared one let go.
	for _, v := range installed {
		if _, ok := own[v]; !ok {
			if err := w.dropMaster(ctx, s.Username, v); err != nil {
				return SiteResult{}, err
			}
		}
	}
	changed, err := w.write(ctx, slices.Concat(files, certs, pw), installed)
	if err == nil {
		for _, v := range installed {
			if pool, ok := own[v]; ok {
				if merr := w.syncMaster(ctx, s, v, pool); merr != nil {
					return SiteResult{Changed: changed, PHPVersion: version}, fmt.Errorf("PHP-FPM %s with its own extensions: %w", v, merr)
				}
			}
		}
	}
	if err == nil {
		err = w.setMicrocache(s)
	}
	if err == nil && w.Front() == FrontNginx {
		if _, nerr := w.syncNginx(ctx); nerr != nil {
			return SiteResult{Changed: changed, PHPVersion: version}, fmt.Errorf("nginx: %w", nerr)
		}
	}
	return SiteResult{Changed: changed, PHPVersion: version}, err
}

// certFiles are the certificate and key files of the account's HTTPS
// vhosts (re-encoded by tlsx, so nothing else reaches them), and removals
// for the files that no vhost uses any more.
func (w *Web) certFiles(s Site) ([]managedFile, error) {
	dir := filepath.Join(w.CertDir, s.Username)
	want := map[string]bool{}
	var out []managedFile
	for _, v := range s.Vhosts {
		if v.TLS == nil {
			continue
		}
		p, err := tlsx.Parse(v.TLS.CertPEM, "", v.TLS.KeyPEM)
		if err != nil {
			return nil, invalid("certificate of %s: %v", v.Name, err)
		}
		b := certBase(v.Name)
		out = append(out,
			managedFile{dir: dir, name: b + ".crt", content: []byte(p.CertPEM), unit: apacheUnit},
			managedFile{dir: dir, name: b + ".key", content: []byte(p.KeyPEM), unit: apacheUnit, private: true})
		want[b+".crt"], want[b+".key"] = true, true
	}
	if len(out) > 0 {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return append(out, w.staleCerts(dir, want)...), nil
}

// staleCerts are removals for the files in dir that are not in keep.
func (w *Web) staleCerts(dir string, keep map[string]bool) []managedFile {
	ents, _ := os.ReadDir(dir) // a missing folder has nothing to remove
	var out []managedFile
	for _, e := range ents {
		if e.Type().IsRegular() && !keep[e.Name()] {
			out = append(out, managedFile{dir: dir, name: e.Name(), unit: apacheUnit})
		}
	}
	return out
}

// ensureDocRoots creates missing document roots below the account's home,
// through fsx (no symlinks followed): folders on the way get 0711 so the web
// server can pass, the document root 0750 with the web server's group and a
// placeholder page. Whatever exists already is left as it is.
func (w *Web) ensureDocRoots(s Site) error {
	uid := int(s.UID)
	gid, webGID := uid, uid
	if g, err := user.LookupGroup(s.Username); err == nil {
		gid, _ = strconv.Atoi(g.Gid)
	}
	if g, err := user.LookupGroup(w.WebUser); err == nil {
		webGID, _ = strconv.Atoi(g.Gid)
	}
	root, err := fsx.OpenRoot(filepath.Join(w.HomesRoot, s.Username))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, v := range s.Vhosts {
		if err := makeDocRoot(root, v, uid, gid, webGID); err != nil {
			return fmt.Errorf("document root %s of %s: %w", v.DocRoot, v.Name, err)
		}
	}
	return nil
}

func makeDocRoot(root *fsx.Root, v Vhost, uid, gid, webGID int) error {
	elems := strings.Split(v.DocRoot, "/")
	for i := range elems {
		rel := strings.Join(elems[:i+1], "/")
		if _, err := root.Lstat(rel); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		last := i == len(elems)-1
		mode, group := fs.FileMode(0o711), gid
		if last {
			mode, group = 0o750, webGID
		}
		if err := root.Mkdir(rel, mode); err != nil {
			return err
		}
		if err := root.Chmod(rel, mode); err != nil { // the umask must not reduce it
			return err
		}
		if last {
			page := rel + "/index.html"
			if err := root.WriteFileAtomic(page, []byte(indexPage(strings.TrimPrefix(v.Name, "*."), v.DocRoot)), 0o644); err != nil {
				return err
			}
			if err := root.Chown(page, uid, gid); err != nil {
				return err
			}
		}
		// Owned by root until here, so the user cannot interfere with the setup.
		if err := root.Chown(rel, uid, group); err != nil {
			return err
		}
	}
	return nil
}

// Remove deletes the site's vhost and pools.
func (w *Web) Remove(ctx context.Context, username string) (bool, error) {
	if err := validate.Username(username); err != nil {
		return false, invalid("username: %v", err)
	}
	if _, err := os.Stat(ApachectlPath); err != nil {
		return false, nil // nothing can have been written without Apache
	}
	installed := w.PHPVersions()
	files := []managedFile{
		{dir: w.VhostDir, name: username + ".conf", unit: apacheUnit},
		{dir: w.WildcardDir, name: username + ".conf", unit: apacheUnit},
	}
	for _, v := range installed {
		files = append(files, managedFile{dir: w.poolDir(v), name: "xcp-" + username + ".conf", unit: fpmUnit(v)})
	}
	certDir := filepath.Join(w.CertDir, username)
	pwDir := filepath.Join(w.AuthFileDir, username)
	w.mu.Lock()
	defer w.mu.Unlock()
	changed, err := w.write(ctx, slices.Concat(files, w.staleCerts(certDir, nil), w.staleCerts(pwDir, nil)), installed)
	if err == nil {
		if es, rerr := os.ReadDir(filepath.Join(w.fpmDir(), username)); rerr == nil {
			for _, e := range es {
				if derr := w.dropMaster(ctx, username, e.Name()); derr != nil {
					err = derr
				}
			}
		}
	}
	if err == nil {
		_ = os.Remove(certDir) // empty now
		_ = os.Remove(pwDir)
	}
	if err == nil {
		err = w.setMicrocache(Site{Username: username})
	}
	if err == nil && w.Front() == FrontNginx {
		_, err = w.syncNginx(ctx)
	}
	return changed, err
}

// ensureSupport creates the vhost and log folders and the suspended page.
func (w *Web) ensureSupport() error {
	for _, dir := range []string{w.VhostDir, w.WildcardDir, w.LogDir, w.SuspendedDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: read by Apache
			return err
		}
	}
	if err := os.MkdirAll(w.CertDir, 0o700); err != nil { // private keys: root only
		return err
	}
	// Only root and adm (xcp-logd) may read the accounts' logs (ADR-0012);
	// Apache writes them as root.
	if g, err := user.LookupGroup(LogGroup); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		if err := os.Chown(w.LogDir, 0, gid); err != nil && os.Geteuid() == 0 {
			return err
		}
		if err := os.Chmod(w.LogDir, 0o750); err != nil { //nolint:gosec // G302: a folder: adm must enter it
			return err
		}
	}
	page := filepath.Join(w.SuspendedDir, "index.html")
	if _, err := os.Stat(page); err == nil {
		return nil
	}
	root, err := fsx.OpenRoot(w.SuspendedDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFileAtomic("index.html", []byte("<!doctype html>\n<meta charset=\"utf-8\">\n<title>Suspended</title>\n"+
		"<p style=\"font-family:sans-serif;margin:3em\">This website is currently suspended.</p>\n"), 0o644)
}

// write applies files, validates, reloads, and rolls back on failure.
func (w *Web) write(ctx context.Context, files []managedFile, installed []string) (bool, error) {
	type prev struct {
		f       managedFile
		old     []byte
		existed bool
	}
	var done []prev
	var changed []managedFile
	restart := map[string]bool{}
	restore := func() {
		for _, p := range done {
			root, err := fsx.OpenRoot(p.f.dir)
			if err != nil {
				continue
			}
			if p.existed {
				_ = root.WriteFileAtomic(p.f.name, p.old, p.f.mode())
				if p.f.gid != 0 {
					_ = root.Chown(p.f.name, 0, p.f.gid)
				}
			} else {
				_ = root.Remove(p.f.name)
			}
			root.Close()
		}
	}
	for _, f := range files {
		root, err := fsx.OpenRoot(f.dir)
		if errors.Is(err, fs.ErrNotExist) && f.content == nil {
			continue // nothing to remove
		}
		if err != nil {
			restore()
			return false, err
		}
		old, rerr := root.ReadFile(f.name, MaxManagedFileSize)
		existed := rerr == nil
		if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			root.Close()
			restore()
			return false, rerr
		}
		switch {
		case f.content == nil && !existed, f.content != nil && existed && bytes.Equal(old, f.content):
			root.Close()
			continue
		case f.content == nil:
			err = root.Remove(f.name)
		default:
			err = root.WriteFileAtomic(f.name, f.content, f.mode())
			if err == nil && f.gid != 0 {
				err = root.Chown(f.name, 0, f.gid)
			}
		}
		root.Close()
		if err != nil {
			restore()
			return false, err
		}
		done = append(done, prev{f, old, existed})
		changed = append(changed, f)
		if f.restartIf != nil && f.restartIf(old, f.content) {
			restart[f.unit] = true
		}
	}
	if len(changed) == 0 {
		return false, nil
	}
	check := w.Check
	if check == nil {
		check = w.check
	}
	if err := check(ctx, installed); err != nil {
		restore()
		return false, err
	}
	// reload-or-restart also starts a service that is not running.
	var reloaded []string
	for _, unit := range reloadOrder(changed) {
		act := ActionReloadOrRestart
		if restart[unit] {
			act = ActionRestart
		}
		if err := w.Services.Do(ctx, unit, act); err != nil {
			// Put the old files back so that a retry writes and reloads
			// again, and let what was already reloaded read them again.
			restore()
			for _, u := range reloaded {
				_ = w.Services.Do(ctx, u, ActionReloadOrRestart)
			}
			return false, fmt.Errorf("reload %s: %w", unit, err)
		}
		reloaded = append(reloaded, unit)
	}
	return true, nil
}

// reloadOrder lists the services to reload for the changed files: PHP-FPM
// versions with a new or changed pool first, so their sockets exist before
// Apache uses them, then Apache, then the versions that only lost a pool.
func reloadOrder(changed []managedFile) []string {
	var gained, apache, lost []string
	for _, f := range changed {
		switch {
		case f.unit == apacheUnit:
			apache = []string{apacheUnit}
		case f.content != nil:
			gained = append(gained, f.unit)
		default:
			lost = append(lost, f.unit)
		}
	}
	return slices.Concat(gained, apache, lost)
}

// check runs Apache's and PHP-FPM's own configuration tests.
func (w *Web) check(ctx context.Context, installed []string) error {
	cmds := []execx.Cmd{{Path: ApachectlPath, Args: []string{"-t"}}}
	for _, v := range installed {
		cmds = append(cmds, execx.Cmd{Path: "/usr/sbin/php-fpm" + v, Args: []string{"-t"}})
	}
	for _, c := range cmds {
		res, err := w.Run.Run(ctx, c)
		var ee *execx.ExitError
		if errors.As(err, &ee) {
			return &ValidationFailedError{Output: strings.TrimSpace(string(res.Stderr) + "\n" + string(res.Stdout))}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// htpasswdName is the password file of a protected folder of a domain.
func htpasswdName(domain, folder string) string {
	h := sha256.Sum256([]byte(domain + "|" + folder))
	return hex.EncodeToString(h[:8]) + ".htpasswd"
}

// htpasswdFiles are the password files of the site's protected folders:
// root:web-group 0640, so the web server's workers can read them and the
// accounts' users cannot. Files of folders that are gone are removed.
func (w *Web) htpasswdFiles(s Site) ([]managedFile, error) {
	if w.AuthFileDir == "" {
		return nil, nil
	}
	dir := filepath.Join(w.AuthFileDir, s.Username)
	want := map[string]bool{}
	var out []managedFile
	gid := 0
	for _, v := range s.Vhosts {
		o, err := v.Web.Clean()
		if err != nil || s.Suspended {
			continue
		}
		for _, pd := range o.ProtectedDirs {
			if gid == 0 {
				g, err := user.LookupGroup(w.WebUser)
				if err != nil {
					return nil, fmt.Errorf("group %s: %w", w.WebUser, err)
				}
				gid, _ = strconv.Atoi(g.Gid)
			}
			var b strings.Builder
			for _, u := range pd.Users {
				b.WriteString(u.Name + ":" + u.Hash + "\n")
			}
			name := htpasswdName(v.Name, pd.Path)
			want[name] = true
			out = append(out, managedFile{dir: dir, name: name, content: []byte(b.String()), unit: apacheUnit, gid: gid})
		}
	}
	if len(want) > 0 {
		if err := w.ensureAuthFileDir(dir, gid); err != nil {
			return nil, err
		}
	}
	return append(out, w.staleCerts(dir, want)...), nil
}

// ensureAuthFileDir creates the account's folder for password files.
func (w *Web) ensureAuthFileDir(dir string, gid int) error {
	for _, d := range []string{w.AuthFileDir, dir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
		if err := os.Chown(d, 0, gid); err != nil && os.Geteuid() == 0 {
			return err
		}
		if err := os.Chmod(d, 0o750); err != nil { //nolint:gosec // G302: a folder the web server's group enters
			return err
		}
	}
	return nil
}
