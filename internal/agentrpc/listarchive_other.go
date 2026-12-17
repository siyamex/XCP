//go:build !linux

package agentrpc

import "io/fs"

// sameOwner has no owners to compare off Linux, where the agent only runs in development.
func sameOwner(_, _ fs.FileInfo) bool { return true }
