package agent

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// System backups (ADM-BAK-05): the panel's database and the server's
// configuration that XCP writes, kept like an account's backups under the
// reserved name "xcp" (no account can be called that), so downloads and
// off-server copies work the same.
const (
	SystemBackupUser = "xcp"
	// SystemSnapshot is where xcp-api leaves a consistent copy of its
	// database (VACUUM INTO) for the agent to pack.
	SystemSnapshot      = "/var/lib/xcp/backup-snapshot.db"
	systemBackupMaxFile = 1 << 30
	systemBackupKind    = "system"
)

// SystemBackupPaths are what a system backup holds besides the panel's
// database; globs are expanded, what does not exist is left out. Mail,
// sites and databases are the accounts' own backups.
var SystemBackupPaths = []string{
	"/etc/xcp",
	"/etc/apache2/xcp", "/etc/apache2/sites-available/xcp.conf",
	"/etc/dovecot/dovecot.conf", "/etc/dovecot/xcp",
	"/etc/postfix/main.cf", "/etc/postfix/master.cf", "/etc/postfix/xcp",
	"/etc/rspamd/local.d",
	"/etc/powerdns/pdns.d/xcp.conf", "/var/lib/powerdns/xcp.sqlite3", // zones and their DNSSEC keys
	"/etc/bind/xcp-zones.conf", "/etc/bind/named.conf.options", "/var/lib/bind/xcp", // the BIND driver's zones (ADR-0116)
	"/etc/mailman3/mailman.cfg", "/var/lib/mailman3/data/mailman.db", // mailing lists (ADR-0117)
	"/etc/pure-ftpd/xcp.conf",
	"/etc/mysql/mariadb.conf.d/90-xcp.cnf", "/etc/mysql/mariadb.conf.d/91-xcp-remote.cnf", "/etc/mysql/mariadb.conf.d/92-xcp-tuning.cnf",
	"/etc/php/*/fpm/pool.d/xcp-*.conf", "/etc/php/*/fpm/conf.d/99-xcp.ini",
	"/etc/ssh/sshd_config.d/00-xcp.conf",
	"/etc/systemd/resolved.conf.d/xcp.conf", "/etc/systemd/timesyncd.conf.d/xcp.conf",
	"/etc/systemd/journald.conf.d/xcp.conf", "/etc/logrotate.d/xcp-*",
	"/etc/apache2/xcp/global.conf", "/etc/apache2/xcp/include.conf", "/etc/apache2/xcp/status.conf",
	"/etc/apache2/xcp/front.conf", "/etc/apache2/ports.conf", "/etc/nginx/conf.d/xcp-front.conf", "/etc/xcp/web-front",
	"/etc/systemd/system/xcp-*",
	"/etc/logrotate.d/xcp-*",
	"/var/lib/xcp-roundcube/db", // webmail address books and settings
}

// backupOwner checks the name a backup is kept under: an account's, or
// the system's.
func backupOwner(name string) error {
	if name == SystemBackupUser || validate.Username(name) == nil {
		return nil
	}
	return invalid("%q is not an account name", name)
}

// SystemBackupResult describes a finished system backup.
type SystemBackupResult struct {
	File    string
	Size    int64
	SHA256  string
	Files   int
	Skipped []string // paths that could not be read
}

// CreateSystem packs the panel's database snapshot (removed afterwards)
// and the configuration into a root-only archive. Files are read as root
// without following links; links are kept as links.
func (b *Backups) CreateSystem(ctx context.Context, snapshot string, paths []string) (SystemBackupResult, error) {
	if snapshot == "" {
		snapshot = SystemSnapshot
	}
	if paths == nil {
		paths = SystemBackupPaths
	}
	defer os.Remove(snapshot)
	dir, err := b.accountDir(SystemBackupUser)
	if err != nil {
		return SystemBackupResult{}, err
	}
	defer dir.Close()
	now := b.now().UTC()
	name := SystemBackupUser + "-" + now.Format("20060102T150405Z") + ".tar.zst"
	part := name + backupPartSuffix
	f, err := dir.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return SystemBackupResult{}, err
	}
	res, err := b.writeSystem(ctx, f, snapshot, paths, now)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = dir.Remove(part)
		return SystemBackupResult{}, err
	}
	if err := dir.Rename(part, name); err != nil {
		_ = dir.Remove(part)
		return SystemBackupResult{}, err
	}
	res.File = name
	return res, nil
}

func (b *Backups) writeSystem(ctx context.Context, f *os.File, snapshot string, paths []string, now time.Time) (SystemBackupResult, error) {
	sum := sha256.New()
	counted := &countingWriter{w: io.MultiWriter(f, sum)}
	zw, err := zstd.NewWriter(counted, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		return SystemBackupResult{}, err
	}
	ht := &hashingTar{tw: tar.NewWriter(zw), sums: map[string]string{}}
	var res SystemBackupResult

	// The database first: without it the backup is worth little.
	sdir, sname := filepath.Split(snapshot)
	sroot, err := fsx.OpenRoot(sdir)
	if err != nil {
		return res, fmt.Errorf("the database snapshot: %w", err)
	}
	db, err := sroot.Open(sname)
	sroot.Close()
	if err != nil {
		return res, fmt.Errorf("the database snapshot: %w", err)
	}
	fi, err := db.Stat()
	if err != nil {
		db.Close()
		return res, err
	}
	err = ht.file("panel/xcp.db", 0o600, now, fi.Size(), db)
	db.Close()
	if err != nil {
		return res, err
	}
	res.Files++

	for _, pattern := range paths {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return res, err
		}
		slices.Sort(matches)
		for _, m := range matches {
			if err := b.packTree(ht, m, &res); err != nil {
				return res, err
			}
		}
	}
	manifest, err := json.MarshalIndent(struct {
		BackupManifest
		Kind string `json:"kind"`
	}{BackupManifest{Format: BackupFormat, Panel: b.Version, Username: SystemBackupUser, Created: now, Entries: ht.sums}, systemBackupKind}, "", "  ")
	if err != nil {
		return res, err
	}
	if err := ht.file("manifest.json", 0o600, now, int64(len(manifest)), strings.NewReader(string(manifest))); err != nil {
		return res, err
	}
	if err := ht.tw.Close(); err != nil {
		return res, err
	}
	if err := zw.Close(); err != nil {
		return res, err
	}
	if err := f.Sync(); err != nil {
		return res, err
	}
	res.Size, res.SHA256 = counted.n, hex.EncodeToString(sum.Sum(nil))
	return res, nil
}

// packTree adds a file or a folder and what is in it under config/<path>.
func (b *Backups) packTree(ht *hashingTar, top string, res *SystemBackupResult) error {
	skip := func(p string, err error) {
		if len(res.Skipped) < backupMaxSkipped {
			res.Skipped = append(res.Skipped, p+": "+err.Error())
		}
	}
	return filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			skip(p, err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == filepath.Join(b.Dir) || strings.HasPrefix(p, b.Dir+"/") {
			return fs.SkipDir // never the backups themselves
		}
		fi, err := os.Lstat(p)
		if err != nil {
			skip(p, err)
			return nil
		}
		name := "config/" + strings.TrimPrefix(filepath.ToSlash(p), "/")
		hdr := &tar.Header{Name: name, Mode: int64(fi.Mode().Perm()), ModTime: fi.ModTime(), Format: tar.FormatPAX}
		switch {
		case fi.IsDir():
			hdr.Name += "/"
			hdr.Typeflag = tar.TypeDir
			return ht.tw.WriteHeader(hdr)
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				skip(p, err)
				return nil
			}
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, target
			return ht.tw.WriteHeader(hdr)
		case !fi.Mode().IsRegular():
			return nil // sockets, devices
		case fi.Size() > systemBackupMaxFile:
			skip(p, errors.New("larger than 1 GB"))
			return nil
		}
		root, err := fsx.OpenRoot(filepath.Dir(p))
		if err != nil {
			skip(p, err)
			return nil
		}
		defer root.Close()
		f, err := root.Open(filepath.Base(p))
		if err != nil {
			skip(p, err)
			return nil
		}
		defer f.Close()
		if err := ht.file(name, hdr.Mode, fi.ModTime(), fi.Size(), f); err != nil {
			return err
		}
		res.Files++
		return nil
	})
}
