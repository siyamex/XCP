package agent

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
)

// MaxBrowse is how many entries of one folder a listing returns.
const MaxBrowse = 2000

// BackupEntry is a file or folder in a backup's home folder.
type BackupEntry struct {
	Name     string
	Dir      bool
	Size     int64
	Modified time.Time
	Link     string // a symlink's target
}

// BackupListing is one folder of a backup (USR-FILE-08).
type BackupListing struct {
	Entries   []BackupEntry
	Truncated bool     // more than MaxBrowse entries
	Databases []string // the dumps in the backup
	Parts     []string // what a partial backup holds; none: everything
}

// List reads a backup and returns what is directly in one folder of its
// home ("" for the home itself), folders first, and the backup's databases.
// Folders known only from the paths of their files are listed too.
func (b *Backups) List(username, file, dir string) (BackupListing, error) {
	dir = strings.Trim(dir, "/")
	if dir != "" {
		if _, ok := safeRel("homedir/"+dir, "homedir/"); !ok {
			return BackupListing{}, invalid("%q is not a path inside the home folder", dir)
		}
	}
	tr, closeArchive, err := b.archive(username, file)
	if err != nil {
		return BackupListing{}, err
	}
	defer closeArchive()
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	found := map[string]*BackupEntry{}
	var out BackupListing
	for entries := 0; ; entries++ {
		if entries > RestoreMaxEntries {
			return out, invalid("the backup has too many entries")
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, invalid("the backup is damaged: %v", err)
		}
		switch {
		case strings.HasPrefix(hdr.Name, "mysql/") && strings.HasSuffix(hdr.Name, ".sql"):
			out.Databases = append(out.Databases, strings.TrimSuffix(strings.TrimPrefix(hdr.Name, "mysql/"), ".sql"))
			continue
		case hdr.Name == "manifest.json":
			var m BackupManifest
			if json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&m) == nil {
				out.Parts = m.Parts
			}
			continue
		}
		rel, ok := safeRel(hdr.Name, "homedir/")
		if !ok || !strings.HasPrefix(rel, prefix) {
			continue
		}
		rest := strings.TrimPrefix(rel, prefix)
		name, deeper, _ := strings.Cut(rest, "/")
		e := found[name]
		if e == nil {
			if len(found) >= MaxBrowse {
				out.Truncated = true
				continue
			}
			e = &BackupEntry{Name: name}
			found[name] = e
		}
		if deeper != "" || hdr.Typeflag == tar.TypeDir {
			e.Dir = true
		}
		if deeper == "" {
			e.Modified = hdr.ModTime.UTC()
			switch hdr.Typeflag {
			case tar.TypeReg:
				e.Size = hdr.Size
			case tar.TypeSymlink:
				e.Link = hdr.Linkname
			}
		}
	}
	for _, e := range found {
		out.Entries = append(out.Entries, *e)
	}
	slices.SortFunc(out.Entries, func(x, y BackupEntry) int {
		if x.Dir != y.Dir {
			if x.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Name, y.Name)
	})
	slices.Sort(out.Databases)
	return out, nil
}
