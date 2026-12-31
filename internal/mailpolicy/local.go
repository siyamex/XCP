package mailpolicy

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// Mail that a program on this server hands over without signing in (ADR-0269): on port 25, or with sendmail (PHP's mail()). The kernel, or
// Postfix, says which user runs the program; the account's limit and hold count as they do for its mailboxes.

// User ids: below minAccountUID the system's own, then the hosting accounts', and from subUID those of the accounts' containers.
const (
	minAccountUID = 10000
	maxAccountUID = 59999
	subUID        = 100000
)

// ErrNoAccount is a user of this server that is no hosting account.
var ErrNoAccount = errors.New("no such hosting account")

// SocketOwner finds the user whose socket is connected from client to server on this machine. ok is false when there is none, and for a socket
// that its program has closed already: the kernel names root for those.
func SocketOwner(client, server netip.AddrPort) (uid int, ok bool, err error) {
	for _, f := range []struct {
		path string
		v6   bool
	}{{"/proc/net/tcp", false}, {"/proc/net/tcp6", true}} {
		if !f.v6 && !client.Addr().Is4() {
			continue
		}
		uid, ok, err := ownerIn(f.path, " "+hexAddr(client, f.v6)+" "+hexAddr(server, f.v6)+" ")
		if ok || (err != nil && !errors.Is(err, os.ErrNotExist)) { // no tcp6 without IPv6
			return uid, ok, err
		}
	}
	return 0, false, nil
}

func ownerIn(path, pair string) (int, bool, error) {
	f, err := os.Open(path) //nolint:gosec // G304: one of the two names above, or a test's
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if !strings.Contains(sc.Text(), pair) {
			continue
		}
		c := strings.Fields(sc.Text()) // sl local remote st queues timer retransmit uid timeout inode
		if len(c) < 10 || c[9] == "0" {
			return 0, false, nil
		}
		uid, err := strconv.Atoi(c[7])
		return uid, err == nil, err
	}
	return 0, false, sc.Err()
}

// hexAddr is an address as /proc/net/tcp writes it: each 32-bit word in the machine's order.
func hexAddr(a netip.AddrPort, v6 bool) string {
	raw := a.Addr().As16()
	b := raw[:]
	if !v6 {
		b = b[12:]
	}
	var s strings.Builder
	for ; len(b) > 0; b = b[4:] {
		fmt.Fprintf(&s, "%08X", binary.NativeEndian.Uint32(b))
	}
	return fmt.Sprintf("%s:%04X", s.String(), a.Port())
}

func addrPort(addr, port string) (netip.AddrPort, bool) {
	a, err := netip.ParseAddr(addr)
	p, err2 := strconv.ParseUint(port, 10, 16)
	return netip.AddrPortFrom(a.Unmap(), uint16(p)), err == nil && err2 == nil
}

// decideSMTP answers for a message that came without signing in. One from another machine is not limited.
func (s *Server) decideSMTP(ctx context.Context, attrs map[string]string) string {
	client, ok1 := addrPort(attrs["client_address"], attrs["client_port"])
	server, ok2 := addrPort(attrs["server_address"], attrs["server_port"])
	if !ok1 || !ok2 || s.Owner == nil {
		return "dunno"
	}
	uid, ok, err := s.Owner(client, server)
	switch {
	case err != nil:
		s.log("find the sender's user", "client", client, "err", err)
		return "dunno"
	case ok:
		return s.decideUser(ctx, uid, attrs, false)
	case client.Addr().IsLoopback() || client.Addr() == server.Addr():
		return "450 4.7.1 The connection was closed before the message was accepted"
	}
	return "dunno"
}

// decideUser answers for a message of a program that runs as a user of this server. A sender address that is somebody else's is refused, or, for
// sendmail, replaced ("from <address>"): the server signs with DKIM for the sender's domain.
func (s *Server) decideUser(ctx context.Context, uid int, attrs map[string]string, sendmail bool) string {
	if uid < minAccountUID || uid > maxAccountUID && uid < subUID {
		return "dunno"
	}
	const nobody = "550 5.7.1 This user of the server may not send mail: sign in on port 587"
	if uid > maxAccountUID {
		return nobody
	}
	name, err := s.UserName(uid)
	if err != nil {
		s.log("mail of an unknown user", "uid", uid, "err", err)
		return nobody
	}
	sender := strings.ToLower(attrs["sender"])
	i := strings.LastIndexByte(sender, '@')
	domain := sender[i+1:]
	key, limit, others, err := s.Decider.Account(ctx, name, domain)
	if errors.Is(err, ErrNoAccount) {
		s.log("mail of a user without an account", "user", name)
		return nobody
	}
	if err != nil {
		s.log("look up the sending limit", "user", name, "err", err)
		return "dunno" // never stop mail because the panel database is busy
	}
	host := s.Hostname()
	own := name + "@" + host
	if i < 0 || others || domain == host && sender != own {
		if !sendmail {
			s.log("mail with another's sender refused", "user", name, "sender", sender)
			return "550 5.7.1 The sender must be an address of this hosting account"
		}
		if refused := s.count(key, limit, name, attrs); refused != "" {
			return refused
		}
		return "from " + own
	}
	if refused := s.count(key, limit, name, attrs); refused != "" {
		return refused
	}
	return "dunno"
}

func (s *Server) log(msg string, args ...any) {
	if s.Log != nil {
		s.Log(msg, args...)
	}
}

// parents returns a domain and every domain above it, nearest first.
func parents(domain string) []string {
	var out []string
	for d := domain; d != ""; {
		out = append(out, d)
		_, d, _ = strings.Cut(d, ".")
	}
	return out
}
