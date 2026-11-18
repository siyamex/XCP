package term

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// LoginShell starts the login shell /etc/passwd gives the current user (the
// account's user: xcp-userd runs as it), in the home folder, as a login
// shell. It is read again for every terminal, so a package's change from a
// full to a jailed shell applies to the next one. Accounts whose shell is
// nologin or false get ErrNoShell.
func LoginShell(home string) Spawner {
	return func(cols, rows int) (Process, error) {
		u, shell, err := passwdEntry(os.Getuid())
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(shell) || strings.HasSuffix(shell, "/nologin") || strings.HasSuffix(shell, "/false") {
			return nil, ErrNoShell
		}
		if _, err := os.Stat(shell); err != nil {
			return nil, fmt.Errorf("%w (%s is missing)", ErrNoShell, shell)
		}
		cmd := &exec.Cmd{
			Path: shell,
			Args: []string{"-" + filepath.Base(shell)}, // a login shell, as login(1) starts it
			Dir:  home,
			Env: []string{
				"HOME=" + home, "USER=" + u, "LOGNAME=" + u, "SHELL=" + shell,
				"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color", "LANG=C.UTF-8",
			},
		}
		f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}) //nolint:gosec // G115: cols and rows are bounded by MaxCols and MaxRows
		if err != nil {
			return nil, err
		}
		return &ptyProcess{cmd: cmd, f: f}, nil
	}
}

// passwdEntry returns the name and login shell of a uid from /etc/passwd.
func passwdEntry(uid int) (name, shell string, err error) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(sc.Text(), ":")
		if len(p) == 7 && p[2] == strconv.Itoa(uid) {
			return p[0], p[6], nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", "", err
	}
	return "", "", errors.New("the user is not in /etc/passwd")
}

type ptyProcess struct {
	cmd  *exec.Cmd
	f    *os.File
	once sync.Once
}

func (p *ptyProcess) Read(b []byte) (int, error)  { return p.f.Read(b) }
func (p *ptyProcess) Write(b []byte) (int, error) { return p.f.Write(b) }

func (p *ptyProcess) Resize(cols, rows int) error {
	return pty.Setsize(p.f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}) //nolint:gosec // G115: checked by ParseResize
}

func (p *ptyProcess) Wait() int {
	_ = p.cmd.Wait()
	return p.cmd.ProcessState.ExitCode()
}

// Hangup sends SIGHUP to every process of the shell's session (its jobs
// too: bash does not always pass the hangup on when the terminal goes at
// the same time) and closes the terminal; what is left of the session after
// two seconds is killed. Programs that left the session (setsid, daemons)
// stop with the helper.
func (p *ptyProcess) Hangup() {
	p.once.Do(func() {
		sid := p.cmd.Process.Pid // the shell leads its own session (Setsid)
		signalSession(sid, syscall.SIGHUP)
		_ = p.f.Close()
		time.AfterFunc(2*time.Second, func() { signalSession(sid, syscall.SIGKILL) })
	})
}

// signalSession signals the processes of a session that the helper can
// see (its own user's).
func signalSession(sid int, sig syscall.Signal) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 {
			continue
		}
		if s, ok := sessionOf(pid); ok && s == sid {
			_ = syscall.Kill(pid, sig)
		}
	}
}

// sessionOf reads a process's session from /proc/<pid>/stat: the sixth
// field, counted after the command's closing parenthesis.
func sessionOf(pid int) (int, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 4 {
		return 0, false
	}
	sid, err := strconv.Atoi(f[3])
	return sid, err == nil
}
