package install

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // the PowerDNS zone database is created with XCP's own S\"Lite
)

// PowerDNS files (06-service-drivers.md §5).
const (
	PDNSConf     = "/etc/powerdns/pdns.d/xcp.conf"
	PDNSDatabase = "/var/lib/powerdns/xcp.sqlite3"
	PDNSKeyFile  = SecretsDir + "/pdns-api-key" //nolint:gosec // G101: a file path, not a credential
)

// pdnsConf is PowerDNS's configuration. It listens on this server's own
// addresses rather than on every address, because systemd-resolved holds
// 127.0.0.53:53; the API is reachable from localhost only.
func pdnsConf(key string, ips []string) string {
	addrs := append([]string{"127.0.0.1", "::1"}, ips...)
	return "# Managed by XCP (xcp-install); changes are overwritten.\n" +
		"# Zones are kept in the database and changed only through the API by xcp-agent.\n" +
		"launch=gsqlite3\n" +
		"gsqlite3-database=" + PDNSDatabase + "\n" +
		"gsqlite3-dnssec=yes\n" +
		"local-address=" + strings.Join(addrs, ", ") + "\n" +
		"local-address-nonexist-fail=no\n" +
		"primary=yes\n" + // may tell secondaries of changes and let them transfer a zone (ADM-DNS-06); a Native zone does neither
		"api=yes\n" +
		"api-key=" + key + "\n" +
		"webserver=yes\n" +
		"webserver-address=127.0.0.1\n" +
		"webserver-port=8081\n" +
		"webserver-allow-from=127.0.0.1/32\n"
}

func (in *installer) dns(ctx context.Context) error {
	if in.o.NoDNS {
		in.logf("    skipped (--no-dns)")
		return nil
	}
	driver, err := in.dnsDriver()
	if err != nil {
		return err
	}
	if driver == DNSBind {
		return in.bind(ctx)
	}
	if in.o.DryRun {
		in.logf("    would install pdns-server and pdns-backend-sqlite3, write %s and create %s", PDNSConf, PDNSDatabase)
		return nil
	}
	installed, err := in.o.Sys.InstallDNSServer(ctx)
	if err != nil {
		return err
	}
	if installed {
		in.changed("installed pdns-server and pdns-backend-sqlite3")
	}
	uid, gid, err := in.o.Sys.LookupIDs("pdns")
	if err != nil {
		return err
	}
	in.pdnsGID = gid
	key, err := in.pdnsKey()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(in.path(filepath.ToSlash(filepath.Dir(PDNSConf))), 0o755); err != nil { //nolint:gosec // G301: like the rest of /etc
		return err
	}
	wrote, err := in.writeFile(PDNSConf, []byte(pdnsConf(key, in.o.IPs)), 0o640, rootPDNS, false)
	if err != nil {
		return err
	}
	created, err := in.pdnsDatabase(uid, gid)
	if err != nil {
		return err
	}
	if err := in.o.Sys.Systemctl(ctx, "enable", "--now", "pdns.service"); err != nil {
		return err
	}
	if installed || wrote || created {
		return in.o.Sys.Systemctl(ctx, "restart", "pdns.service")
	}
	return nil
}

// pdnsKey returns the PowerDNS API key, made once and then kept. Only root
// (xcp-agent) reads it.
func (in *installer) pdnsKey() (string, error) {
	if b, err := os.ReadFile(in.path(PDNSKeyFile)); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		_, err := in.writeFile(PDNSKeyFile, nil, 0o600, rootRoot, true) // fix mode/owner only
		return strings.TrimSpace(string(b)), err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	key := hex.EncodeToString(b)
	_, err := in.writeFile(PDNSKeyFile, []byte(key+"\n"), 0o600, rootRoot, false)
	return key, err
}

// pdnsDatabase creates PowerDNS's S\"Lite database from the schema that
// comes with it, owned by PowerDNS. An existing database is kept.
func (in *installer) pdnsDatabase(uid, gid int) (bool, error) {
	p := in.path(PDNSDatabase)
	if _, err := os.Stat(p); err == nil {
		return false, in.o.Sys.Chown(p, uid, gid)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	schema, err := in.o.Sys.PDNSSchema()
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // G301: owned by the package normally
		return false, err
	}
	tmp := p + ".new"
	_ = os.Remove(tmp)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(tmp))
	if err != nil {
		return false, err
	}
	_, err = db.Exec(string(schema))
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Chmod(tmp, 0o600); err != nil { // PowerDNS owns it
		return false, err
	}
	if err := in.o.Sys.Chown(tmp, uid, gid); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, p); err != nil {
		return false, err
	}
	in.changed("file " + PDNSDatabase)
	return true, nil
}

// DNS drivers.
const (
	DNSPowerDNS = "powerdns"
	DNSBind     = "bind"
	// BindConf lists the zones of the BIND driver; it exists only on a server set up for BIND, which is how the agent knows (ADR-0116).
	BindConf    = "/etc/bind/xcp-zones.conf"
	BindZoneDir = "/var/lib/bind/xcp"
	bindOptions = "/etc/bind/named.conf.options"
	bindLocal   = "/etc/bind/named.conf.local"
)

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// dnsDriver is the driver asked for, else the one the server already has, else PowerDNS. Zones are not moved from one driver to the other.
func (in *installer) dnsDriver() (string, error) {
	have := ""
	switch {
	case exists(in.path(BindConf)):
		have = DNSBind
	case exists(in.path(PDNSConf)):
		have = DNSPowerDNS
	}
	want := strings.ToLower(strings.TrimSpace(in.o.DNSDriver))
	switch want {
	case "":
		if have != "" {
			return have, nil
		}
		return DNSPowerDNS, nil
	case DNSPowerDNS, DNSBind:
	default:
		return "", errors.New("--dns-driver is powerdns or bind")
	}
	if have != "" && have != want {
		return "", errors.New("this server's DNS runs on " + have + ": moving its zones to " + want + " is not supported")
	}
	return want, nil
}

// bindOptionsConf makes BIND an authoritative server only, on this server's own addresses (systemd-resolved holds 127.0.0.53:53).
func bindOptionsConf(ips []string) string {
	v4, v6 := []string{"127.0.0.1"}, []string{"::1"}
	for _, ip := range ips {
		if a, err := netip.ParseAddr(ip); err == nil && !a.IsLoopback() {
			if a.Is4() {
				v4 = append(v4, a.String())
			} else {
				v6 = append(v6, a.String())
			}
		}
	}
	return "// Managed by XCP (xcp-install); changes are overwritten.\n" +
		"// Zones are listed in " + BindConf + " and kept by xcp-agent.\n" +
		"options {\n" +
		"\tdirectory \"/var/cache/bind\";\n" +
		"\tlisten-on { " + strings.Join(v4, "; ") + "; };\n" +
		"\tlisten-on-v6 { " + strings.Join(v6, "; ") + "; };\n" +
		"\trecursion no;\n" +
		"\tallow-query { any; };\n" +
		"\tallow-transfer { none; };\n" +
		"\tdnssec-validation no;\n" +
		"\tversion none;\n" +
		"};\n"
}

func (in *installer) bind(ctx context.Context) error {
	if in.o.DryRun {
		in.logf("    would install bind9, write %s, %s and %s, and start named", bindOptions, BindConf, bindLocal)
		return nil
	}
	installed, err := in.o.Sys.InstallBind(ctx)
	if err != nil {
		return err
	}
	if installed {
		in.changed("installed bind9 and bind9-utils")
	}
	if err := os.MkdirAll(in.path(BindZoneDir), 0o755); err != nil { //nolint:gosec // G301: zone files are public data that named reads
		return err
	}
	if err := os.MkdirAll(in.path("/etc/bind"), 0o755); err != nil { //nolint:gosec // G301: like the rest of /etc (the package makes it too)
		return err
	}
	wrote, err := in.writeFile(bindOptions, []byte(bindOptionsConf(in.o.IPs)), 0o644, rootRoot, false)
	if err != nil {
		return err
	}
	freshConf := !exists(in.path(BindConf))
	if freshConf {
		w, err := in.writeFile(BindConf, []byte("# Managed by XCP (xcp-agent); changes are overwritten.\n"), 0o644, rootRoot, false)
		if err != nil {
			return err
		}
		wrote = wrote || w
	}
	local, err := os.ReadFile(in.path(bindLocal))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if line := "include \"" + BindConf + "\";\n"; !strings.Contains(string(local), line) {
		if len(local) > 0 && !strings.HasSuffix(string(local), "\n") {
			local = append(local, '\n')
		}
		w, err := in.writeFile(bindLocal, append(local, []byte("// XCP's zones\n"+line)...), 0o644, rootRoot, false)
		if err != nil {
			return err
		}
		wrote = wrote || w
	}
	if err := in.o.Sys.Systemctl(ctx, "enable", "--now", "named.service"); err != nil {
		return err
	}
	if installed || wrote {
		if err := in.o.Sys.Systemctl(ctx, "restart", "named.service"); err != nil {
			return err
		}
	}
	if freshConf {
		// The agent chose its DNS driver and the unit behind "dns" when it started, before this file was there.
		return in.o.Sys.Systemctl(ctx, "restart", "xcp-agent.service")
	}
	return nil
}
