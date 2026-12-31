// Package mailpolicy is the Postfix policy service that limits how much mail
// an account may send per hour (ADR-0028). Postfix asks it at the end of each
// message; it counts the recipients of the account, whether a mailbox signed
// in or a program of the account hands the message over (ADR-0269), and defers
// the message once the package's mail_per_hour is used up.
package mailpolicy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limiter counts recipients per key over the last hour, in one-minute steps.
type Limiter struct {
	mu   sync.Mutex
	keys map[string]*window
}

type window struct {
	minute int64 // the newest minute counted
	counts [60]int64
}

// NewLimiter returns an empty limiter.
func NewLimiter() *Limiter { return &Limiter{keys: map[string]*window{}} }

func (w *window) advance(minute int64) {
	if minute <= w.minute {
		return
	}
	if minute-w.minute >= 60 {
		w.counts = [60]int64{}
	} else {
		for m := w.minute + 1; m <= minute; m++ {
			w.counts[m%60] = 0
		}
	}
	w.minute = minute
}

func (w *window) total() int64 {
	var n int64
	for _, c := range w.counts {
		n += c
	}
	return n
}

// Allow adds n recipients for key at now when that keeps the last hour
// within limit, and reports how many were counted before. A limit of 0 or
// less means no limit. The message that would cross the limit is refused
// whole and not counted, so a retry later can still succeed.
func (l *Limiter) Allow(key string, n int64, limit int64, now time.Time) (ok bool, used int64) {
	if limit <= 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.keys) > 100000 { // a bound on memory, not a feature: start over
		l.keys = map[string]*window{}
	}
	minute := now.Unix() / 60
	w := l.keys[key]
	if w == nil {
		w = &window{minute: minute}
		l.keys[key] = w
	}
	w.advance(minute)
	used = w.total()
	if used+n > limit {
		return false, used
	}
	w.counts[minute%60] += n
	return true, used
}

// LimitText is in every refusal for the limit; the panel finds held mail by
// it in Postfix's log ("track delivery").
const LimitText = "hourly sending limit"

// HeldText is in every refusal for an account whose mail is held.
const HeldText = "sending from this account is held"

// Held is the limit of an account whose outgoing mail is held: nothing goes.
const Held int64 = -1

// Decider tells how much an authenticated sender may send.
type Decider interface {
	// Limit returns the account's key and its recipients-per-hour limit
	// (0: none, Held: nothing) for the login that signed in.
	Limit(ctx context.Context, saslUsername string) (key string, limit int64, err error)
	// Account returns the same for the account of a Linux user, and whether
	// the sender's domain (or the one it is under) is another account's.
	// ErrNoAccount: the user has none.
	Account(ctx context.Context, username, senderDomain string) (key string, limit int64, others bool, err error)
}

// Server answers Postfix's policy requests.
type Server struct {
	Decider Decider
	Limiter *Limiter
	Now     func() time.Time
	Log     func(msg string, args ...any)
	// For mail of programs on this server. Owner finds the user of a connection (nil: such mail is not looked at).
	Owner    func(client, server netip.AddrPort) (uid int, ok bool, err error)
	UserName func(uid int) (string, error)
	Hostname func() string
}

// Serve accepts connections until the listener closes.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err() //nolint:nilerr // the listener closed because we were asked to stop
			}
			return err
		}
		go s.handle(ctx, c)
	}
}

// The attributes of one request, which Postfix ends with an empty line.
func readRequest(r *bufio.Reader) (map[string]string, error) {
	attrs := map[string]string{}
	for n := 0; ; n++ {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(attrs) == 0 {
				return nil, io.EOF
			}
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return attrs, nil
		}
		if n > 200 || len(line) > 4096 {
			return nil, errors.New("request too large")
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			attrs[k] = v
		}
	}
}

func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Minute))
		attrs, err := readRequest(r)
		if err != nil {
			return
		}
		action := s.Decide(ctx, attrs)
		if _, err := fmt.Fprintf(c, "action=%s\n\n", action); err != nil {
			return
		}
	}
}

// Decide returns the action for one request: "dunno" lets Postfix go on,
// anything else is a reply code and text.
func (s *Server) Decide(ctx context.Context, attrs map[string]string) string {
	if attrs["request"] == filterRequest {
		uid, err := strconv.Atoi(attrs["xcp_uid"])
		if err != nil {
			return "450 4.3.0 bad request"
		}
		return s.decideUser(ctx, uid, attrs, true)
	}
	if attrs["protocol_state"] != "END-OF-MESSAGE" {
		return "dunno"
	}
	if attrs["sasl_username"] == "" {
		return s.decideSMTP(ctx, attrs)
	}
	key, limit, err := s.Decider.Limit(ctx, attrs["sasl_username"])
	if err != nil {
		s.log("look up the sending limit", "user", attrs["sasl_username"], "err", err)
		return "dunno" // never stop mail because the panel database is busy
	}
	if refused := s.count(key, limit, attrs["sasl_username"], attrs); refused != "" {
		return refused
	}
	return "dunno"
}

// count counts a message for an account, and returns the refusal when it may not go ("" when it may).
func (s *Server) count(key string, limit int64, user string, attrs map[string]string) string {
	if limit == Held {
		s.log("mail held", "user", user)
		return "450 4.7.1 " + strings.ToUpper(HeldText[:1]) + HeldText[1:] + ": ask your hosting provider"
	}
	n, _ := strconv.ParseInt(attrs["recipient_count"], 10, 64)
	if n < 1 {
		n = 1
	}
	ok, used := s.Limiter.Allow(key, n, limit, s.Now())
	if ok {
		return ""
	}
	s.log("sending limit reached", "user", user, "limit", limit, "used", used, "wanted", n)
	return fmt.Sprintf("450 4.7.1 The "+LimitText+" of %d recipients of this account is reached: try again later", limit)
}
