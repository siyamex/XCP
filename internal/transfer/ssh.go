package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// conn is an SSH connection to a source server.
type conn struct {
	c       *ssh.Client
	hostKey ssh.PublicKey // what the server presented
}

const (
	dialTimeout = 20 * time.Second
	outputMax   = 1 << 20
)

// Fingerprint is a host key's SHA-256 fingerprint, as ssh-keygen -l shows it.
func Fingerprint(k ssh.PublicKey) string {
	sum := sha256.Sum256(k.Marshal())
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// dial connects; pinned is the host key in authorized_keys format, ""
// to take whatever the server presents (a first test only).
func dial(ctx context.Context, host string, port int, user string, auth []ssh.AuthMethod, pinned string) (*conn, error) {
	out := &conn{}
	var want ssh.PublicKey
	if pinned != "" {
		k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pinned))
		if err != nil {
			return nil, fmt.Errorf("the pinned host key is damaged: %w", err)
		}
		want = k
	}
	cfg := &ssh.ClientConfig{
		User: user, Auth: auth, Timeout: dialTimeout,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			out.hostKey = key
			if want != nil && !bytes.Equal(key.Marshal(), want.Marshal()) {
				return fmt.Errorf("the server's host key changed (now %s, pinned %s): if the server was reinstalled, forget the old key and test again", Fingerprint(key), Fingerprint(want))
			}
			return nil
		},
	}
	d := net.Dialer{Timeout: dialTimeout}
	nc, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	sc, chans, reqs, err := ssh.NewClientConn(nc, net.JoinHostPort(host, strconv.Itoa(port)), cfg)
	if err != nil {
		nc.Close()
		return nil, err
	}
	out.c = ssh.NewClient(sc, chans, reqs)
	return out, nil
}

func (c *conn) Close() error { return c.c.Close() }

// run runs a command and returns its output (at most outputMax).
func (c *conn) run(ctx context.Context, cmd string) (string, error) {
	var out bytes.Buffer
	err := c.stream(ctx, cmd, &limited{w: &out, n: outputMax})
	return out.String(), err
}

// stream runs a command and copies its output to w.
func (c *conn) stream(ctx context.Context, cmd string, w io.Writer) error {
	s, err := c.c.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	var stderr bytes.Buffer
	s.Stdout, s.Stderr = w, &limited{w: &stderr, n: 64 << 10}
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = s.Signal(ssh.SIGKILL)
		return ctx.Err()
	case err := <-done:
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("exit %d: %s", ee.ExitStatus(), strings.TrimSpace(stderr.String()))
		}
		return err
	}
}

// limited writes at most n bytes and drops the rest.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	k := min(len(p), l.n)
	l.n -= k
	if _, err := l.w.Write(p[:k]); err != nil {
		return 0, err
	}
	return len(p), nil
}
