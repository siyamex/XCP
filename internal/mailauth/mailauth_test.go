package mailauth

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/pwhash"
)

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	h := pwhash.Hash("good password 1")
	passwd := "info@a.example:" + h + ":10001:10001::/home/a/mail/a.example/info::userdb_quota_rule=*:storage=500M\n" +
		"off@a.example:" + h + ":10001:10001::/home/a/mail/a.example/off::nologin=y\n"
	sum := sha256.Sum256([]byte("one-time-token"))
	tokens := "info@a.example:{SHA256}" + base64.StdEncoding.EncodeToString(sum[:]) + "\n"
	f := Files{Passwd: filepath.Join(dir, "passwd"), Tokens: filepath.Join(dir, "tokens")}
	if err := os.WriteFile(f.Passwd, []byte(passwd), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Tokens, []byte(tokens), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		login, pw string
		ok        bool
	}{
		{"info@a.example", "good password 1", true},
		{"INFO@A.example", "good password 1", true}, // Dovecot lowercases (%Lu)
		{"info@a.example", "wrong", false},
		{"info@a.example", "one-time-token", true},  // webmail's sign-on
		{"off@a.example", "good password 1", false}, // signing in is off
		{"nobody@a.example", "good password 1", false},
		{"info@a.example:x", "good password 1", false},
		{"", "x", false},
	} {
		login, ok, err := f.Check(c.login, c.pw)
		if err != nil || ok != c.ok {
			t.Errorf("%q %q: %v %v, want %v", c.login, c.pw, ok, err, c.ok)
		}
		if ok && login != "info@a.example" {
			t.Errorf("the login Dovecot gets back: %q", login)
		}
	}
	if _, _, err := (Files{Passwd: filepath.Join(dir, "missing")}).Check("info@a.example", "x"); err == nil {
		t.Error("an unreadable file is a wrong password, not a temporary failure")
	}
}
