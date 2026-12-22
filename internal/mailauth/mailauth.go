// Package mailauth checks mailbox passwords for Dovecot where Dovecot cannot (ADR-0168): RHEL 9's Dovecot is built without libsodium, so it does not
// know the Argon2id hashes the panel keeps. xcp-mailauth runs as Dovecot's checkpassword program and checks the files the agent writes for Dovecot.
package mailauth

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"os"
	"strings"

	"github.com/siyamex/XCP/internal/pwhash"
)

// Files are the agent's Dovecot files: mailboxes (address:{ARGON2ID}hash:uid:gid::home::extra) and webmail's one-time passwords (address:{SHA256}b64).
type Files struct {
	Passwd string
	Tokens string
}

// lines returns the lines of a file whose first field is login, at most a few (a token file may hold several for one address).
func lines(path, login string) ([][]string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the agent's own file
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out [][]string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if user, rest, ok := strings.Cut(sc.Text(), ":"); ok && user == login && len(out) < 64 {
			out = append(out, append([]string{user}, strings.Split(rest, ":")...))
		}
	}
	return out, sc.Err()
}

// Check tells whether password signs login in, and returns the login as Dovecot knows it (lowercase). A mailbox marked nologin=y never signs in; an
// unknown one costs the time of a real check. err is for files that cannot be read (a temporary failure, not a wrong password).
func (f Files) Check(login, password string) (string, bool, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	if login == "" || password == "" || strings.ContainsAny(login, ":\n\x00") {
		pwhash.Check(pwhash.Dummy(), password)
		return login, false, nil
	}
	boxes, err := lines(f.Passwd, login)
	if err != nil {
		return login, false, err
	}
	if len(boxes) == 0 {
		pwhash.Check(pwhash.Dummy(), password)
		return login, false, nil
	}
	b := boxes[0]
	if len(b) > 7 && strings.Contains(" "+strings.Join(b[7:], ":")+" ", " nologin=y ") {
		return login, false, nil
	}
	if len(b) > 1 && pwhash.Check(b[1], password) {
		return login, true, nil
	}
	if f.Tokens == "" {
		return login, false, nil
	}
	toks, err := lines(f.Tokens, login)
	if err != nil && !os.IsNotExist(err) {
		return login, false, err
	}
	sum := sha256.Sum256([]byte(password))
	want := "{SHA256}" + base64.StdEncoding.EncodeToString(sum[:])
	for _, t := range toks {
		if len(t) > 1 && subtle.ConstantTimeCompare([]byte(t[1]), []byte(want)) == 1 {
			return login, true, nil
		}
	}
	return login, false, nil
}
