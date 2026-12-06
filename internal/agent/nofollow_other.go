//go:build !linux

package agent

// syscallNoFollow refuses to open a symlink (Linux only; tests elsewhere).
const syscallNoFollow = 0

// syscallNonBlock opens a FIFO without waiting for a writer.
const syscallNonBlock = 0
