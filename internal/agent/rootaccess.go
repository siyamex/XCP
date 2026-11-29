package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// Root's own access (ADM-SRV-07): its password and its SSH keys. The keys
// are root's authorized_keys as it is: XCP adds and removes single lines
// and keeps every other line (cloud-init's keys, options, comments).
const (
	ChpasswdPath    = "/usr/sbin/chpasswd" //nolint:gosec // G101: a program path, not a credential
	MaxRootKeys     = 50
	MinRootPassword = 12
	MaxRootPassword = 128
)

// RootKey is one key in root's authorized_keys.
type RootKey struct {
	Type        string
	Comment     string
	Fingerprint string
	Options     bool // the line has options (command=, from=, ...)
}

func (h *HostConfig) rootKeysFile() (dir, name string) {
	p := h.sshRoot()
	return filepath.Dir(p), filepath.Base(p)
}

func (h *HostConfig) readRootKeys() ([]string, error) {
	dir, name := h.rootKeysFile()
	root, err := fsx.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := root.ReadFile(name, 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n"), nil
}

func parseKeyLine(l string) (RootKey, bool) {
	t := strings.TrimSpace(l)
	if t == "" || strings.HasPrefix(t, "#") {
		return RootKey{}, false
	}
	pub, comment, opts, _, err := ssh.ParseAuthorizedKey([]byte(t))
	if err != nil {
		return RootKey{}, false
	}
	return RootKey{Type: pub.Type(), Comment: comment, Fingerprint: ssh.FingerprintSHA256(pub), Options: len(opts) > 0}, true
}

// RootKeys lists root's SSH keys.
func (h *HostConfig) RootKeys() ([]RootKey, error) {
	lines, err := h.readRootKeys()
	if err != nil {
		return nil, err
	}
	out := []RootKey{}
	for _, l := range lines {
		if k, ok := parseKeyLine(l); ok {
			out = append(out, k)
		}
	}
	return out, nil
}

func (h *HostConfig) writeRootKeys(lines []string) error {
	dir, name := h.rootKeysFile()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a folder, root only
		return err
	}
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}
	return root.WriteFileAtomic(name, []byte(content), 0o600)
}

// AddRootKey adds a public key to root's authorized_keys; a key that is
// there already changes nothing. It returns the key's fingerprint.
func (h *HostConfig) AddRootKey(line string) (string, bool, error) {
	key, fp, err := CleanSSHKey(line)
	if err != nil {
		return "", false, err
	}
	lines, err := h.readRootKeys()
	if err != nil {
		return "", false, err
	}
	n := 0
	for _, l := range lines {
		if k, ok := parseKeyLine(l); ok {
			if k.Fingerprint == fp {
				return fp, false, nil
			}
			n++
		}
	}
	if n >= MaxRootKeys {
		return "", false, invalid("root has %d keys already", n)
	}
	return fp, true, h.writeRootKeys(append(lines, key))
}

// RemoveRootKey removes the lines of a key. Root's last key stays while SSH
// password logins are off: removing it could lock everyone out.
func (h *HostConfig) RemoveRootKey(fingerprint string) error {
	lines, err := h.readRootKeys()
	if err != nil {
		return err
	}
	var keep []string
	removed, left := false, 0
	for _, l := range lines {
		k, ok := parseKeyLine(l)
		switch {
		case ok && k.Fingerprint == fingerprint:
			removed = true
		case ok:
			left++
			keep = append(keep, l)
		default:
			keep = append(keep, l)
		}
	}
	if !removed {
		return invalid("root has no key %s", fingerprint)
	}
	if left == 0 && !h.sshPasswordsOn() {
		return invalid("this is root's last key and SSH password logins are off: add another key first")
	}
	return h.writeRootKeys(keep)
}

func (h *HostConfig) sshPasswordsOn() bool {
	dir := h.SSHDConfDir
	if dir == "" {
		dir = SSHDConfDir
	}
	b, err := os.ReadFile(filepath.Join(dir, sshdConfName))
	if err != nil {
		return true // sshd's default
	}
	s, _ := SSHState(string(b))
	return s.PasswordAuth
}

// CheckRootPassword checks a new root password (the panel uses it too).
func CheckRootPassword(pw string) error {
	if len(pw) < MinRootPassword || len(pw) > MaxRootPassword {
		return invalid("root's password must be %d to %d characters", MinRootPassword, MaxRootPassword)
	}
	if strings.ContainsAny(pw, ":\r\n\x00") {
		return invalid("root's password cannot hold a colon or a new line")
	}
	return nil
}

// SetRootPassword sets root's password with chpasswd (on its standard
// input, never on a command line).
func (h *HostConfig) SetRootPassword(ctx context.Context, pw string) error {
	if err := CheckRootPassword(pw); err != nil {
		return err
	}
	_, err := h.Run.Run(ctx, execx.Cmd{Path: ChpasswdPath, Stdin: strings.NewReader("root:" + pw + "\n")})
	return err
}
