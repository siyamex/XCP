package agent

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// Repair of the permissions of an account's mail (ADM-MAIL-10, ADR-0086).

// MailRepair counts what a repair looked at and changed.
type MailRepair struct {
	Checked, Fixed, Skipped int64
}

// Modes Dovecot creates mail with (the account's umask is 077).
const (
	mailDirMode  fs.FileMode = 0o700
	mailFileMode fs.FileMode = 0o600
	maxRepair                = 5_000_000 // entries; a bigger tree is not walked to the end
)

// RepairPermissions walks an account's mail folder and gives every folder and
// file the account as owner and group, and 0700 and 0600 as modes. It never
// follows a link (the walk is inside the folder, by file descriptors), leaves
// links and special files alone, and stops at maxRepair entries.
func (m *Mail) RepairPermissions(ctx context.Context, username string, uid int) (MailRepair, error) {
	var res MailRepair
	if err := validate.Username(username); err != nil {
		return res, invalid("%q is not an account name", username)
	}
	if uid <= 0 {
		return res, invalid("the account has no user ID")
	}
	if err := m.installed(); err != nil {
		return res, err
	}
	home := filepath.Join(m.HomesRoot, username)
	if _, err := os.Lstat(filepath.Join(home, "mail")); os.IsNotExist(err) {
		return res, nil // no mailbox has received anything yet
	}
	// The account's home is the root: "mail" is looked at inside it by
	// descriptor, so the account cannot swap it for a link while it is walked.
	root, err := fsx.OpenRoot(home)
	if err != nil {
		return res, err
	}
	defer root.Close()
	info, err := root.Lstat("mail")
	if err != nil {
		return res, err
	}
	if !info.IsDir() {
		res.Skipped++ // a link or a file where the folder should be
		return res, nil
	}
	w := walker{ctx: ctx, root: root, uid: uid, res: &res}
	if err := w.fix("mail", mailDirMode); err != nil {
		return res, err
	}
	return res, w.dir("mail")
}

type walker struct {
	ctx  context.Context
	root *fsx.Root
	uid  int
	res  *MailRepair
}

// fix makes one entry the account's with the wanted mode.
func (w *walker) fix(rel string, want fs.FileMode) error {
	info, err := w.root.Lstat(rel)
	if err != nil {
		return err
	}
	w.res.Checked++
	changed := false
	if u, g, ok := ownerOf(info); !ok || u != w.uid || g != w.uid {
		if err := w.root.Chown(rel, w.uid, w.uid); err != nil {
			return err
		}
		changed = true
	}
	if info.Mode().Perm() != want {
		if err := w.root.Chmod(rel, want); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		w.res.Fixed++
	}
	return nil
}

func (w *walker) dir(rel string) error {
	entries, err := w.root.ReadDir(rel)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if w.res.Checked+w.res.Skipped >= maxRepair {
			return nil
		}
		child := path.Join(rel, e.Name())
		info, err := w.root.Lstat(child)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0, !info.IsDir() && !info.Mode().IsRegular():
			w.res.Skipped++
		case info.IsDir():
			if err := w.fix(child, mailDirMode); err != nil {
				return err
			}
			if err := w.dir(child); err != nil {
				return err
			}
		default:
			if err := w.fix(child, mailFileMode); err != nil {
				return err
			}
		}
	}
	return nil
}
