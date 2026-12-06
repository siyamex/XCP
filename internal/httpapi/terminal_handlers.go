package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/siyamex/XCP/internal/term"
	"github.com/siyamex/XCP/internal/terminal"
)

// openTerminal upgrades to a WebSocket and passes it to the account's
// terminal helper (USR-ADV-03, ADR-0042). Browsers only: an API token is
// refused, and the page must be the panel's own (Origin).
func (s *Server) openTerminal(w http.ResponseWriter, r *http.Request) error {
	if _, ok := bearerToken(r); ok {
		return errTokenForbidden
	}
	if !sameOrigin(r) {
		return errCrossOrigin
	}
	p := principal(r)
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	sess, err := s.Terminal.Open(r.Context(), client(r), p, r.PathValue("id"), cols, rows)
	if err != nil {
		return err
	}
	// The server's read and write timeouts are for requests, not for a
	// terminal that stays open.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	browser, err := websocket.Accept(w, r, nil) // also checks Origin against Host
	if err != nil {
		// Accept has answered the browser already.
		_ = sess.Helper.CloseNow()
		sess.Closed(r.Context(), "refused")
		return nil //nolint:nilerr // the answer is written
	}
	token := sessionToken(r)
	why := term.Proxy(r.Context(), browser, sess.Helper, term.ProxyOptions{
		Idle:  terminal.Idle,
		Check: terminal.Check,
		Alive: func(ctx context.Context) error {
			q, err := s.Auth.Authenticate(ctx, token)
			if err != nil {
				return err
			}
			// Again what the router asks at every request, with the login as it is now: a sub-user
			// whose ssh area was taken away loses a terminal that is already open.
			q, err = authorizeRole(q, accountTerminalRoute)
			if err != nil {
				return err
			}
			_, err = s.Terminal.Access(ctx, q, sess.Account.ID)
			return err
		},
	})
	sess.Closed(r.Context(), why)
	return nil
}

// unlockRootTerminal confirms the password and a second factor and allows
// this session one root terminal in the next 5 minutes (ADM-SRV-10).
func (s *Server) unlockRootTerminal(w http.ResponseWriter, r *http.Request) error {
	if _, ok := bearerToken(r); ok {
		return errTokenForbidden
	}
	p := principal(r)
	if err := terminal.RootAccess(p); err != nil {
		return err
	}
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Auth.ConfirmSecondFactor(r.Context(), client(r), p, in.Password, in.Code); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"expires_at": s.Terminal.GrantRoot(p)})
	return nil
}

// openRootTerminal is the root terminal's WebSocket.
func (s *Server) openRootTerminal(w http.ResponseWriter, r *http.Request) error {
	if _, ok := bearerToken(r); ok {
		return errTokenForbidden
	}
	if !sameOrigin(r) {
		return errCrossOrigin
	}
	p := principal(r)
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	sess, err := s.Terminal.OpenRoot(r.Context(), client(r), p, cols, rows)
	if err != nil {
		return err
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	browser, err := websocket.Accept(w, r, nil)
	if err != nil {
		_ = sess.Helper.CloseNow()
		sess.Closed(r.Context(), "refused")
		return nil //nolint:nilerr // the answer is written
	}
	token := sessionToken(r)
	why := term.Proxy(r.Context(), browser, sess.Helper, term.ProxyOptions{
		Idle:  terminal.Idle,
		Check: terminal.Check,
		Alive: func(ctx context.Context) error {
			q, err := s.Auth.Authenticate(ctx, token)
			if err != nil {
				return err
			}
			return terminal.RootAccess(q)
		},
	})
	sess.Closed(r.Context(), why)
	return nil
}

// accountTerminalRoute is the route of an account's terminal, for checking
// an open one against the login again.
var accountTerminalRoute = route{method: "GET", path: "/api/v1/accounts/{id}/terminal", access: authed, roles: adminOrUser}
