package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// Incremental backups (ADM-BAK-03, ADR-0098): an incremental archive holds the
// files of the home that changed since its parent, a list of every path the
// home had (so what was deleted is known), and the databases in full. Whenever
// one is opened (browsed, restored, downloaded) the chain it hangs on is put
// together into a complete archive of the ordinary kind, kept in .full/.

const (
	backupIncrName   = "incremental.json"
	backupListName   = "homelist.txt"
	backupFullDir    = ".full"
	backupFullKeep   = 2
	backupChainMax   = 60
	backupListMaxLen = 1 << 30 // the list of paths is at most this big
)

// BackupIncremental is what an incremental archive says about itself.
type BackupIncremental struct {
	Parent string    `json:"parent"` // the archive it adds to
	Since  time.Time `json:"since"`  // files changed after this are in it
}

// homeList writes every path of the home (NUL separated, as "./a/b") to w.
func (b *Backups) homeList(ctx context.Context, req BackupRequest, uid, gid int, home string, w io.Writer) error {
	res, err := b.Run.Run(ctx, execx.Cmd{
		Path: SystemdRunPath, Timeout: backupMaxRuntime, Stdout: w, MaxOutput: 64 << 10,
		Args: []string{
			"--wait", "--pipe", "--quiet", "--collect", "--service-type=exec",
			"--unit=xcp-backup-list-" + req.Username + ".service", "--slice=" + SliceName(req.Username),
			"--uid=" + strconv.Itoa(uid), "--gid=" + strconv.Itoa(gid), "--working-directory=" + home,
			"--property=RuntimeMaxSec=" + strconv.Itoa(int(backupMaxRuntime.Seconds())),
			"--", "/usr/bin/find", ".", "-xdev", "-print0",
		},
	})
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}

// readIncremental reads a backup's incremental.json, nil for a complete archive.
// It is the second entry of an incremental archive, so only the start is read.
func readIncremental(r io.Reader) (*BackupIncremental, error) {
	zr, err := zstd.NewReader(r, zstd.WithDecoderMaxMemory(256<<20))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for range 3 {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Name == backupIncrName {
			data, err := io.ReadAll(io.LimitReader(tr, 64<<10))
			if err != nil {
				return nil, err
			}
			var inc BackupIncremental
			if err := json.Unmarshal(data, &inc); err != nil {
				return nil, err
			}
			if CheckBackupFile(strings.SplitN(inc.Parent, "-", 2)[0], inc.Parent) != nil {
				return nil, invalid("the parent of an incremental backup is not a backup")
			}
			return &inc, nil
		}
		if strings.HasPrefix(h.Name, "homedir") {
			return nil, nil
		}
	}
	return nil, nil
}

// chainOf returns the archives a backup hangs on, the backup first and the
// complete one last.
func chainOf(dir *fsx.Root, username, file string) ([]string, error) {
	chain := []string{file}
	for len(chain) <= backupChainMax {
		f, err := dir.Open(chain[len(chain)-1])
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && len(chain) > 1 {
				return nil, invalid("the backup %s needs %s, which is gone", chain[len(chain)-2], chain[len(chain)-1])
			}
			return nil, err
		}
		inc, err := readIncremental(f)
		f.Close()
		if err != nil {
			return nil, invalid("the backup %s is damaged: %v", chain[len(chain)-1], err)
		}
		if inc == nil {
			return chain, nil
		}
		// The names carry the account's; after a rename the parent is the same file under the new name (ADR-0099).
		inc.Parent = renamedParent(username, inc.Parent)
		if err := CheckBackupFile(username, inc.Parent); err != nil {
			return nil, err
		}
		if slicesContains(chain, inc.Parent) {
			return nil, invalid("the backups %s form a loop", inc.Parent)
		}
		chain = append(chain, inc.Parent)
	}
	return nil, invalid("a chain of more than %d backups", backupChainMax)
}

func slicesContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// openArchive opens a backup file for reading as a complete archive: the file
// itself, or for an incremental one the archive put together from its chain.
func (b *Backups) openArchive(dir *fsx.Root, username, file string) (*os.File, error) {
	f, err := dir.Open(file)
	if err != nil {
		return nil, err
	}
	inc, err := readIncremental(f)
	if errors.Is(err, ErrInvalidRequest) {
		f.Close()
		return nil, err
	}
	if err != nil || inc == nil {
		// Not an incremental archive (or not readable as one: the restore's own check says what is wrong with it).
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	}
	f.Close()
	full := path.Join(backupFullDir, file)
	if g, err := dir.Open(full); err == nil {
		return g, nil
	}
	if err := b.materialize(dir, username, file); err != nil {
		return nil, err
	}
	return dir.Open(full)
}

// listOf reads the NUL separated paths of homelist.txt into a set.
func listOf(r io.Reader) (map[string]bool, error) {
	set := map[string]bool{}
	br := bufio.NewReaderSize(io.LimitReader(r, backupListMaxLen), 1<<20)
	for {
		p, err := br.ReadString(0)
		if p = strings.TrimSuffix(p, "\x00"); p != "" {
			set[cleanHomePath(p)] = true
		}
		if errors.Is(err, io.EOF) {
			return set, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// cleanHomePath turns "./a/b" into "homedir/a/b" ("homedir" for the home itself).
func cleanHomePath(p string) string {
	rel := strings.TrimPrefix(path.Clean("/"+p), "/")
	if rel == "" {
		return "homedir"
	}
	return "homedir/" + rel
}

// materialize puts the chain of an incremental backup together into a complete
// archive in .full/. The newest archive is written whole; each older one gives
// the files of the final list that no newer one had. Nothing leaves homedir/.
func (b *Backups) materialize(dir *fsx.Root, username, file string) error {
	chain, err := chainOf(dir, username, file)
	if err != nil {
		return err
	}
	if err := dir.Mkdir(backupFullDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	out := path.Join(backupFullDir, file)
	part := out + backupPartSuffix
	of, err := dir.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = b.compose(dir, chain, of)
	if cerr := of.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = dir.Remove(part)
		return err
	}
	if err := dir.Rename(part, out); err != nil {
		_ = dir.Remove(part)
		return err
	}
	b.evictFull(dir, out)
	return nil
}

// evictFull keeps the newest few put-together archives (keep is never removed).
func (b *Backups) evictFull(dir *fsx.Root, keep string) {
	entries, err := dir.ReadDir(backupFullDir)
	if err != nil {
		return
	}
	type item struct {
		name string
		at   time.Time
	}
	var items []item
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), backupPartSuffix) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			items = append(items, item{e.Name(), fi.ModTime()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at.After(items[j].at) })
	for i, it := range items {
		if i >= backupFullKeep && path.Join(backupFullDir, it.name) != keep {
			_ = dir.Remove(path.Join(backupFullDir, it.name))
		}
	}
}

func (b *Backups) compose(dir *fsx.Root, chain []string, w io.Writer) error {
	zw, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		return err
	}
	ht := &hashingTar{tw: tar.NewWriter(zw), sums: map[string]string{}}
	written := map[string]bool{}
	var wanted map[string]bool
	var manifest *BackupManifest
	for i, name := range chain {
		f, err := dir.Open(name)
		if err != nil {
			return err
		}
		err = func() error {
			defer f.Close()
			zr, err := zstd.NewReader(f, zstd.WithDecoderMaxMemory(256<<20))
			if err != nil {
				return err
			}
			defer zr.Close()
			tr := tar.NewReader(zr)
			for entries := 0; ; entries++ {
				if entries > RestoreMaxEntries {
					return invalid("the backup has too many entries")
				}
				h, err := tr.Next()
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return invalid("the backup %s is damaged: %v", name, err)
				}
				switch {
				case h.Name == backupListName:
					if i == 0 {
						if wanted, err = listOf(tr); err != nil {
							return err
						}
					}
				case h.Name == backupIncrName:
				case h.Name == "manifest.json":
					if i == 0 {
						data, err := io.ReadAll(io.LimitReader(tr, 1<<20+1))
						if err != nil || len(data) > 1<<20 {
							return invalid("the manifest is damaged or too big")
						}
						manifest = &BackupManifest{}
						if err := json.Unmarshal(data, manifest); err != nil {
							return invalid("the manifest is damaged: %v", err)
						}
					}
				case h.Name == "homedir" || strings.HasPrefix(h.Name, "homedir/"):
					key := strings.TrimSuffix(h.Name, "/")
					if written[key] || (i > 0 && !wanted[key]) {
						continue
					}
					written[key] = true
					if err := copyHashed(ht, h, tr); err != nil {
						return err
					}
				case i == 0:
					// account.json and the dumps are the newest backup's own.
					if err := copyHashed(ht, h, tr); err != nil {
						return err
					}
				}
			}
		}()
		if err != nil {
			return err
		}
	}
	if manifest == nil {
		return invalid("the backup has no manifest")
	}
	manifest.Entries = ht.sums
	m, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := ht.file("manifest.json", 0o600, manifest.Created, int64(len(m)), bytes.NewReader(m)); err != nil {
		return err
	}
	if err := ht.tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// copyEntry copies one entry, with the SHA-256 of a file's content.
func copyHashed(ht *hashingTar, h *tar.Header, r io.Reader) error {
	hdr := *h
	hdr.Format = tar.FormatPAX
	if err := ht.tw.WriteHeader(&hdr); err != nil {
		return err
	}
	if h.Typeflag != tar.TypeReg {
		return nil
	}
	sum := sha256.New()
	if _, err := io.Copy(ht.tw, io.TeeReader(r, sum)); err != nil {
		return err
	}
	ht.sums[h.Name] = hex.EncodeToString(sum.Sum(nil))
	return nil
}

// incrementalTarArgs are the extra arguments of tar for an incremental backup:
// the files changed (in content or in name or mode) after Since, and hard links
// stored as the files they are, so that no entry points at one the archive lacks.
func incrementalTarArgs(req BackupRequest) []string {
	if req.Since.IsZero() {
		return nil
	}
	return []string{"--newer=@" + strconv.FormatInt(req.Since.Unix(), 10), "--hard-dereference"}
}

// renamedParent gives a parent's name the account's current name.
func renamedParent(username, parent string) string {
	if m := backupFileRe.FindStringSubmatch(parent); m != nil {
		return username + strings.TrimPrefix(parent, m[1])
	}
	return parent
}
