//go:build !linux

// Command xcp-mailauth runs on Linux only (Dovecot's checkpassword program, ADR-0168).
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "xcp-mailauth runs on Linux only")
	os.Exit(2)
}
