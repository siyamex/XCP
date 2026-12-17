package agentrpc

import (
	"io/fs"
	"syscall"
)

// sameOwner reports whether two opened files belong to the same user (ADR-0158: a message must be its maildir owner's own file).
func sameOwner(a, b fs.FileInfo) bool {
	sa, ok1 := a.Sys().(*syscall.Stat_t)
	sb, ok2 := b.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && sa.Uid == sb.Uid
}
