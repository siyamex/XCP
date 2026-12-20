package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os/user"
	"path"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// Calendars and address books in account backups (ADR-0165). Radicale keeps a mailbox's collections in CalendarRoot/<address>/, outside the home,
// as Radicale's user; a backup carries them as calendars/<address>/..., so a restore, and the move of an account to another server (which is a backup
// and a restore), bring them back. Only regular files are read and written, never through a symlink, and only for the mailboxes the panel names.

const (
	calendarPrefix   = "calendars/"
	calendarMaxFile  = 64 << 20 // a larger file is left out of the backup
	calendarMaxTotal = 1 << 30  // a restore stops beyond this
)

// calendarAddress tells whether a is a mailbox address that is also a plain folder name.
func calendarAddress(a string) bool {
	e, err := validate.Email(a)
	return err == nil && e == a && path.Base(a) == a && !strings.HasPrefix(a, ".")
}

// backupCalendars adds the collections of the mailboxes to the archive. A server without Radicale, or a mailbox without calendars, adds nothing.
func (b *Backups) backupCalendars(ctx context.Context, ht *hashingTar, addrs []string) error {
	if b.CalendarDir == "" || len(addrs) == 0 {
		return nil
	}
	root, err := fsx.OpenRoot(b.CalendarDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	var walk func(rel string) error
	walk = func(rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		ents, err := root.ReadDir(rel)
		if err != nil {
			return err
		}
		for _, e := range ents {
			p := rel + "/" + e.Name()
			switch {
			case e.IsDir():
				if err := walk(p); err != nil {
					return err
				}
			case e.Type().IsRegular():
				fi, err := e.Info()
				if err != nil || fi.Size() > calendarMaxFile {
					continue
				}
				f, err := root.Open(p)
				if err != nil {
					continue // gone since the listing
				}
				err = ht.file(calendarPrefix+p, 0o640, fi.ModTime(), fi.Size(), io.LimitReader(f, fi.Size()))
				f.Close()
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, a := range addrs {
		if !calendarAddress(a) {
			continue
		}
		if fi, err := root.Lstat(a); err != nil || !fi.IsDir() {
			continue // no calendars yet, or not a folder
		}
		if err := walk(a); err != nil {
			return err
		}
	}
	return nil
}

// RestoreCalendars puts the collections of the named mailboxes back from a backup, each mailbox's folder replaced by the backup's (a mailbox the
// backup has no calendars of keeps its own). It reports how many files it wrote.
func (b *Backups) RestoreCalendars(ctx context.Context, username, file string, addrs []string) (int64, error) {
	if b.CalendarDir == "" || len(addrs) == 0 {
		return 0, nil
	}
	if _, _, _, err := b.account(username); err != nil {
		return 0, err
	}
	want := map[string]bool{}
	for _, a := range addrs {
		if calendarAddress(a) {
			want[a] = true
		}
	}
	root, err := fsx.OpenRoot(b.CalendarDir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil // Radicale is not installed here: nothing to put back
	}
	if err != nil {
		return 0, err
	}
	defer root.Close()
	uid, gid := -1, -1
	if u, err := user.Lookup(b.CalendarUser); err == nil {
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(u.Gid)
	}
	own := func(rel string) {
		if uid >= 0 {
			_ = root.Chown(rel, uid, gid)
		}
	}
	tr, closeArchive, err := b.archive(username, file)
	if err != nil {
		return 0, err
	}
	defer closeArchive()
	return restoreCalendars(ctx, tr, root, want, own)
}

// restoreCalendars writes the calendars/ entries of the mailboxes in want from tr into root, each mailbox's folder replaced, and gives every folder
// and file to Radicale's user through own.
func restoreCalendars(ctx context.Context, tr *tar.Reader, root *fsx.Root, want map[string]bool, own func(rel string)) (int64, error) {
	cleared := map[string]bool{}
	var n, total int64
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		rest, ok := strings.CutPrefix(hdr.Name, calendarPrefix)
		if !ok || hdr.Typeflag != '0' || hdr.Size > calendarMaxFile {
			continue
		}
		addr, _, _ := strings.Cut(rest, "/")
		inside, ok := safeRel(rest, addr+"/")
		if !want[addr] || !ok {
			continue
		}
		rel := addr + "/" + inside
		if total += hdr.Size; total > calendarMaxTotal {
			return n, invalid("the calendars in the backup are larger than %d bytes", calendarMaxTotal)
		}
		if !cleared[addr] { // the backup's collections replace this mailbox's
			cleared[addr] = true
			if fi, err := root.Lstat(addr); err == nil && fi.IsDir() {
				var removed int64
				if err := removeTree(ctx, root, addr, &removed); err != nil {
					return n, err
				}
			}
			if err := root.MkdirAll(addr, 0o750); err != nil {
				return n, err
			}
			own(addr)
		}
		dir := path.Dir(rel)
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return n, err
		}
		for d := dir; d != addr && d != "." && d != "/"; d = path.Dir(d) {
			own(d)
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return n, err
		}
		if err := root.WriteFileAtomic(rel, bytes.Clone(data), 0o640); err != nil {
			return n, err
		}
		own(rel)
		n++
	}
}
