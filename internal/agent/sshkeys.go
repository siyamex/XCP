package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// Bounds of an account's SSH keys (USR-ADV-02).
const (
	MaxSSHKeys       = 20
	MinRSABits       = 2048
	maxSSHKeyLine    = 16 << 10
	maxSSHKeyComment = 100
)

// CleanSSHKey parses one public key in authorized_keys form ("type base64
// comment") and returns it as the agent writes it. Options (command=,
// from=, ...) are refused: the panel does not hand them out. Accepted are
// Ed25519, ECDSA, security keys (sk-*) and RSA of at least 2048 bits. The
// panel uses it too.
func CleanSSHKey(line string) (key, fingerprint string, err error) {
	line = strings.TrimSpace(line)
	if line == "" || len(line) > maxSSHKeyLine || strings.ContainsAny(line, "\r\n") {
		return "", "", invalid("give one public key on one line")
	}
	pub, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return "", "", invalid("not a public key: %v", err)
	}
	if len(opts) > 0 {
		return "", "", invalid("a key with options (%s) is not taken here", strings.Join(opts, ","))
	}
	if len(rest) > 0 {
		return "", "", invalid("give one key at a time")
	}
	switch t := pub.Type(); t {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256:
	case ssh.KeyAlgoRSA:
		ck, ok := pub.(ssh.CryptoPublicKey)
		if !ok {
			return "", "", invalid("an RSA key that cannot be read")
		}
		if bits := rsaBits(ck); bits < MinRSABits {
			return "", "", invalid("an RSA key needs at least %d bits, this one has %d", MinRSABits, bits)
		}
	default:
		return "", "", invalid("keys of type %s are not taken", t)
	}
	// Only printable characters without quotes in the comment.
	comment = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return -1
		}
		return r
	}, comment)
	if len(comment) > maxSSHKeyComment {
		comment = comment[:maxSSHKeyComment]
	}
	key = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if comment != "" {
		key += " " + strings.TrimSpace(comment)
	}
	return key, ssh.FingerprintSHA256(pub), nil
}

func rsaBits(k ssh.CryptoPublicKey) int {
	type bitLen interface{ Size() int }
	if b, ok := k.CryptoPublicKey().(bitLen); ok {
		return b.Size() * 8
	}
	return 0
}

// ApplySSHKeys writes the account's ~/.ssh/authorized_keys with exactly
// these keys, owned by the account's user and readable by it only, through
// fsx (a link in the way is refused). It reports whether the file changed.
func (a *Accounts) ApplySSHKeys(_ context.Context, username string, keys []string) (bool, error) {
	if validate.Username(username) != nil {
		return false, invalid("%q is not an account name", username)
	}
	if len(keys) > MaxSSHKeys {
		return false, invalid("at most %d keys", MaxSSHKeys)
	}
	var b strings.Builder
	b.WriteString("# Managed by XCP: change the keys in the panel; edits here are overwritten.\n")
	for _, k := range keys {
		clean, _, err := CleanSSHKey(k)
		if err != nil {
			return false, err
		}
		b.WriteString(clean + "\n")
	}
	u, err := lookup(username)
	if err != nil {
		return false, err
	}
	if u == nil || u.Name != AccountMarker {
		return false, ErrNotOurUser
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	root, err := fsx.OpenRoot(a.HomesRoot + "/" + username)
	if err != nil {
		return false, err
	}
	defer root.Close()
	switch fi, err := root.Lstat(".ssh"); {
	case errors.Is(err, fs.ErrNotExist):
		if err := root.Mkdir(".ssh", 0o700); err != nil {
			return false, err
		}
		if err := root.Chown(".ssh", uid, gid); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case !fi.IsDir():
		return false, invalid("~/.ssh is not a folder; remove it first")
	}
	if err := root.Chmod(".ssh", 0o700); err != nil {
		return false, err
	}
	old, err := root.ReadFile(".ssh/authorized_keys", 1<<20)
	if err == nil && string(old) == b.String() {
		return false, nil
	}
	if err := root.WriteFileAtomic(".ssh/authorized_keys", []byte(b.String()), 0o600); err != nil {
		return false, fmt.Errorf("write authorized_keys: %w", err)
	}
	return true, root.Chown(".ssh/authorized_keys", uid, gid)
}
