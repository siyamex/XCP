package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/execx"
)

// Compiler access (ADM-SEC-09): when the admin restricts it, the compilers
// belong to the group xcp-compilers with mode 0750, recorded with
// dpkg-statoverride so that package upgrades keep it; accounts whose feature
// list has "compilers" are in that group.
const (
	CompilerGroup        = "xcp-compilers"
	GroupaddPath         = "/usr/sbin/groupadd"
	GpasswdPath          = "/usr/bin/gpasswd" //nolint:gosec // G101: a program path
	DpkgStatoverridePath = "/usr/bin/dpkg-statoverride"
)

// compilerGlobs are the compiler drivers, assembler and linkers under /usr/bin.
var compilerGlobs = []string{
	"gcc", "gcc-[0-9]*", "cc", "c++", "g++", "g++-[0-9]*", "c89-gcc", "c99-gcc",
	"x86_64-linux-gnu-gcc-[0-9]*", "x86_64-linux-gnu-g++-[0-9]*", "aarch64-linux-gnu-gcc-[0-9]*", "aarch64-linux-gnu-g++-[0-9]*",
	"as", "x86_64-linux-gnu-as", "aarch64-linux-gnu-as", "ld", "ld.bfd", "ld.gold",
	"x86_64-linux-gnu-ld*", "aarch64-linux-gnu-ld*", "clang", "clang-[0-9]*", "clang++*", "tcc", "rustc", "go",
}

func (a *Accounts) binDir() string {
	if a.BinDir != "" {
		return a.BinDir
	}
	return "/usr/bin"
}

func (a *Accounts) groupFile() string {
	if a.GroupFile != "" {
		return a.GroupFile
	}
	return "/etc/group"
}

// CompilerBinaries lists the real files of the compilers installed under
// the bin folder (symlinks resolved, each once).
func (a *Accounts) CompilerBinaries() []string {
	dir := a.binDir()
	seen := map[string]bool{}
	var out []string
	for _, g := range compilerGlobs {
		matches, _ := filepath.Glob(filepath.Join(dir, g))
		for _, m := range matches {
			target, err := filepath.EvalSymlinks(m)
			if err != nil || seen[target] {
				continue
			}
			if fi, err := os.Stat(target); err != nil || !fi.Mode().IsRegular() || filepath.Dir(target) != dir && !strings.HasPrefix(target, "/usr/") {
				continue
			}
			seen[target] = true
			out = append(out, target)
		}
	}
	slices.Sort(out)
	return out
}

// groupMembers reads a group's members from the group file.
func (a *Accounts) groupMembers(name string) (members []string, exists bool) {
	f, err := os.Open(a.groupFile())
	if err != nil {
		return nil, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), ":")
		if len(parts) == 4 && parts[0] == name {
			if parts[3] == "" {
				return nil, true
			}
			return strings.Split(parts[3], ","), true
		}
	}
	return nil, false
}

func (a *Accounts) ensureCompilerGroup(ctx context.Context) error {
	if _, ok := a.groupMembers(CompilerGroup); ok {
		return nil
	}
	if _, err := user.LookupGroup(CompilerGroup); err == nil {
		return nil
	}
	_, err := a.Run.Run(ctx, execx.Cmd{Path: GroupaddPath, Args: []string{"--system", "--", CompilerGroup}})
	return err
}

// SetCompilerAccess restricts the compilers to xcp-compilers, or gives
// them back to everyone. It returns the files it changed.
func (a *Accounts) SetCompilerAccess(ctx context.Context, restricted bool) ([]string, error) {
	bins := a.CompilerBinaries()
	if restricted {
		if err := a.ensureCompilerGroup(ctx); err != nil {
			return nil, fmt.Errorf("groupadd: %w", err)
		}
	}
	for _, b := range bins {
		// Whatever override was there goes first; --remove fails when there is none.
		_, _ = a.Run.Run(ctx, execx.Cmd{Path: DpkgStatoverridePath, Args: []string{"--remove", b}})
		if restricted {
			if _, err := a.Run.Run(ctx, execx.Cmd{Path: DpkgStatoverridePath, Args: []string{"--update", "--add", "root", CompilerGroup, "0750", b}}); err != nil {
				return nil, fmt.Errorf("dpkg-statoverride %s: %w", b, err)
			}
			continue
		}
		if err := os.Chown(b, 0, 0); err != nil {
			return nil, err
		}
		if err := os.Chmod(b, 0o755); err != nil { //nolint:gosec // G302: programs everyone runs
			return nil, err
		}
	}
	return bins, nil
}

// SetCompilerMember puts a user in xcp-compilers or takes them out.
func (a *Accounts) SetCompilerMember(ctx context.Context, username string, member bool) error {
	members, exists := a.groupMembers(CompilerGroup)
	in := slices.Contains(members, username)
	switch {
	case member == in:
		return nil
	case member:
		if !exists {
			if err := a.ensureCompilerGroup(ctx); err != nil {
				return err
			}
		}
		_, err := a.Run.Run(ctx, execx.Cmd{Path: UsermodPath, Args: []string{"--append", "--groups", CompilerGroup, "--", username}})
		return err
	default:
		_, err := a.Run.Run(ctx, execx.Cmd{Path: GpasswdPath, Args: []string{"--delete", username, CompilerGroup}})
		var ee *execx.ExitError
		if errors.As(err, &ee) {
			return nil // not a member after all
		}
		return err
	}
}
