//go:build !linux

package agent

import "io/fs"

// ownerOf: only Linux reports owners; elsewhere every entry is chowned.
func ownerOf(fs.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
