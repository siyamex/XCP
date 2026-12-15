package agent

import (
	"errors"
	"io/fs"
	"os"
)

// Write puts a backup file into an account's backup folder, part by part (ADR-0120: moving an account to another node). The parts are
// written to <file>.part; offset must be the size so far (0 starts again), last moves the part into place and abort removes it. A backup that
// is there is never replaced. It returns the part's size.
func (b *Backups) Write(username, file string, offset int64, data []byte, last, abort bool) (int64, error) {
	if backupOwner(username) != nil {
		return 0, invalid("%q is not an account name", username)
	}
	if err := CheckBackupFile(username, file); err != nil {
		return 0, err
	}
	if offset < 0 || int64(len(data)) > BackupMaxRead {
		return 0, invalid("offset and data: a part of at most %d bytes", BackupMaxRead)
	}
	dir, err := b.accountDir(username)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	part := file + backupPartSuffix
	if abort {
		if err := dir.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
		return 0, nil
	}
	if _, err := dir.Lstat(file); err == nil {
		return 0, invalid("%s is already on this server", file)
	}
	flags := os.O_WRONLY | os.O_CREATE
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	f, err := dir.OpenFile(part, flags, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if fi.Size() != offset {
		return 0, invalid("offset %d: the part is %d bytes", offset, fi.Size())
	}
	if _, err := f.WriteAt(data, offset); err != nil {
		return 0, err
	}
	size := offset + int64(len(data))
	if last {
		if err := f.Close(); err != nil {
			return 0, err
		}
		if err := dir.Rename(part, file); err != nil {
			return 0, err
		}
	}
	return size, nil
}
