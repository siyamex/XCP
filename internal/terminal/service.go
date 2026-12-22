// Package terminal is the web terminal's side in xcp-api (USR-ADV-03,
// ADR-0042): who may open one, the connection to the account's terminal
// helper (xcp-userd --terminal, as the account's user) and the audit
// records. The bytes are passed by term.Proxy.
package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/sshkeys"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/term"
)

// Bounds of a terminal in the panel.
const (
	// Idle closes a terminal after this long without input.
	Idle = 30 * time.Minute
	// Check is how often an open terminal's session and access are checked.
	Check = time.Minute
)

// Service opens accounts' terminals.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	agent agentrpc.Client
	// Socket returns where an account's terminal helper listens (tests
	// point it elsewhere).
	Socket func(username string) string
	// RootSocket is where the root terminal's helper listens.
	RootSocket string
	roots      grants
}

// NewService returns a terminal service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, ag agentrpc.Client, socket func(string) string) *Service {
	return &Service{db: db, audit: rec, plans: pl, agent: ag, Socket: socket, RootSocket: "/run/xcp-userd/root.term"}
}

// Access loads an account whose terminal the caller may open: admins the
// admin-owned accounts, users their own if the package has the SSH feature.
// The package must give a shell and the account must be active.
func (s *Service) Access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	lim, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		if !slices.Contains(features, sshkeys.FeatureSSH) {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	if lim.Shell != plans.ShellJailed && lim.Shell != plans.ShellFull {
		return nil, apperr.NewConflict("no_shell", "the account's package gives no shell")
	}
	if a.Status != store.AccountActive {
		return nil, apperr.NewConflict("bad_status", "a terminal is available only for an active account")
	}
	return a, nil
}

// Session is an open connection to an account's terminal helper.
type Session struct {
	Helper  *websocket.Conn
	Account *store.Account
	opened  time.Time
	event   audit.Event
	s       *Service
}

func event(c auth.Client, p *auth.Principal, action string, a *store.Account, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "account", TargetID: a.ID, AccountID: a.ID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Open checks access and connects to the account's terminal helper, which
// starts the shell with the given size; the helper's socket is started
// through the agent if it is not there.
func (s *Service) Open(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, cols, rows int) (*Session, error) {
	if cols < 1 || cols > term.MaxCols || rows < 1 || rows > term.MaxRows {
		return nil, apperr.NewConflict("invalid", "give the terminal's size")
	}
	a, err := s.Access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	if a.NodeID != "" { // the shell is on the node: its terminal helper is reached through the node's agent (ADR-0149)
		conn, err := s.dialNode(store.WithNode(ctx, a.NodeID), a.Username, cols, rows)
		if err != nil {
			return nil, err
		}
		return s.opened(ctx, c, p, a, conn)
	}
	conn, err := s.dial(ctx, a.Username, cols, rows)
	if noHelper(err) {
		if _, serr := s.agent.UserHelperStart(ctx, &agentv1.UserHelperStartRequest{Username: a.Username, Terminal: true}); serr != nil {
			return nil, serr
		}
		conn, err = s.dial(ctx, a.Username, cols, rows)
	}
	if err != nil {
		return nil, err
	}
	return s.opened(ctx, c, p, a, conn)
}

// opened records the terminal being opened and returns its session.
func (s *Service) opened(ctx context.Context, c auth.Client, p *auth.Principal, a *store.Account, conn *websocket.Conn) (*Session, error) {
	sess := &Session{Helper: conn, Account: a, opened: time.Now(), s: s, event: event(c, p, "terminal.open", a, map[string]any{"username": a.Username, "node": a.NodeID})}
	if err := s.audit.Record(ctx, sess.event); err != nil {
		_ = conn.CloseNow()
		return nil, err
	}
	return sess, nil
}

// Closed records how the terminal ended and how long it was open.
func (sess *Session) Closed(ctx context.Context, why string) {
	e := sess.event
	e.Action = "terminal.close"
	if sess.event.Action == "terminal.root_open" {
		e.Action = "terminal.root_close"
	}
	e.Details = map[string]any{"username": sess.Account.Username, "reason": why, "seconds": int(time.Since(sess.opened).Seconds())}
	_ = sess.s.audit.Record(context.WithoutCancel(ctx), e)
}

// noHelper tells whether connecting to the helper's socket failed: it is
// missing (after a reboot or before the first terminal), stale or not the
// helper's. The agent's start puts the right one there.
func noHelper(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

func (s *Service) dial(ctx context.Context, username string, cols, rows int) (*websocket.Conn, error) {
	return s.dialSocket(ctx, s.Socket(username), cols, rows)
}

func (s *Service) dialSocket(ctx context.Context, socket string, cols, rows int) (*websocket.Conn, error) {
	// The context stays the request's: the connection lives as long as it.
	hc := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: 15 * time.Second,
	}}
	return dialWith(ctx, hc, cols, rows)
}

// dialNode opens the terminal of an account on a node through the node's agent; ctx names the node.
func (s *Service) dialNode(ctx context.Context, username string, cols, rows int) (*websocket.Conn, error) {
	return dialWith(ctx, &http.Client{Transport: &agentrpc.TunnelTransport{Agent: s.agent, Username: username}}, cols, rows)
}

func dialWith(ctx context.Context, hc *http.Client, cols, rows int) (*websocket.Conn, error) {
	q := url.Values{"cols": {strconv.Itoa(cols)}, "rows": {strconv.Itoa(rows)}}
	// On success the response's body is the WebSocket's connection.
	conn, resp, err := websocket.Dial(ctx, "ws://xcp-term/v1/terminal?"+q.Encode(), &websocket.DialOptions{HTTPClient: hc}) //nolint:bodyclose // see above; closed below on failure
	if err == nil {
		return conn, nil
	}
	if resp == nil || resp.Body == nil {
		return nil, err
	}
	defer resp.Body.Close()
	var e term.Error
	if jerr := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e); jerr != nil || e.Code == "" {
		return nil, fmt.Errorf("terminal helper: %w", err)
	}
	switch e.Code {
	case term.CodeTooMany:
		return nil, apperr.NewConflict("too_many", e.Message)
	case term.CodeNoShell:
		return nil, apperr.NewConflict("no_shell", "the account has no login shell yet: "+e.Message)
	case term.CodeInvalid:
		return nil, apperr.NewConflict("invalid", e.Message)
	}
	return nil, fmt.Errorf("terminal helper: %s", e.Message)
}
