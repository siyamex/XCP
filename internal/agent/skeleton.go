package agent

import (
	"fmt"
	"io/fs"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/skel"
)

// unpackSkeleton writes a skeleton's folders and files into a new home
// (ADM-ACC-15). It runs while root still owns the home, through fsx (no
// symlinks), so the user cannot interfere. Folders that exist keep their
// mode and group (public_html stays readable by the web server); a file
// replaces what is there (the placeholder index page).
func unpackSkeleton(root *fsx.Root, packed []byte, uid, gid int) error {
	es, err := skel.Read(packed)
	if err != nil {
		return err
	}
	for i := range es {
		e := &es[i]
		fi, err := root.Lstat(e.Path)
		exists := err == nil
		if e.Dir {
			if exists {
				if !fi.IsDir() {
					return fmt.Errorf("%s exists and is not a folder", e.Path)
				}
				continue
			}
			if err := root.Mkdir(e.Path, 0o755); err != nil {
				return err
			}
			if err := root.Chmod(e.Path, 0o755); err != nil {
				return err
			}
			if err := root.Chown(e.Path, uid, gid); err != nil {
				return err
			}
			continue
		}
		if exists {
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("%s exists and is not a file", e.Path)
			}
			if err := root.Remove(e.Path); err != nil {
				return err
			}
		}
		mode := fs.FileMode(0o644)
		if e.Exec {
			mode = 0o755
		}
		if err := root.WriteFileAtomic(e.Path, e.Data(), mode); err != nil {
			return err
		}
		if err := root.Chmod(e.Path, mode); err != nil {
			return err
		}
		if err := root.Chown(e.Path, uid, gid); err != nil {
			return err
		}
	}
	return nil
}
