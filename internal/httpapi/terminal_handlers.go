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
			if _, err := s.Auth.Authenticate(ctx, token); err != nil {
				return err
			}
			_, err := s.Terminal.Access(ctx, p, sess.Account.ID)
			return err
		},
	})
	sess.Closed(r.Context(), why)
	return nil
}
