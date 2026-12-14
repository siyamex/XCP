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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// DNSDriver is what the agent needs of a DNS server: PowerDNS (DNS) or BIND (Bind). The panel's database is the source of truth
// in both; Apply makes the server hold exactly the zone it is given.
type DNSDriver interface {
	Apply(ctx context.Context, z Zone) (bool, error)
	Differs(ctx context.Context, z Zone) (bool, error)
	Delete(ctx context.Context, zone string) (bool, error)
	List(ctx context.Context) ([]string, error)
	DNSSECKeys(ctx context.Context, zone string) ([]DNSSECKey, error)
}

// Paths of the BIND driver (06-service-drivers.md §5, ADR-0116).
const (
	BindZoneDir        = "/var/lib/bind/xcp"
	BindConf           = "/etc/bind/xcp-zones.conf" // included by named.conf.local; its presence means BIND is the driver
	NamedCheckzonePath = "/usr/bin/named-checkzone"
	NamedCheckconfPath = "/usr/bin/named-checkconf"
	RndcPath           = "/usr/sbin/rndc"
	bindZonePrefix     = "db."
	bindHeader         = "; xcp-zone"
)

// Bind serves hosted zones with BIND: a zone file for each zone, a configuration file that lists them, named-checkzone before a
// file is used, and rndc to make BIND read what changed. DNSSEC is not offered by this driver.
type Bind struct {
	ZoneDir string
	Conf    string
	Run     *execx.Runner
	Now     func() time.Time
	// tool runs a program; tests replace it.
	tool func(ctx context.Context, path string, args ...string) ([]byte, error)
	mu   sync.Mutex
}

func (b *Bind) zoneDir() string {
	if b.ZoneDir != "" {
		return b.ZoneDir
	}
	return BindZoneDir
}

func (b *Bind) confPath() string {
	if b.Conf != "" {
		return b.Conf
	}
	return BindConf
}

func (b *Bind) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Bind) exec(ctx context.Context, path string, args ...string) ([]byte, error) {
	if b.tool != nil {
		return b.tool(ctx, path, args...)
	}
	if b.Run == nil {
		return nil, errors.New("no way to run BIND's tools")
	}
	res, err := b.Run.Run(ctx, execx.Cmd{Path: path, Args: args, Timeout: time.Minute, MaxOutput: 64 << 10})
	out := bytes.TrimSpace(append(res.Stdout, res.Stderr...))
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, out)
	}
	return out, nil
}

func (b *Bind) installed() error {
	if _, err := os.Stat(b.confPath()); err != nil {
		return fmt.Errorf("%w: BIND (no %s)", ErrNotInstalled, b.confPath())
	}
	return nil
}

// bindZone is a zone file as it was read back.
type bindZone struct {
	secondaries []string
	serial      uint32
	soaNames    string // "<ns> <hostmaster> <timers>"
	body        string // everything after the SOA line
}

func zoneFileName(zone string) string { return bindZonePrefix + zone }

var soaLineRe = regexp.MustCompile(`^(\S+) \d+ IN SOA (\S+) (\S+) (\d+) (.*)$`)

// render writes the zone file: a header with the zone's secondaries, the SOA, then the records. The body (the records) does not
// hold the serial, so two renderings of the same zone are equal.
func renderBind(z Zone, serial uint32) (file, body string) {
	var rr strings.Builder
	want := desired(z)
	keys := make([]rrKey, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, c rrKey) int { return strings.Compare(a.name+" "+a.typ, c.name+" "+c.typ) })
	for _, k := range keys {
		s := want[k]
		for _, c := range s.contents {
			fmt.Fprintf(&rr, "%s %d IN %s %s\n", k.name, s.ttl, k.typ, c)
		}
	}
	body = rr.String()
	var f strings.Builder
	fmt.Fprintf(&f, "%s secondaries=%s\n", bindHeader, strings.Join(z.Secondaries, ","))
	fmt.Fprintf(&f, "%s %d IN SOA %s %s %d %s\n", fqdn(z.Name), nsTTL, fqdn(z.Nameservers[0]), fqdn(z.Hostmaster), serial, soaTimers)
	f.WriteString(body)
	return f.String(), body
}

func parseBind(raw string) (bindZone, bool) {
	lines := strings.SplitN(raw, "\n", 3)
	if len(lines) < 3 || !strings.HasPrefix(lines[0], bindHeader+" secondaries=") {
		return bindZone{}, false
	}
	m := soaLineRe.FindStringSubmatch(lines[1])
	if m == nil {
		return bindZone{}, false
	}
	serial, _ := strconv.ParseUint(m[4], 10, 32)
	z := bindZone{serial: uint32(serial), soaNames: m[2] + " " + m[3] + " " + m[5], body: lines[2]} //nolint:gosec // G115: parsed with 32 bits
	if s := strings.TrimPrefix(lines[0], bindHeader+" secondaries="); s != "" {
		z.secondaries = strings.Split(s, ",")
	}
	return z, true
}

// nextSerial is the next date-based serial (YYYYMMDDnn) after current.
func (b *Bind) nextSerial(current uint32) uint32 {
	n := b.now().UTC()
	base := uint32(n.Year()*10000+int(n.Month())*100+n.Day()) * 100 //nolint:gosec // G115: a date
	if current >= base {
		return current + 1
	}
	return base
}

func (b *Bind) read(rel string) (bindZone, bool, error) {
	root, err := fsx.OpenRoot(b.zoneDir())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return bindZone{}, false, fmt.Errorf("%w: BIND (no %s)", ErrNotInstalled, b.zoneDir())
		}
		return bindZone{}, false, err
	}
	defer root.Close()
	raw, err := root.ReadFile(rel, 32<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return bindZone{}, false, nil
	}
	if err != nil {
		return bindZone{}, false, err
	}
	z, ok := parseBind(string(raw))
	return z, ok, nil
}

// Apply makes BIND serve the zone: the file is checked with named-checkzone before it replaces the old one, then BIND reloads it.
func (b *Bind) Apply(ctx context.Context, z Zone) (bool, error) { return b.apply(ctx, z, false) }

// Differs reports whether Apply would change anything.
func (b *Bind) Differs(ctx context.Context, z Zone) (bool, error) { return b.apply(ctx, z, true) }

func (b *Bind) apply(ctx context.Context, z Zone, dry bool) (bool, error) {
	if err := CheckZone(z); err != nil {
		return false, err
	}
	if z.DNSSEC {
		return false, &ValidationFailedError{Output: "DNSSEC is not available with the BIND driver: switch it off for this zone"}
	}
	if err := b.installed(); err != nil {
		return false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name := zoneFileName(z.Name)
	cur, found, err := b.read(name)
	if err != nil {
		return false, err
	}
	_, body := renderBind(z, 0)
	soaWant := fqdn(z.Nameservers[0]) + " " + fqdn(z.Hostmaster) + " " + soaTimers
	if found && cur.body == body && cur.soaNames == soaWant && slices.Equal(cur.secondaries, z.Secondaries) {
		if dry {
			return b.confDiffers(ctx)
		}
		return b.syncConf(ctx, "")
	}
	if dry {
		return true, nil
	}
	file, _ := renderBind(z, b.nextSerial(cur.serial))
	root, err := fsx.OpenRoot(b.zoneDir())
	if err != nil {
		return false, err
	}
	defer root.Close()
	check := name + ".check"
	if err := root.WriteFileAtomic(check, []byte(file), 0o644); err != nil {
		return false, err
	}
	_, err = b.exec(ctx, NamedCheckzonePath, "-q", z.Name, filepath.Join(b.zoneDir(), check))
	if err != nil {
		_ = root.Remove(check)
		return false, &ValidationFailedError{Output: "BIND refuses this zone: " + err.Error()}
	}
	// The file BIND checked is the one it is given: written whole under the real name (replacing the old file at once).
	err = root.WriteFileAtomic(name, []byte(file), 0o644)
	_ = root.Remove(check)
	if err != nil {
		return false, err
	}
	reload := ""
	if found {
		reload = z.Name
	}
	if _, err := b.syncConf(ctx, reload); err != nil {
		return true, err
	}
	return true, nil
}

// zones lists the zone files of the zone folder with their secondaries.
func (b *Bind) zones() (map[string]bindZone, error) {
	root, err := fsx.OpenRoot(b.zoneDir())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: BIND (no %s)", ErrNotInstalled, b.zoneDir())
		}
		return nil, err
	}
	defer root.Close()
	ents, err := root.ReadDir(".")
	if err != nil {
		return nil, err
	}
	out := map[string]bindZone{}
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, bindZonePrefix) || strings.HasSuffix(n, ".check") || !e.Type().IsRegular() {
			continue
		}
		zone := strings.TrimPrefix(n, bindZonePrefix)
		if d, err := validate.Domain(zone); err != nil || d != zone {
			continue // not a file of ours
		}
		raw, err := root.ReadFile(n, 32<<20)
		if err != nil {
			return nil, err
		}
		if z, ok := parseBind(string(raw)); ok {
			out[zone] = z
		}
	}
	return out, nil
}

// renderConf is the configuration that lists the zones.
func (b *Bind) renderConf(zs map[string]bindZone) string {
	names := make([]string, 0, len(zs))
	for n := range zs {
		names = append(names, n)
	}
	slices.Sort(names)
	var c strings.Builder
	c.WriteString("# Managed by XCP (xcp-agent); changes are overwritten. One zone file for each zone in " + b.zoneDir() + ".\n")
	for _, n := range names {
		z := zs[n]
		fmt.Fprintf(&c, "zone %q { type primary; file %q; ", n, filepath.Join(b.zoneDir(), zoneFileName(n)))
		if len(z.secondaries) > 0 {
			list := strings.Join(z.secondaries, "; ") + ";"
			fmt.Fprintf(&c, "notify explicit; also-notify { %s }; allow-transfer { %s }; ", list, list)
		} else {
			c.WriteString("notify no; allow-transfer { none; }; ")
		}
		c.WriteString("};\n")
	}
	return c.String()
}

func (b *Bind) confDiffers(context.Context) (bool, error) {
	zs, err := b.zones()
	if err != nil {
		return false, err
	}
	old, err := os.ReadFile(b.confPath())
	if err != nil {
		return false, err
	}
	return string(old) != b.renderConf(zs), nil
}

// syncConf makes the configuration list the zone files there are, and tells BIND: reconfig when the list changed, and a reload of
// reloadZone (when not empty) because its file changed.
func (b *Bind) syncConf(ctx context.Context, reloadZone string) (bool, error) {
	zs, err := b.zones()
	if err != nil {
		return false, err
	}
	want := b.renderConf(zs)
	old, _ := os.ReadFile(b.confPath())
	confChanged := string(old) != want
	if confChanged {
		dir, err := fsx.OpenRoot(filepath.Dir(b.confPath()))
		if err != nil {
			return false, err
		}
		defer dir.Close()
		if err := dir.WriteFileAtomic(filepath.Base(b.confPath()), []byte(want), 0o644); err != nil {
			return false, err
		}
		if _, err := b.exec(ctx, NamedCheckconfPath); err != nil {
			_ = dir.WriteFileAtomic(filepath.Base(b.confPath()), old, 0o644) // BIND must not be left with a configuration it refuses
			return false, &ValidationFailedError{Output: "BIND refuses the configuration, so it was not kept: " + err.Error()}
		}
		if _, err := b.exec(ctx, RndcPath, "reconfig"); err != nil {
			return true, err
		}
	}
	if reloadZone != "" {
		if _, err := b.exec(ctx, RndcPath, "reload", reloadZone); err != nil {
			return confChanged, err
		}
		return true, nil
	}
	return confChanged, nil
}

// Delete removes a zone's file and its entry; it reports whether there was one.
func (b *Bind) Delete(ctx context.Context, zone string) (bool, error) {
	if n, err := validate.Domain(zone); err != nil || n != zone {
		return false, invalid("zone %q is not a normalised domain name", zone)
	}
	if err := b.installed(); err != nil {
		return false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	root, err := fsx.OpenRoot(b.zoneDir())
	if err != nil {
		return false, err
	}
	defer root.Close()
	err = root.Remove(zoneFileName(zone))
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if _, err := b.syncConf(ctx, ""); err != nil {
		return existed, err
	}
	return existed, nil
}

// List names the zones BIND serves from this folder.
func (b *Bind) List(context.Context) ([]string, error) {
	if err := b.installed(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	zs, err := b.zones()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(zs))
	for n := range zs {
		out = append(out, n)
	}
	slices.Sort(out)
	return out, nil
}

// DNSSECKeys returns none: the BIND driver does not sign zones.
func (b *Bind) DNSSECKeys(context.Context, string) ([]DNSSECKey, error) { return nil, nil }
