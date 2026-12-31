package mailpolicy

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

// FilterService is the Postfix transport that every message of the sendmail command passes (ADR-0269).
const FilterService = "xcpmail"

// filterRequest marks the filter's question on the policy socket.
const filterRequest = "xcp_sendmail"

// Exit codes Postfix's pipe(8) knows: try again later, and return to the sender.
const (
	exitRetry  = 75
	exitBounce = 69
)

// Postfix puts this line first in what the sendmail command hands over; the user id is the kernel's.
var fromUser = regexp.MustCompile(`^Received: by \S+ \([^()]*, from userid (\d+)\)`)

// Filter passes one message from the sendmail command on to the mail server's port 25 when the account may send it. It returns the exit code for
// pipe(8) and, when that is not 0, the text for the log and the bounce.
func Filter(in io.Reader, sender, recipient, socket, server string) (int, string) {
	for _, a := range []string{sender, recipient} {
		if strings.ContainsAny(a, "\r\n\x00") {
			return exitBounce, "bad address"
		}
	}
	r := bufio.NewReaderSize(in, 8192)
	first, err := r.Peek(1024)
	if err != nil && !errors.Is(err, io.EOF) {
		return exitRetry, err.Error()
	}
	// Without the line it is mail the admin put back in the queue (postsuper -r), which was let through before.
	if m := fromUser.FindSubmatch(first); m != nil {
		action, err := ask(socket, map[string]string{"request": filterRequest, "xcp_uid": string(m[1]), "sender": sender, "recipient_count": "1"})
		if err != nil {
			return exitRetry, "the sending limits cannot be asked: " + err.Error()
		}
		switch from, changed := strings.CutPrefix(action, "from "); {
		case changed:
			sender = from
		case strings.HasPrefix(action, "4"):
			return exitRetry, action
		case action != "dunno":
			return exitBounce, action
		}
	}
	if err := submit(r, sender, recipient, server); err != nil {
		var te *textproto.Error
		if errors.As(err, &te) && te.Code >= 500 {
			return exitBounce, err.Error()
		}
		return exitRetry, err.Error()
	}
	return 0, ""
}

// ask puts one question to the policy service and returns its action.
func ask(socket string, attrs map[string]string) (string, error) {
	c, err := net.DialTimeout("unix", socket, 10*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	var q strings.Builder
	for k, v := range attrs {
		fmt.Fprintf(&q, "%s=%s\n", k, v)
	}
	if _, err := io.WriteString(c, q.String()+"\n"); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "", err
	}
	action, ok := strings.CutPrefix(strings.TrimSpace(line), "action=")
	if !ok {
		return "", errors.New("strange answer")
	}
	return action, nil
}

func submit(msg io.Reader, sender, recipient, server string) error {
	conn, err := net.DialTimeout("tcp", server, 30*time.Second)
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Minute))
	c, err := smtp.NewClient(conn, "localhost")
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if err := c.Hello("localhost"); err != nil {
		return err
	}
	// Not c.Mail: it asks for SMTPUTF8 always, and then servers without it cannot be written to.
	from := "MAIL FROM:<" + sender + "> BODY=8BITMIME"
	if !ascii(sender + recipient) {
		from += " SMTPUTF8"
	}
	id, err := c.Text.Cmd("%s", from)
	if err != nil {
		return err
	}
	c.Text.StartResponse(id)
	_, _, err = c.Text.ReadResponse(250)
	c.Text.EndResponse(id)
	if err != nil {
		return err
	}
	if err := c.Rcpt(recipient); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, msg); err != nil {
		return err // the connection closes before the final dot: nothing was sent
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = c.Quit()
	return nil
}

func ascii(s string) bool {
	for i := range len(s) {
		if s[i] > 126 {
			return false
		}
	}
	return true
}
