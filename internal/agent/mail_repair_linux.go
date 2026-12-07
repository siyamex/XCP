//go:build linux

package agent

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/unix"
)

// ownerOf reads the owner and group of an entry from its stat: fsx's own
// (golang.org/x/sys/unix) or the os package's (syscall).
func ownerOf(info fs.FileInfo) (uid, gid int, ok bool) {
	switch st := info.Sys().(type) {
	case *syscall.Stat_t:
		return int(st.Uid), int(st.Gid), true //nolint:gosec // G115: IDs fit
	case *unix.Stat_t:
		return int(st.Uid), int(st.Gid), true //nolint:gosec // G115: IDs fit
	}
	return 0, 0, false
}
