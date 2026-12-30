package agent

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// Copying a folder of one account's home into another's (ADM-ACC-17, ADR-0096),
// when a domain becomes an account of its own.

// TreeCopier copies folders between two accounts' homes.
type TreeCopier struct {
	HomesRoot string // /home
}

// TreeCopy is what a copy did.
type TreeCopy struct {
	Dirs, Files, Skipped, Bytes int64
}

// maxTreeEntries bounds one copy; a bigger tree stops with an error rather than running for ever.
const maxTreeEntries = 5_000_000

// checkTreePath refuses what is not an ordinary folder of a home: an empty or
// hidden path, and "mail" except one mailbox domain's folder.
func checkTreePath(rel string) (string, error) {
	c, err := fsx.CleanRel(rel)
	if err != nil || c == "." {
		return "", invalid("%q is not a folder below a home", rel)
	}
	parts := strings.Split(c, "/")
	if strings.HasPrefix(parts[0], ".") {
		return "", invalid("%q is a hidden folder", rel)
	}
	if parts[0] == "mail" && len(parts) != 2 {
		return "", invalid("only a domain's folder in mail/ may be copied")
	}
	return c, nil
}

// Copy copies the folder fromRel of one account's home to toRel of another's:
// folders and plain files, owned by the new account (toUID is also its group).
// It never follows a link (both homes are walked by file descriptors), skips links
// and special files, overwrites files of the same name in the target, and keeps
// what is already there. The original is left as it is.
func (t *TreeCopier) Copy(ctx context.Context, from, to string, toUID int, fromRel, toRel string) (TreeCopy, error) {
	return t.copy(ctx, from, to, toUID, fromRel, toRel, false, nil)
}

// Overwrite copies a folder over another one of the same home that has files (an app's copy back to the original, ADR-0251). The files
// named in skip, directly in the folder, are not copied; what only the target has stays.
func (t *TreeCopier) Overwrite(ctx context.Context, username string, uid int, fromRel, toRel string, skip []string) (TreeCopy, error) {
	return t.copy(ctx, username, username, uid, fromRel, toRel, true, skip)
}

func (t *TreeCopier) copy(ctx context.Context, from, to string, toUID int, fromRel, toRel string, overwrite bool, skip []string) (TreeCopy, error) {
	var res TreeCopy
	for _, u := range []string{from, to} {
		if err := validate.Username(u); err != nil {
			return res, invalid("%q is not an account name", u)
		}
	}
	if toUID <= 0 {
		return res, invalid("the new account has no user ID")
	}
	fr, err := checkTreePath(fromRel)
	if err != nil {
		return res, err
	}
	tr, err := checkTreePath(toRel)
	if err != nil {
		return res, err
	}
	same := from == to // an app's clone (ADR-0180): another folder of the same home, never one inside the other
	if same && (fr == tr || strings.HasPrefix(tr, fr+"/") || strings.HasPrefix(fr, tr+"/") || strings.HasPrefix(fr, "mail/") || strings.HasPrefix(tr, "mail/")) {
		return res, invalid("a folder is copied within its home only to a folder outside it")
	}
	if !same && (strings.HasPrefix(fr, "mail/") || strings.HasPrefix(tr, "mail/")) && fr != tr {
		return res, invalid("a mail folder is copied to the same place")
	}
	src, err := fsx.OpenRoot(filepath.Join(t.HomesRoot, from))
	if err != nil {
		return res, err
	}
	defer src.Close()
	dst, err := fsx.OpenRoot(filepath.Join(t.HomesRoot, to))
	if err != nil {
		return res, err
	}
	defer dst.Close()
	info, err := src.Lstat(fr)
	if os.IsNotExist(err) {
		return res, nil // nothing there to copy
	}
	if err != nil {
		return res, err
	}
	if !info.IsDir() {
		return res, invalid("%q is not a folder", fromRel)
	}
	c := &copier{ctx: ctx, src: src, dst: dst, uid: toUID, res: &res, skip: map[string]bool{}}
	for _, s := range skip {
		c.skip[path.Join(fr, s)] = true
	}
	_, err = dst.Lstat(tr)
	existed := err == nil // a folder the panel made (a document root, owned with the web server's group) keeps its owner and mode
	if err := c.ensure(tr); err != nil {
		return res, err
	}
	if existed {
		c.keep = tr
	}
	if same && !overwrite {
		ents, err := dst.ReadDir(tr)
		if err != nil {
			return res, err
		}
		if err := clearPlaceholder(dst, tr, ents); err != nil {
			return res, err
		}
	}
	if err := c.dir(fr, tr, info.Mode().Perm()); err != nil {
		return res, err
	}
	return res, nil
}

type copier struct {
	ctx      context.Context
	src, dst *fsx.Root
	uid      int
	res      *TreeCopy
	keep     string          // the target folder that was there already: its owner and mode stay
	skip     map[string]bool // files of the source that are not copied
}

// ensure makes the folders of rel in the target, each new one the new account's.
func (c *copier) ensure(rel string) error {
	cur := ""
	for _, seg := range strings.Split(rel, "/") {
		cur = path.Join(cur, seg)
		info, err := c.dst.Lstat(cur)
		switch {
		case err == nil && info.IsDir():
			continue
		case err == nil:
			return invalid("%q is not a folder in the new account", cur)
		case !os.IsNotExist(err):
			return err
		}
		mode := fs.FileMode(0o755)
		if cur == "mail" {
			mode = 0o700
		}
		if err := c.dst.Mkdir(cur, mode); err != nil {
			return err
		}
		if err := c.dst.Chown(cur, c.uid, c.uid); err != nil {
			return err
		}
	}
	return nil
}

func (c *copier) count() error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if c.res.Dirs+c.res.Files+c.res.Skipped > maxTreeEntries {
		return invalid("more than %d entries", maxTreeEntries)
	}
	return nil
}

func (c *copier) dir(from, to string, mode fs.FileMode) error {
	if err := c.count(); err != nil {
		return err
	}
	if err := c.ensure(to); err != nil {
		return err
	}
	if to != c.keep {
		if err := c.dst.Chown(to, c.uid, c.uid); err != nil {
			return err
		}
		if err := c.dst.Chmod(to, mode); err != nil {
			return err
		}
	}
	c.res.Dirs++
	entries, err := c.src.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		cf, ct := path.Join(from, e.Name()), path.Join(to, e.Name())
		info, err := c.src.Lstat(cf)
		if err != nil {
			return err
		}
		switch {
		case c.skip[cf], info.Mode()&fs.ModeSymlink != 0, !info.IsDir() && !info.Mode().IsRegular():
			c.res.Skipped++
		case info.IsDir():
			if err := c.dir(cf, ct, info.Mode().Perm()); err != nil {
				return err
			}
		default:
			if err := c.file(cf, ct, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *copier) file(from, to string, mode fs.FileMode) error {
	if err := c.count(); err != nil {
		return err
	}
	in, err := c.src.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := c.dst.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, &ctxReader{ctx: c.ctx, r: in})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := c.dst.Chown(to, c.uid, c.uid); err != nil {
		return err
	}
	if err := c.dst.Chmod(to, mode); err != nil {
		return err
	}
	c.res.Files++
	c.res.Bytes += n
	return nil
}

// ctxReader stops a copy when its context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Remove deletes a folder of an account's home with everything in it, once its
// content has been copied elsewhere. Links are removed as links, never followed. The
// same paths are refused as for Copy.
func (t *TreeCopier) Remove(ctx context.Context, username, rel string) (int64, error) {
	if err := validate.Username(username); err != nil {
		return 0, invalid("%q is not an account name", username)
	}
	c, err := checkTreePath(rel)
	if err != nil {
		return 0, err
	}
	root, err := fsx.OpenRoot(filepath.Join(t.HomesRoot, username))
	if err != nil {
		return 0, err
	}
	defer root.Close()
	info, err := root.Lstat(c)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, invalid("%q is not a folder", rel)
	}
	var n int64
	return n, removeTree(ctx, root, c, &n)
}

func removeTree(ctx context.Context, root *fsx.Root, rel string, n *int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if *n > maxTreeEntries {
		return invalid("more than %d entries", maxTreeEntries)
	}
	entries, err := root.ReadDir(rel)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := path.Join(rel, e.Name())
		info, err := root.Lstat(child)
		if err != nil {
			return err
		}
		if info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
			if err := removeTree(ctx, root, child, n); err != nil {
				return err
			}
			continue
		}
		if err := root.Remove(child); err != nil {
			return err
		}
		*n++
	}
	if err := root.Remove(rel); err != nil {
		return err
	}
	*n++
	return nil
}
