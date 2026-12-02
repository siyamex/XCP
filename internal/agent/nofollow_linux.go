//go:build linux

package agent

import "syscall"

// syscallNoFollow refuses to open a symlink.
const syscallNoFollow = syscall.O_NOFOLLOW
