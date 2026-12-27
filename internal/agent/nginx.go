package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// Nginx in front of Apache (ADM-WEB-01, ADR-0057): Apache listens on the
// loopback only, so its virtual hosts (and every .htaccess) work as before;
// Nginx listens on the server's own addresses, passes plain HTTP to
// Apache's port 80 with the Host kept, and ends TLS with the sites' own
// certificates before passing it to Apache's port 443 by SNI. Apache gets
// the client's address back with mod_remoteip.
const (
	FrontApache     = "apache"
	FrontNginx      = "nginx"
	NginxBin        = "/usr/sbin/nginx"
	NginxUnit       = "nginx.service"
	NginxConfDir    = "/etc/nginx/conf.d"
	NginxConfName   = "xcp-front.conf"
	ApachePortsConf = "/etc/apache2/ports.conf"
	ApacheFrontConf = "front.conf"
	FrontStateFile  = "/etc/xcp/web-front"
	RemoteIPModule  = "/usr/lib/apache2/modules/mod_remoteip.so"
)

// ubuntuPorts is Ubuntu's own ports.conf, put back for Apache alone.
const ubuntuPorts = `# If you just change the port or add more ports here, you will likely also
# have to change the VirtualHost statement in
# /etc/apache2/sites-enabled/000-default.conf

Listen 80

<IfModule ssl_module>
	Listen 443
</IfModule>

<IfModule mod_gnutls.c>
	Listen 443
</IfModule>
`

// frontPorts keeps Apache on the loopback behind Nginx.
const frontPorts = `# Managed by XCP (ADM-WEB-01): Nginx is in front; Apache listens on the loopback only.
Listen 127.0.0.1:80

<IfModule ssl_module>
	Listen 127.0.0.1:443
</IfModule>
`

// frontApache tells Apache that Nginx passes the client's address.
const frontApache = `# Managed by XCP (ADM-WEB-01): the client's address from Nginx in front.
<IfModule !mod_remoteip.c>
    LoadModule remoteip_module ` + RemoteIPModule + `
</IfModule>
RemoteIPHeader X-Forwarded-For
RemoteIPInternalProxy 127.0.0.1
`

// The microcache (ADM-WEB-09, ADR-0198): Nginx in front keeps the pages of
// the sites that ask for it for a few seconds, for visitors without cookies
// or credentials, so a burst of the same request reaches PHP once.
const (
	MicrocacheSeconds = 5
	microcachePath    = "/var/lib/nginx/xcp-microcache" // Nginx creates it, for its workers
)

// microcacheDir holds one file per account: the host names it caches.
func (w *Web) microcacheDir() string { return filepath.Join(filepath.Dir(w.frontFile()), "microcache") }

// microcacheNames are the host names, of every account, that are cached.
func (w *Web) microcacheNames() []string {
	var out []string
	files, _ := os.ReadDir(w.microcacheDir())
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(w.microcacheDir(), f.Name())) //nolint:gosec // G304: our own folder
		if err == nil && f.Type().IsRegular() {
			out = append(out, strings.Fields(string(b))...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// setMicrocache keeps the account's file of cached names; none: no file.
func (w *Web) setMicrocache(s Site) error {
	var names []string
	for _, v := range s.Vhosts {
		if !v.Web.Microcache {
			continue
		}
		names = append(names, v.Name)
		if !strings.HasPrefix(v.Name, "*.") {
			names = append(names, "www."+v.Name)
		}
	}
	p := filepath.Join(w.microcacheDir(), s.Username)
	if len(names) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return putFile(p, []byte(strings.Join(names, "\n")+"\n"))
}

// nginxCert is a site's certificate, with the names it serves.
type nginxCert struct {
	Names     []string
	Cert, Key string
}

// siteCerts finds the sites' certificates in the certificate folder:
// <user>/<name>.crt with its .key; "_wildcard.<base>" is "*.<base>".
func siteCerts(dir string) []nginxCert {
	var out []nginxCert
	users, _ := os.ReadDir(dir)
	for _, u := range users {
		if !u.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(dir, u.Name()))
		for _, f := range files {
			base, ok := strings.CutSuffix(f.Name(), ".crt")
			if !ok || !f.Type().IsRegular() {
				continue
			}
			key := filepath.Join(dir, u.Name(), base+".key")
			if _, err := os.Stat(key); err != nil {
				continue
			}
			names := []string{base, "www." + base}
			if w, ok := strings.CutPrefix(base, "_wildcard."); ok {
				names = []string{"*." + w}
			}
			out = append(out, nginxCert{Names: names, Cert: filepath.ToSlash(filepath.Join(dir, u.Name(), f.Name())), Key: filepath.ToSlash(key)})
		}
	}
	slices.SortFunc(out, func(a, b nginxCert) int { return strings.Compare(a.Names[0], b.Names[0]) })
	return out
}

func listenAddr(ip string, port int) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	return netip.AddrPortFrom(a, uint16(port)).String() //nolint:gosec // G115: 80 or 443
}

const nginxProxy = `        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $xcp_connection;
`

// renderNginx renders Nginx's configuration for the addresses and the sites'
// certificates; defaultCert/Key answer names without one.
func renderNginx(ips []string, certs []nginxCert, cached []string, defaultCert, defaultKey string) string {
	var b strings.Builder
	b.WriteString("# Managed by XCP (ADM-WEB-01): Nginx in front of Apache. Do not edit: changes are overwritten.\n")
	b.WriteString("map $http_upgrade $xcp_connection {\n    default upgrade;\n    ''      close;\n}\n")
	b.WriteString("proxy_http_version 1.1;\nclient_max_body_size 0;\nproxy_read_timeout 300s;\nproxy_send_timeout 300s;\nserver_tokens off;\n")
	cache := ""
	if len(cached) > 0 {
		fmt.Fprintf(&b, "proxy_cache_path %s levels=1:2 keys_zone=xcp_micro:10m max_size=1g inactive=10m use_temp_path=off;\n", microcachePath)
		b.WriteString("map $host $xcp_micro_site {\n    hostnames;\n    default 0;\n")
		for _, n := range cached {
			fmt.Fprintf(&b, "    %s 1;\n", n)
		}
		// A visitor with a cookie or credentials may see a page of their own: never stored, never served from the cache.
		b.WriteString("}\nmap $http_cookie$http_authorization $xcp_micro_anon {\n    '' 1;\n    default 0;\n}\n")
		b.WriteString("map $xcp_micro_site$xcp_micro_anon $xcp_micro_skip {\n    11 0;\n    default 1;\n}\n")
		// Only the cached sites say how the cache answered: an empty header is not sent.
		b.WriteString("map $xcp_micro_site $xcp_micro_status {\n    1 $upstream_cache_status;\n    default '';\n}\n")
		cache = fmt.Sprintf("        proxy_cache xcp_micro;\n        proxy_cache_key $scheme$host$request_uri;\n        proxy_cache_valid 200 301 302 %ds;\n"+
			"        proxy_cache_bypass $xcp_micro_skip;\n        proxy_no_cache $xcp_micro_skip;\n        proxy_cache_lock on;\n"+
			"        proxy_cache_use_stale updating;\n        add_header X-Cache $xcp_micro_status;\n", MicrocacheSeconds)
	}
	listen := func(port int, extra string) {
		for _, ip := range ips {
			if a := listenAddr(ip, port); a != "" {
				fmt.Fprintf(&b, "    listen %s%s;\n", a, extra)
			}
		}
	}
	b.WriteString("server {\n")
	listen(80, " default_server")
	b.WriteString("    server_name _;\n    location / {\n        proxy_pass http://127.0.0.1:80;\n" + nginxProxy + cache + "    }\n}\n")
	tls := func(names string, cert, key, extra string) {
		b.WriteString("server {\n")
		listen(443, " ssl http2"+extra)
		fmt.Fprintf(&b, "    server_name %s;\n    ssl_certificate %s;\n    ssl_certificate_key %s;\n", names, cert, key)
		b.WriteString("    location / {\n        proxy_pass https://127.0.0.1:443;\n        proxy_ssl_server_name on;\n        proxy_ssl_name $host;\n        proxy_ssl_verify off;\n" + nginxProxy + cache + "    }\n}\n")
	}
	tls("_", defaultCert, defaultKey, " default_server")
	for _, c := range certs {
		tls(strings.Join(c.Names, " "), c.Cert, c.Key, "")
	}
	return b.String()
}

func (w *Web) nginxBin() string {
	if w.NginxPath != "" {
		return w.NginxPath
	}
	return NginxBin
}

func (w *Web) frontFile() string {
	if w.FrontFile != "" {
		return w.FrontFile
	}
	return FrontStateFile
}

// Front is the web front: FrontNginx or FrontApache.
func (w *Web) Front() string {
	b, err := os.ReadFile(w.frontFile())
	if err == nil && strings.TrimSpace(string(b)) == FrontNginx {
		return FrontNginx
	}
	return FrontApache
}

func (w *Web) nginxConfig() string {
	ips := w.Interfaces
	if ips == nil {
		return ""
	}
	return renderNginx(ips(), siteCerts(w.CertDir), w.microcacheNames(), w.DefaultCert, w.DefaultKey)
}

func (w *Web) nginxDir() string {
	if w.NginxDir != "" {
		return w.NginxDir
	}
	return NginxConfDir
}

func (w *Web) portsConf() string {
	if w.PortsConf != "" {
		return w.PortsConf
	}
	return ApachePortsConf
}

type fileWrite struct {
	path    string
	content []byte // nil: removed
}

type savedFile struct {
	path    string
	old     []byte
	existed bool
}

func saveFile(p string) savedFile {
	b, err := os.ReadFile(p) //nolint:gosec // G304: fixed paths
	return savedFile{path: p, old: b, existed: err == nil}
}

func (f savedFile) restore() {
	if f.existed {
		_ = os.WriteFile(f.path, f.old, 0o644) //nolint:forbidigo,gosec // G306: putting back a config file as it was
		return
	}
	_ = os.Remove(f.path)
}

func putFile(p string, content []byte) error {
	dir, name := filepath.Dir(p), filepath.Base(p)
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: config folders others read
		return err
	}
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if content == nil {
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return root.WriteFileAtomic(name, content, 0o644)
}

func (w *Web) nginxCheck(ctx context.Context) error {
	if w.Run == nil {
		return nil
	}
	res, err := w.Run.Run(ctx, execx.Cmd{Path: w.nginxBin(), Args: []string{"-t", "-q"}})
	var ee *execx.ExitError
	if errors.As(err, &ee) {
		return &ValidationFailedError{Output: strings.TrimSpace(string(res.Stderr) + "\n" + string(res.Stdout))}
	}
	return err
}

// SetFront puts Nginx in front of Apache, or leaves Apache alone again.
// Apache restarts (its ports change); if anything fails, the old files come
// back and Apache restarts on them.
func (w *Web) SetFront(ctx context.Context, mode string) (bool, error) {
	if mode != FrontNginx && mode != FrontApache {
		return false, invalid("the web front is nginx or apache")
	}
	if mode == FrontNginx {
		if _, err := os.Stat(w.nginxBin()); err != nil {
			return false, fmt.Errorf("%w: Nginx (run xcp-install again)", ErrNotInstalled)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Front() == mode {
		if mode == FrontNginx {
			return w.syncNginx(ctx)
		}
		return false, nil
	}
	nginxConf := filepath.Join(w.nginxDir(), NginxConfName)
	frontConf := filepath.Join(filepath.Dir(w.VhostDir), ApacheFrontConf)
	saved := []savedFile{saveFile(nginxConf), saveFile(w.portsConf()), saveFile(frontConf), saveFile(w.frontFile())}
	rollback := func() {
		for _, f := range saved {
			f.restore()
		}
		_ = w.Services.Do(ctx, apacheUnit, ActionRestart)
	}
	var writes []fileWrite
	if mode == FrontNginx {
		writes = append(writes,
			fileWrite{nginxConf, []byte(w.nginxConfig())},
			fileWrite{w.portsConf(), []byte(frontPorts)},
			fileWrite{frontConf, []byte(frontApache)},
		)
	} else {
		if err := w.Services.Do(ctx, NginxUnit, ActionStop); err != nil {
			return false, err
		}
		_ = w.Services.Do(ctx, NginxUnit, ActionDisable)
		writes = append(writes,
			fileWrite{nginxConf, nil},
			fileWrite{w.portsConf(), []byte(ubuntuPorts)},
			fileWrite{frontConf, nil},
		)
	}
	for _, f := range writes {
		if err := putFile(f.path, f.content); err != nil {
			rollback()
			return false, err
		}
	}
	check := w.Check
	if check == nil {
		check = w.check
	}
	if err := check(ctx, w.PHPVersions()); err != nil {
		rollback()
		return false, err
	}
	if mode == FrontNginx {
		if err := w.nginxCheck(ctx); err != nil {
			rollback()
			return false, err
		}
	}
	if err := w.Services.Do(ctx, apacheUnit, ActionRestart); err != nil {
		rollback()
		return false, fmt.Errorf("restart Apache: %w", err)
	}
	if mode == FrontNginx {
		_ = w.Services.Do(ctx, NginxUnit, ActionEnable)
		if err := w.Services.Do(ctx, NginxUnit, ActionRestart); err != nil {
			_ = w.Services.Do(ctx, NginxUnit, ActionStop)
			rollback()
			return false, fmt.Errorf("start Nginx: %w", err)
		}
	}
	if err := putFile(w.frontFile(), []byte(mode+"\n")); err != nil {
		return true, err
	}
	return true, nil
}

// syncNginx writes Nginx's configuration again when the sites' certificates
// or the addresses changed, and reloads it; the old one comes back if Nginx
// refuses it. Callers hold w.mu.
func (w *Web) syncNginx(ctx context.Context) (bool, error) {
	conf := filepath.Join(w.nginxDir(), NginxConfName)
	saved := saveFile(conf)
	content := w.nginxConfig()
	if saved.existed && string(saved.old) == content {
		return false, nil
	}
	if err := putFile(conf, []byte(content)); err != nil {
		return false, err
	}
	if err := w.nginxCheck(ctx); err != nil {
		saved.restore()
		return false, err
	}
	if err := w.Services.Do(ctx, NginxUnit, ActionReloadOrRestart); err != nil {
		saved.restore()
		return false, err
	}
	return true, nil
}
