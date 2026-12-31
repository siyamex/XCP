package mailpolicy

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func localServer(d Decider) *Server {
	return &Server{
		Decider: d, Limiter: NewLimiter(), Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		UserName: func(uid int) (string, error) {
			if n, ok := map[int]string{10000: "alice", 10001: "ghost"}[uid]; ok {
				return n, nil
			}
			return "", fmt.Errorf("user: unknown userid %d", uid)
		},
		Hostname: func() string { return "panel.example" },
	}
}

func TestDecideProgramsOnPort25(t *testing.T) {
	s := localServer(fixed{limit: 100})
	for _, tt := range []struct {
		name          string
		client        string
		uid           int
		found         bool
		sender, reply string
	}{
		{"the system itself", "127.0.0.1", 0, true, "x@victim.example", "dunno"},
		{"a service", "127.0.0.1", 998, true, "", "dunno"},
		{"own domain", "127.0.0.1", 10000, true, "me@alice.example", "dunno"},
		{"a domain elsewhere", "127.0.0.1", 10000, true, "me@gmail.example", "dunno"},
		{"own name at the server", "127.0.0.1", 10000, true, "Alice@panel.example", "dunno"},
		{"somebody else's domain", "127.0.0.1", 10000, true, "ceo@Victim.example", "550"},
		{"another name at the server", "127.0.0.1", 10000, true, "root@panel.example", "550"},
		{"no sender", "127.0.0.1", 10000, true, "", "550"},
		{"over IPv6", "::1", 10000, true, "ceo@victim.example", "550"},
		{"over the public address", "192.0.2.1", 10000, true, "ceo@victim.example", "550"},
		{"a user without an account", "127.0.0.1", 10001, true, "a@b.example", "550"},
		{"an unknown user", "127.0.0.1", 10002, true, "a@b.example", "550"},
		{"a container's user", "127.0.0.1", 165536, true, "a@b.example", "550"},
		{"the socket is closed already", "127.0.0.1", 0, false, "a@b.example", "450"},
		{"another server", "203.0.113.5", 0, false, "ceo@victim.example", "dunno"},
	} {
		s.Owner = func(c, srv netip.AddrPort) (int, bool, error) {
			if c.Addr().String() != tt.client || c.Port() != 40000 || srv.Port() != 25 {
				t.Errorf("%s: asked for %s %s", tt.name, c, srv)
			}
			return tt.uid, tt.found, nil
		}
		server := tt.client
		if tt.client == "203.0.113.5" {
			server = "192.0.2.1"
		}
		got := s.Decide(context.Background(), map[string]string{
			"request": "smtpd_access_policy", "protocol_state": "END-OF-MESSAGE", "client_address": tt.client, "client_port": "40000",
			"server_address": server, "server_port": "25", "sender": tt.sender, "recipient_count": "1",
		})
		if got != tt.reply && !strings.HasPrefix(got, tt.reply+" ") {
			t.Errorf("%s: %q, want %s", tt.name, got, tt.reply)
		}
	}
}

// A program's mail and a mailbox's count together.
func TestProgramsShareTheLimit(t *testing.T) {
	s := localServer(fixed{limit: 3})
	ask := func(sender string) string {
		return s.Decide(context.Background(), map[string]string{"request": filterRequest, "xcp_uid": "10000", "sender": sender, "recipient_count": "1"})
	}
	s.Decide(context.Background(), map[string]string{"protocol_state": "END-OF-MESSAGE", "sasl_username": "alice", "recipient_count": "1"})
	if a := ask("me@alice.example"); a != "dunno" {
		t.Errorf("2 of 3: %s", a)
	}
	if a := ask("ceo@victim.example"); a != "from alice@panel.example" {
		t.Errorf("somebody else's address with sendmail: %s", a)
	}
	if a := ask("ceo@victim.example"); !strings.HasPrefix(a, "450 ") || !strings.Contains(a, LimitText) {
		t.Errorf("over the limit: %s", a)
	}
	s.Decider = fixed{limit: Held}
	if a := ask("me@alice.example"); !strings.HasPrefix(a, "450 ") || !strings.Contains(strings.ToLower(a), HeldText) {
		t.Errorf("held: %s", a)
	}
}

func TestSocketOwnerLines(t *testing.T) {
	v4 := netip.MustParseAddrPort("127.0.0.1:40000")
	srv := netip.MustParseAddrPort("127.0.0.1:25")
	if got := hexAddr(v4, false); got != "0100007F:9C40" { // as on every little-endian machine
		t.Errorf("IPv4: %s", got)
	}
	if got := hexAddr(v4, true); got != "0000000000000000FFFF00000100007F:9C40" {
		t.Errorf("IPv4 in IPv6: %s", got)
	}
	if got := hexAddr(netip.MustParseAddrPort("[::1]:25"), true); got != "00000000000000000000000001000000:0019" {
		t.Errorf("IPv6: %s", got)
	}
	file := func(uid, inode string) string {
		p := filepath.Join(t.TempDir(), "tcp")
		text := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
			"   0: 0100007F:0019 0100007F:9C40 01 00000000:00000000 00:00000000 00000000     0        0 111 1 0 100 0 0 10 0\n" + // Postfix's own end
			"   1: 0100007F:9C40 0100007F:0019 01 00000000:00000000 00:00000000 00000000 " + uid + "        0 " + inode + " 1 0 100 0 0 10 0\n"
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pair := " " + hexAddr(v4, false) + " " + hexAddr(srv, false) + " "
	if uid, ok, err := ownerIn(file("10000", "222"), pair); uid != 10000 || !ok || err != nil {
		t.Errorf("owner: %d %v %v", uid, ok, err)
	}
	if _, ok, _ := ownerIn(file("0", "0"), pair); ok {
		t.Error("a socket its program has closed was taken for root's")
	}
}

// A mail server and a policy service that note what they are told.
func TestFilter(t *testing.T) {
	dir := t.TempDir()
	sock := dir + "/p.sock"
	ul, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("no unix sockets here:", err)
	}
	defer ul.Close()
	action, asked := "dunno", map[string]string{}
	go func() {
		for {
			c, err := ul.Accept()
			if err != nil {
				return
			}
			asked, _ = readRequest(bufio.NewReader(c))
			fmt.Fprintf(c, "action=%s\n\n", action)
			c.Close()
		}
	}()
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	rcptReply, got := "250 ok", make(chan string, 10)
	go func() {
		for {
			c, err := tl.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(c, "220 test\r\n")
			var all strings.Builder
			r := bufio.NewReader(c)
			for data := false; ; {
				l, err := r.ReadString('\n')
				if err != nil {
					break
				}
				all.WriteString(l)
				switch {
				case data && l == ".\r\n":
					data = false
					fmt.Fprint(c, "250 queued\r\n")
				case data:
				case strings.HasPrefix(l, "EHLO"):
					fmt.Fprint(c, "250-test\r\n250-8BITMIME\r\n250 SMTPUTF8\r\n")
				case strings.HasPrefix(l, "DATA"):
					data = true
					fmt.Fprint(c, "354 go\r\n")
				case strings.HasPrefix(l, "RCPT"):
					fmt.Fprint(c, rcptReply+"\r\n")
				default:
					fmt.Fprint(c, "250 ok\r\n")
				}
			}
			got <- all.String()
		}
	}()
	msg := "Received: by panel.example (Postfix, from userid 10000)\n\tid ABC; now\nSubject: x\n\n.dot\nend\n"
	run := func(m, sender string) (int, string, string) {
		code, text := Filter(strings.NewReader(m), sender, "to@x.example", sock, tl.Addr().String())
		select {
		case s := <-got:
			return code, text, s
		case <-time.After(300 * time.Millisecond):
			return code, text, ""
		}
	}

	code, text, sent := run(msg, "me@alice.example")
	if code != 0 || asked["xcp_uid"] != "10000" || asked["sender"] != "me@alice.example" || asked["request"] != filterRequest {
		t.Fatalf("%d %s %v", code, text, asked)
	}
	if !strings.Contains(sent, "MAIL FROM:<me@alice.example> BODY=8BITMIME\r\n") || !strings.Contains(sent, "\r\n\r\n..dot\r\nend\r\n.\r\n") {
		t.Errorf("sent:\n%s", sent)
	}
	action = "from alice@panel.example"
	if code, _, sent = run(msg, "ceo@victim.example"); code != 0 || !strings.Contains(sent, "MAIL FROM:<alice@panel.example>") {
		t.Errorf("other sender: %d\n%s", code, sent)
	}
	action = "450 4.7.1 The " + LimitText
	if code, text, sent = run(msg, "me@alice.example"); code != exitRetry || !strings.Contains(text, LimitText) || sent != "" {
		t.Errorf("over the limit: %d %s\n%s", code, text, sent)
	}
	action = "550 5.7.1 no"
	if code, _, sent = run(msg, "me@alice.example"); code != exitBounce || sent != "" {
		t.Errorf("refused: %d\n%s", code, sent)
	}
	// A line the sender wrote does not count: only the first one is Postfix's.
	asked = nil
	if code, _, _ = run("Subject: x\n"+msg, "me@alice.example"); code != 0 || asked != nil {
		t.Errorf("mail put back in the queue: %d %v", code, asked)
	}
	action, rcptReply = "dunno", "550 no such user"
	if code, text, _ = run(msg, "me@alice.example"); code != exitBounce || !strings.Contains(text, "no such user") {
		t.Errorf("unknown recipient: %d %s", code, text)
	}
	ul.Close()
	if code, _, sent = run(msg, "me@alice.example"); code != exitRetry || sent != "" {
		t.Errorf("no policy service: %d\n%s", code, sent)
	}
}
