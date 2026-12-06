//go:build linux

package agent

import "syscall"

// syscallNoFollow refuses to open a symlink.
const syscallNoFollow = syscall.O_NOFOLLOW

// syscallNonBlock opens a FIFO without waiting for a writer.
const syscallNonBlock = syscall.O_NONBLOCK
