package agent

import (
	"context"
	"crypto/sha1" //nolint:gosec // G505: an OpenPGP v4 fingerprint is defined as SHA-1
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/osinfo"
)

// Installing and removing PHP versions (ADR-0248). A distribution ships one PHP; the others come from packages.sury.org, the
// source of Debian's PHP maintainer, for Debian and Ubuntu. The agent adds it only when the server's own sources lack the version.
const (
	UpdateAlternativesPath = "/usr/bin/update-alternatives"

	phpSourceURL   = "https://packages.sury.org/php/"
	phpKeyURL      = phpSourceURL + "apt.gpg"
	phpKeyPrint    = "15058500A0235D97F5D10063B188E2B695BD4743" // the key's lifetime is extended now and then, so it is fetched and checked by fingerprint
	phpSourceFile  = "/etc/apt/sources.list.d/xcp-php.sources"
	phpKeyringFile = "/usr/share/keyrings/xcp-php.gpg"
	phpAptTime     = 30 * time.Minute
)

// installablePHP are the versions that source has.
var installablePHP = []string{"5.6", "7.0", "7.1", "7.2", "7.3", "7.4", "8.0", "8.1", "8.2", "8.3", "8.4", "8.5", "8.6"}

// phpPackages are the parts of a PHP version, what the apps and WordPress need; the first two must exist, a version lacks some of the others.
var phpPackages = []string{
	"fpm", "cli", "mysql", "mbstring", "xml", "gd", "zip", "curl", "intl", "sqlite3", "opcache", "bcmath", "soap", "pgsql", "redis", "memcached", "imagick", "gmp", "imap",
}

var codenameRe = regexp.MustCompile(`^[a-z]{3,20}$`)

func (w *Web) aptPath(p string) string { return filepath.Join(w.AptRoot, p) }

func osCodename() (string, error) {
	if osinfo.RHEL() {
		return "", invalid("installing PHP versions from the panel works on Debian and Ubuntu, not on this system")
	}
	b, err := os.ReadFile(OSReleaseFile)
	if err != nil {
		return "", err
	}
	c := osinfo.Field(string(b), "VERSION_CODENAME")
	if !codenameRe.MatchString(c) {
		return "", invalid("this system does not say which release it is")
	}
	return c, nil
}

// InstallablePHP are the versions PHPInstall takes on this system, oldest first; none where it does not work.
func (w *Web) InstallablePHP() []string {
	if _, err := w.codename(); err != nil {
		return nil
	}
	return slices.Clone(installablePHP)
}

func (w *Web) codename() (string, error) {
	if w.Codename != nil {
		return w.Codename()
	}
	return osCodename()
}

// checkKeyring accepts a binary OpenPGP keyring with exactly one primary key, the one with this v4 fingerprint, and no secret key.
func checkKeyring(b []byte, fingerprint string) error {
	bad := errors.New("the package source's signing key is not a keyring")
	found := 0
	for len(b) > 0 {
		tag, n := 0, 0
		if b[0]&0x80 == 0 || len(b) < 2 {
			return bad
		}
		if b[0]&0x40 != 0 { // new format
			tag = int(b[0] & 0x3f)
			switch l := int(b[1]); {
			case l < 192:
				n, b = l, b[2:]
			case l < 224 && len(b) >= 3:
				n, b = (l-192)<<8+int(b[2])+192, b[3:]
			case l == 255 && len(b) >= 6:
				n, b = int(binary.BigEndian.Uint32(b[2:6])), b[6:]
			default:
				return bad
			}
		} else {
			tag = int(b[0]>>2) & 0x0f
			switch size := 1 << (b[0] & 3); {
			case size == 8 || len(b) < 1+size:
				return bad
			default:
				for _, c := range b[1 : 1+size] {
					n = n<<8 | int(c)
				}
				b = b[1+size:]
			}
		}
		if n > len(b) {
			return bad
		}
		switch tag {
		case 5, 7:
			return bad // a secret key
		case 6:
			if found++; found > 1 || n == 0 || n > 0xffff || b[0] != 4 {
				return errors.New("the package source's keyring holds another key than expected")
			}
			h := sha1.New() //nolint:gosec // G401: see the import
			h.Write([]byte{0x99, byte(n >> 8), byte(n)})
			h.Write(b[:n])
			if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), fingerprint) {
				return errors.New("the package source's signing key is not the expected one")
			}
		}
		b = b[n:]
	}
	if found != 1 {
		return bad
	}
	return nil
}

func (w *Web) fetchPHPKey(ctx context.Context) ([]byte, error) {
	if w.PHPKey != nil {
		return w.PHPKey(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, phpKeyURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the PHP package source does not answer: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the PHP package source answered %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	return b, checkKeyring(b, phpKeyPrint)
}

func (w *Web) apt(ctx context.Context, out *strings.Builder, path string, args ...string) (string, error) {
	env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=a")
	if path == AptGetPath {
		args = append([]string{"-o", "DPkg::Lock::Timeout=600", "-o", "Dpkg::Options::=--force-confold"}, args...)
	}
	r, err := w.Run.Run(ctx, execx.Cmd{Path: path, Args: args, Env: env, Timeout: phpAptTime, MaxOutput: 512 << 10})
	if path == AptGetPath {
		fmt.Fprintf(out, "$ apt-get %s\n%s\n", strings.Join(args[4:], " "), lastBytes(r.Stdout, 1500))
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", filepath.Base(path), err, lastBytes(r.Stderr, 1500))
	}
	return string(r.Stdout), nil
}

// phpCandidates are the packages of a version the package sources offer.
func (w *Web) phpCandidates(ctx context.Context, version string) ([]string, error) {
	names := make([]string, 0, len(phpPackages))
	for _, p := range phpPackages {
		names = append(names, "php"+version+"-"+p)
	}
	// madison lists only what can be installed, and fails for none of the names it does not know.
	out, err := w.apt(ctx, nil, AptCachePath, append([]string{"madison"}, names...)...)
	if err != nil {
		return nil, err
	}
	return parseMadison(out, names), nil
}

func parseMadison(out string, names []string) []string {
	var have []string
	for _, l := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(l, "|")
		if name = strings.TrimSpace(name); slices.Contains(names, name) && !slices.Contains(have, name) {
			have = append(have, name)
		}
	}
	if !slices.Contains(have, names[0]) || !slices.Contains(have, names[1]) {
		return nil
	}
	return have
}

// addPHPSource writes the source and its key; undo takes them away again when they were not there.
func (w *Web) addPHPSource(ctx context.Context) (undo func(), err error) {
	codename, err := w.codename()
	if err != nil {
		return nil, err
	}
	key, err := w.fetchPHPKey(ctx)
	if err != nil {
		return nil, err
	}
	src, ring := w.aptPath(phpSourceFile), w.aptPath(phpKeyringFile)
	_, statErr := os.Stat(src)
	undo = func() {
		if errors.Is(statErr, fs.ErrNotExist) {
			_ = os.Remove(src)
			_ = os.Remove(ring)
		}
	}
	text := "# Written by XCP: PHP versions the distribution does not have (ADR-0248).\nTypes: deb\nURIs: " + phpSourceURL +
		"\nSuites: " + codename + "\nComponents: main\nSigned-By: " + phpKeyringFile + "\n"
	for _, f := range []struct {
		path string
		data []byte
	}{{ring, key}, {src, []byte(text)}} {
		if _, err := writeFile(filepath.Dir(f.path), filepath.Base(f.path), string(f.data), 0o644, ""); err != nil {
			undo()
			return nil, err
		}
	}
	return undo, nil
}

// InstallPHP installs a PHP version with its extensions and returns what apt said. The command line's php stays the version it was.
func (w *Web) InstallPHP(ctx context.Context, version string) (string, error) {
	if !slices.Contains(installablePHP, version) {
		return "", invalid("PHP %q cannot be installed", version)
	}
	if _, err := w.codename(); err != nil {
		return "", err
	}
	w.aptMu.Lock()
	defer w.aptMu.Unlock()
	var out strings.Builder
	log := func() string { return lastBytes([]byte(out.String()), 4000) }
	if _, err := w.apt(ctx, &out, AptGetPath, "update", "-q"); err != nil {
		return log(), err
	}
	pkgs, err := w.phpCandidates(ctx, version)
	if err != nil {
		return log(), err
	}
	if len(pkgs) == 0 {
		undo, err := w.addPHPSource(ctx)
		if err != nil {
			return log(), err
		}
		if _, err = w.apt(ctx, &out, AptGetPath, "update", "-q"); err == nil {
			pkgs, err = w.phpCandidates(ctx, version)
		}
		if err == nil && len(pkgs) == 0 {
			err = invalid("the PHP package source has no PHP %s for this system", version)
		}
		if err != nil {
			undo() // a source that does not work would break every later apt-get update
			return log(), err
		}
	}
	link := w.aptPath("/etc/alternatives/php")
	before, _ := os.Readlink(link)
	if _, err := w.apt(ctx, &out, AptGetPath, append([]string{"install", "-y", "-q", "--no-install-recommends"}, pkgs...)...); err != nil {
		return log(), err
	}
	if after, _ := os.Readlink(link); before != "" && after != before {
		if _, err := w.apt(ctx, &out, UpdateAlternativesPath, "--set", "php", before); err != nil {
			return log(), err
		}
	}
	if !slices.Contains(w.PHPVersions(), version) {
		return log(), fmt.Errorf("the packages are installed, but PHP-FPM %s is not there", version)
	}
	return log(), w.closeDefaultPools(ctx)
}

// closeDefaultPools does so for every version: the packages of one can bring another.
func (w *Web) closeDefaultPools(ctx context.Context) error {
	for _, v := range w.PHPVersions() {
		wrote, err := writeOne(w.poolDir(v), DefaultPool, DefaultPoolConf(v), 0o644)
		if err != nil {
			return err
		}
		if wrote {
			if err := w.Services.Do(ctx, fpmUnit(v), ActionReloadOrRestart); err != nil {
				return err
			}
		}
	}
	return nil
}

// phpPools are the pools of a version other than the distribution's own.
func (w *Web) phpPools(version string) []string {
	files, _ := filepath.Glob(filepath.Join(w.poolDir(version), "*.conf"))
	var out []string
	for _, f := range files {
		if n := filepath.Base(f); n != "www.conf" && n != DefaultPool {
			out = append(out, strings.TrimSuffix(n, ".conf"))
		}
	}
	return out
}

// removedOthers are the packages a simulated removal takes besides those of the version and PHP's own empty packages (php-mysql, php-fpm...).
func removedOthers(sim, version string) []string {
	var out []string
	for _, l := range strings.Split(sim, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || f[0] != "Remv" && f[0] != "Purg" {
			continue
		}
		if n := f[1]; n != "php" && !strings.HasPrefix(n, "php-") && n != "php"+version && !strings.HasPrefix(n, "php"+version+"-") {
			out = append(out, n)
		}
	}
	return out
}

// RemovePHP removes a PHP version nothing uses: not the last one, no pool of an account, phpMyAdmin or webmail on it, and nothing else
// installed that needs it. Its settings in /etc stay.
func (w *Web) RemovePHP(ctx context.Context, version string) (string, error) {
	installed := w.PHPVersions()
	if !slices.Contains(installed, version) {
		return "", invalid("PHP %q is not installed", version)
	}
	if len(installed) == 1 {
		return "", invalid("PHP %s is the only one on this server", version)
	}
	if _, err := w.codename(); err != nil {
		return "", err
	}
	w.aptMu.Lock()
	defer w.aptMu.Unlock()
	if p := w.phpPools(version); len(p) > 0 {
		return "", invalid("PHP %s is in use by %s", version, strings.Join(p, ", "))
	}
	var out strings.Builder
	pkg := "php" + version + "-common" // everything of the version depends on it
	sim, err := w.apt(ctx, &out, AptGetPath, "remove", "-s", "-q", pkg)
	if err != nil {
		return "", err
	}
	if o := removedOthers(sim, version); len(o) > 0 {
		return "", invalid("other software on this server needs PHP %s: %s", version, strings.Join(o, ", "))
	}
	_, err = w.apt(ctx, &out, AptGetPath, "remove", "-y", "-q", pkg)
	return lastBytes([]byte(out.String()), 4000), err
}
