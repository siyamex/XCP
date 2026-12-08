package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// Renaming an account's Linux user (ADM-ACC-07, ADR-0099).

// GroupmodPath renames a group.
const GroupmodPath = "/usr/sbin/groupmod"

// Rename gives an account's Linux user, its group and its home folder a new name.
// It stops the user's processes first. The user keeps its ID, so files, quotas and
// resource limits stay as they are. It returns false when the account already has the new
// name (a repeated call). What other services keep under the old name (websites,
// mail, cron, ...) is the panel's to remove and apply again.
func (a *Accounts) Rename(ctx context.Context, oldName, newName string) (bool, error) {
	for _, n := range []string{oldName, newName} {
		if err := validate.Username(n); err != nil {
			return false, invalid("username: %v", err)
		}
	}
	if oldName == newName {
		return false, invalid("the new name is the old one")
	}
	u, err := lookup(oldName)
	if err != nil {
		return false, err
	}
	n, err := lookup(newName)
	if err != nil {
		return false, err
	}
	switch {
	case u == nil && n != nil && n.Name == AccountMarker:
		return false, nil // done already
	case u == nil:
		return false, invalid("no account %s", oldName)
	case u.Name != AccountMarker:
		return false, ErrNotOurUser
	case n != nil:
		return false, invalid("%s is already a Linux user", newName)
	}
	if _, err := user.LookupGroup(newName); err == nil {
		return false, invalid("%s is already a group", newName)
	}
	oldHome, newHome := filepath.Join(a.HomesRoot, oldName), filepath.Join(a.HomesRoot, newName)
	if _, err := os.Lstat(newHome); err == nil {
		return false, invalid("%s exists already", newHome)
	}
	if fi, err := os.Lstat(oldHome); err != nil || !fi.IsDir() {
		return false, invalid("the home folder of %s is not there", oldName)
	}
	a.stopUserHelper(ctx, oldName)
	if err := a.killAll(ctx, oldName); err != nil {
		return false, err
	}
	if _, err := a.Run.Run(ctx, execx.Cmd{Path: UsermodPath, Args: []string{"--login", newName, "--home", newHome, "--move-home", "--", oldName}}); err != nil {
		return false, err
	}
	if _, err := a.Run.Run(ctx, execx.Cmd{Path: GroupmodPath, Args: []string{"--new-name", newName, "--", oldName}}); err != nil {
		return true, err
	}
	// The old slice is named after the user; the new one is made when the account is applied.
	if root, err := fsx.OpenRoot(a.UnitDir); err == nil {
		if err := root.Remove(SliceName(oldName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			root.Close()
			return true, err
		}
		root.Close()
	}
	if q := a.quarantineDir(); q != "" {
		if err := os.Rename(filepath.Join(q, oldName), filepath.Join(q, newName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true, err
		}
	}
	if a.Services != nil {
		return true, a.Services.Do(ctx, "", ActionDaemonReload)
	}
	return true, nil
}

// RenameFiles moves some of an account's backups to the folder of its new name and
// renames them to match (the names carry the account's). The put-together copies of
// incremental backups are dropped; they are made again when needed. It returns how many
// files were moved; one that is not there is skipped.
func (b *Backups) RenameFiles(oldName, newName string, files []string) (int, error) {
	for _, n := range []string{oldName, newName} {
		if validate.Username(n) != nil {
			return 0, invalid("%q is not an account name", n)
		}
	}
	if oldName == newName {
		return 0, invalid("the new name is the old one")
	}
	if len(files) > 100000 {
		return 0, invalid("too many files")
	}
	moved := 0
	var dst *fsx.Root
	defer func() {
		if dst != nil {
			dst.Close()
		}
	}()
	for _, f := range files {
		if err := CheckBackupFile(oldName, f); err != nil {
			return moved, err
		}
		from := filepath.Join(b.Dir, oldName, f)
		if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if dst == nil {
			var err error
			if dst, err = b.accountDir(newName); err != nil {
				return moved, err
			}
		}
		to := newName + strings.TrimPrefix(f, oldName)
		if err := os.Rename(from, filepath.Join(b.Dir, newName, to)); err != nil { //nolint:gosec // G304: both names were checked; the folders are root's
			return moved, err
		}
		moved++
	}
	_ = os.RemoveAll(filepath.Join(b.Dir, oldName, backupFullDir))
	_ = os.RemoveAll(filepath.Join(b.Dir, newName, backupFullDir))
	return moved, nil
}
