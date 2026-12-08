package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// A system file editor for allow-listed configuration overrides (ADM-SRV-11,
// ADR-0090): the admin may add a drop-in file to a few services. Each target
// is one fixed file in the service's own drop-in folder, checked with the
// service's own checker before it is kept and put back if the check fails.

// DoveconfPath is Dovecot's configuration reader, used to check its files.
const DoveconfPath = "/usr/bin/doveconf"

// MaxOverride is the longest override.
const MaxOverride = 32 << 10

const overrideName = "99-xcp-custom"

// OverrideTarget is a file the admin may write.
type OverrideTarget struct {
	ID   string // sshd, dovecot or php-8.3
	Dir  string // the service's drop-in folder
	Name string
	Unit string // reloaded after a change
	Head string // the comment that starts the file
}

// Path is the file's path.
func (t OverrideTarget) Path() string { return path.Join(t.Dir, t.Name) }

// Overrides edits the allow-listed overrides.
type Overrides struct {
	Run      *execx.Runner // nil in tests
	Services ServiceManager
	// Root is put in front of every folder (tests); "" is the real file system.
	Root string
	// Versions lists the installed PHP versions; nil means every known one that is installed.
	Versions func() []string
	// Check replaces the service's checker (tests).
	Check func(ctx context.Context, t OverrideTarget) error

	mu sync.Mutex
}

// Targets are the files that can be written: SSH, Dovecot, and each installed PHP-FPM.
func (o *Overrides) Targets() []OverrideTarget {
	out := []OverrideTarget{
		{ID: "sshd", Dir: SSHDConfDir, Name: overrideName + ".conf", Unit: sshdService, Head: "# Managed by XCP: the admin's SSH overrides (ADM-SRV-11). Settings XCP manages itself win over these."},
		{ID: "dovecot", Dir: DovecotXCPDir, Name: overrideName + ".conf", Unit: "dovecot.service", Head: "# Managed by XCP: the admin's Dovecot overrides (ADM-SRV-11)."},
	}
	versions := knownPHPVersions()
	if o.Versions != nil {
		versions = o.Versions()
	}
	for _, v := range versions {
		if o.Versions == nil {
			if _, err := os.Stat(filepath.Join(o.Root, "/etc/php", v, "fpm", "conf.d")); err != nil {
				continue
			}
		}
		out = append(out, OverrideTarget{
			ID: "php-" + v, Dir: path.Join("/etc/php", v, "fpm", "conf.d"), Name: overrideName + ".ini", Unit: "php" + v + "-fpm.service",
			Head: "; Managed by XCP: the admin's PHP overrides for PHP " + v + " (ADM-SRV-11).",
		})
	}
	return out
}

func (o *Overrides) target(id string) (OverrideTarget, error) {
	for _, t := range o.Targets() {
		if t.ID == id {
			return t, nil
		}
	}
	return OverrideTarget{}, invalid("%q is not a file that can be edited here", id)
}

func (o *Overrides) dir(t OverrideTarget) string { return filepath.Join(o.Root, t.Dir) }

// OverrideInfo describes a target.
type OverrideInfo struct {
	ID        string
	Path      string
	Installed bool // the service's folder is there
	Size      int  // of what the admin wrote
}

// List returns the targets and whether each is installed and has an override.
func (o *Overrides) List() []OverrideInfo {
	var out []OverrideInfo
	for _, t := range o.Targets() {
		info := OverrideInfo{ID: t.ID, Path: t.Path()}
		if st, err := os.Stat(o.dir(t)); err == nil && st.IsDir() {
			info.Installed = true
		}
		if b, err := os.ReadFile(filepath.Join(o.dir(t), t.Name)); err == nil { //nolint:gosec // G304: a fixed path of the allow-list
			info.Size = len(strings.TrimSpace(stripHead(string(b), t.Head)))
		}
		out = append(out, info)
	}
	return out
}

func stripHead(s, head string) string { return strings.TrimPrefix(s, head+"\n") }

// Get returns what the admin wrote ("" if nothing).
func (o *Overrides) Get(id string) (string, error) {
	t, err := o.target(id)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(o.dir(t)); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s is not installed: %w", id, ErrNotInstalled)
	}
	b, err := os.ReadFile(filepath.Join(o.dir(t), t.Name)) //nolint:gosec // G304: a fixed path of the allow-list
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(stripHead(string(b), t.Head)), nil
}

// CheckOverride validates the text of an override.
func CheckOverride(s string) error {
	switch {
	case len(s) > MaxOverride:
		return invalid("at most %d KiB", MaxOverride>>10)
	case !utf8.ValidString(s):
		return invalid("not UTF-8 text")
	}
	for _, r := range s {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0x7f {
			return invalid("a control character")
		}
	}
	return nil
}

// Set writes an override ("" removes it), checks the service's configuration
// with its own checker and reloads it. If the check or the reload fails the
// old file comes back. It reports whether anything changed.
func (o *Overrides) Set(ctx context.Context, id, content string) (bool, error) {
	t, err := o.target(id)
	if err != nil {
		return false, err
	}
	if err := CheckOverride(content); err != nil {
		return false, err
	}
	content = strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := os.Stat(o.dir(t)); errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%s is not installed: %w", id, ErrNotInstalled)
	}
	root, err := fsx.OpenRoot(o.dir(t))
	if err != nil {
		return false, err
	}
	defer root.Close()
	old, oldErr := root.ReadFile(t.Name, MaxOverride+1024)
	existed := oldErr == nil
	if oldErr != nil && !errors.Is(oldErr, fs.ErrNotExist) {
		return false, oldErr
	}
	var want []byte
	if content != "" {
		want = []byte(t.Head + "\n" + content + "\n")
	}
	if (!existed && want == nil) || (existed && string(old) == string(want)) {
		return false, nil
	}
	put := func(b []byte, exists bool) error {
		if !exists {
			if err := root.Remove(t.Name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		return root.WriteFileAtomic(t.Name, b, 0o644)
	}
	if err := put(want, want != nil); err != nil {
		return false, err
	}
	restore := func() error { return put(old, existed) }
	if err := o.check(ctx, t); err != nil {
		if rerr := restore(); rerr != nil {
			return false, errors.Join(err, rerr)
		}
		return false, &ValidationFailedError{Output: err.Error()}
	}
	if o.Services != nil {
		if err := o.Services.Do(ctx, t.Unit, ActionReloadOrRestart); err != nil {
			if rerr := restore(); rerr != nil {
				return false, errors.Join(err, rerr)
			}
			_ = o.Services.Do(ctx, t.Unit, ActionReloadOrRestart)
			return false, &ValidationFailedError{Output: "the service did not take it, so the old file was put back: " + err.Error()}
		}
	}
	return true, nil
}

func (o *Overrides) check(ctx context.Context, t OverrideTarget) error {
	if o.Check != nil {
		return o.Check(ctx, t)
	}
	if o.Run == nil {
		return nil
	}
	cmd := execx.Cmd{Timeout: 20 * time.Second}
	switch {
	case t.ID == "sshd":
		if err := os.MkdirAll(sshdRunDir, 0o755); err != nil { //nolint:gosec // G301: sshd's own folder, as its unit makes it
			return err
		}
		cmd.Path, cmd.Args = SSHDPath, []string{"-t"}
	case t.ID == "dovecot":
		cmd.Path, cmd.Args = DoveconfPath, []string{"-n"}
	case strings.HasPrefix(t.ID, "php-"):
		cmd.Path, cmd.Args = "/usr/sbin/php-fpm"+strings.TrimPrefix(t.ID, "php-"), []string{"-t"}
	default:
		return invalid("no checker for %s", t.ID)
	}
	res, err := o.Run.Run(ctx, cmd)
	if err != nil {
		out := strings.TrimSpace(string(res.Stderr) + " " + string(res.Stdout))
		if out == "" {
			out = err.Error()
		}
		return errors.New(out)
	}
	// php-fpm -t exits 0 on a syntax error in an ini file and only prints it.
	if strings.HasPrefix(t.ID, "php-") {
		if msg := phpIniError(string(res.Stderr) + "\n" + string(res.Stdout)); msg != "" {
			return errors.New(msg)
		}
	}
	return nil
}

// phpIniError returns the first "PHP: ..." error line of php-fpm -t's output.
func phpIniError(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "PHP:") {
			return l
		}
	}
	return ""
}
