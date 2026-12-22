//go:build linux

// Command xcp-mailauth is Dovecot's checkpassword program where Dovecot cannot check Argon2id itself (RHEL 9, ADR-0168). Dovecot writes
// "login\0password\0..." on file descriptor 3; a good password runs the program Dovecot names (checkpassword-reply) with USER set; a wrong one exits 1,
// and a file that cannot be read exits 111 (a temporary failure).
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/mailauth"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: xcp-mailauth checkpassword-reply [args]")
		os.Exit(2)
	}
	in := os.NewFile(3, "dovecot")
	b, err := io.ReadAll(io.LimitReader(in, 512))
	if err != nil {
		os.Exit(111)
	}
	parts := bytes.SplitN(b, []byte{0}, 3)
	if len(parts) < 2 {
		os.Exit(1)
	}
	files := mailauth.Files{Passwd: agent.DovecotXCPDir + "/passwd", Tokens: agent.DovecotXCPDir + "/tokens"}
	login, ok, err := files.Check(string(parts[0]), string(parts[1]))
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, "xcp-mailauth:", err)
		os.Exit(111)
	case !ok:
		os.Exit(1)
	}
	env := append(os.Environ(), "USER="+login)
	if err := syscall.Exec(os.Args[1], os.Args[1:], env); err != nil { //nolint:gosec // G204: the reply program Dovecot itself names
		fmt.Fprintln(os.Stderr, "xcp-mailauth:", err)
		os.Exit(111)
	}
}
