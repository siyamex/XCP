package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
)

// SecState is what the security advisor reads from the server itself
// (ADM-SEC-06, ADR-0068): not what the panel stored, but what runs.
type SecState struct {
	SSHKnown         bool   // sshd -T answered
	SSHRootLogin     string // yes, prohibit-password, forced-commands-only, no
	SSHPasswordAuth  bool
	RootHasKeys      bool     // root has an authorized key
	CompilersOpen    []string // compilers any user may run
	CompilersChecked int
	PostfixKnown     bool // postconf answered
	MyNetworks       string
	RelayRestrict    string
}

const postconfPath = "/usr/sbin/postconf"

// ParseSSHDT reads the values of `sshd -T`.
func ParseSSHDT(out string) (rootLogin string, passwordAuth, ok bool) {
	found := 0
	for line := range strings.SplitSeq(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch strings.ToLower(k) {
		case "permitrootlogin":
			rootLogin = strings.ToLower(strings.TrimSpace(v))
			if rootLogin == "without-password" { // the old name of prohibit-password
				rootLogin = rootLoginKeys
			}
			found++
		case "passwordauthentication":
			passwordAuth = strings.TrimSpace(v) == "yes"
			found++
		}
	}
	return rootLogin, passwordAuth, found == 2
}

// SecurityState reads the SSH server's effective rules, the compilers'
// permissions and Postfix's relay rules. A part that cannot be read is
// marked unknown, never guessed.
func (h *HostConfig) SecurityState(ctx context.Context, compilers []string) (SecState, error) {
	var st SecState
	if h.Run != nil {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if res, err := h.Run.Run(ctx, execx.Cmd{Path: SSHDPath, Args: []string{"-T"}, Timeout: 10 * time.Second}); err == nil {
			st.SSHRootLogin, st.SSHPasswordAuth, st.SSHKnown = ParseSSHDT(string(res.Stdout))
		}
		if res, err := h.Run.Run(ctx, execx.Cmd{Path: postconfPath, Args: []string{"-h", "mynetworks", "smtpd_relay_restrictions"}, Timeout: 10 * time.Second}); err == nil {
			lines := strings.Split(strings.TrimRight(string(res.Stdout), "\n"), "\n")
			if len(lines) >= 2 {
				st.MyNetworks, st.RelayRestrict, st.PostfixKnown = strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), true
			}
		}
	}
	if fi, err := os.Stat(h.sshRoot()); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		st.RootHasKeys = true
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return st, err
	}
	for _, c := range compilers {
		fi, err := os.Stat(c)
		if err != nil {
			continue
		}
		st.CompilersChecked++
		if fi.Mode().Perm()&0o001 != 0 {
			st.CompilersOpen = append(st.CompilersOpen, c)
		}
	}
	return st, nil
}
