// Package term is the web terminal (USR-ADV-03, ADR-0042): the helper side
// that runs the account's login shell on a pseudo terminal as the account's
// user, and the proxy xcp-api puts between the browser and that helper.
//
// Both hops speak the same WebSocket protocol: binary messages carry the
// terminal's bytes in either direction; text messages are JSON controls,
// {"type":"resize","cols":C,"rows":R} towards the shell and
// {"type":"exit","code":N} back when the shell has ended.
package term

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket"
)

// Bounds of a terminal.
const (
	MaxCols = 500
	MaxRows = 300
	// MaxSessions is how many terminals one account may have open at once.
	MaxSessions = 3
	// maxMessage bounds one message from the browser (pasted text).
	maxMessage = 64 << 10
)

// Close codes the browser sees besides 1000 (the shell ended or the
// terminal was closed).
const (
	CloseIdle      websocket.StatusCode = 4000 // no input for too long
	CloseSignedOut websocket.StatusCode = 4001 // the session ended or access went away
	CloseHelper    websocket.StatusCode = 4002 // the helper failed
)

// Control is a text message.
type Control struct {
	Type string `json:"type"` // resize or exit
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
	Code int    `json:"code"`
}

// ErrBadControl is a text message that is not a valid resize.
var ErrBadControl = errors.New("not a terminal control message")

// ParseResize reads a resize control and checks its size.
func ParseResize(b []byte) (cols, rows int, err error) {
	var c Control
	if len(b) > 256 || json.Unmarshal(b, &c) != nil || c.Type != "resize" {
		return 0, 0, ErrBadControl
	}
	if c.Cols < 1 || c.Cols > MaxCols || c.Rows < 1 || c.Rows > MaxRows {
		return 0, 0, ErrBadControl
	}
	return c.Cols, c.Rows, nil
}

// ProxyOptions bounds a proxied terminal.
type ProxyOptions struct {
	// Idle closes the terminal after this long without input.
	Idle time.Duration
	// Every this long Alive is asked whether the terminal may stay open
	// (the session is still valid, the account still has access).
	Check time.Duration
	Alive func(context.Context) error
}

// Reasons a proxied terminal ended.
const (
	EndClosed    = "closed"     // the browser closed it
	EndExited    = "exited"     // the shell ended
	EndIdle      = "idle"       // no input for too long
	EndSignedOut = "signed_out" // Alive said no
	EndBadInput  = "bad_input"  // the browser sent something else than the protocol
	EndHelper    = "helper"     // the helper's connection failed
)

// Proxy passes messages between the browser and the helper until either
// side ends, the browser is idle too long, or Alive fails. Only binary
// messages and valid resizes go from the browser to the helper. It closes
// both connections and returns why it ended.
func Proxy(ctx context.Context, browser, helper *websocket.Conn, o ProxyOptions) string {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	browser.SetReadLimit(maxMessage)
	helper.SetReadLimit(1 << 20)
	ended := make(chan string, 3)
	input := make(chan struct{}, 1)

	go func() { // browser -> helper
		for {
			typ, b, err := browser.Read(ctx)
			if err != nil {
				ended <- EndClosed
				return
			}
			if typ == websocket.MessageText {
				if _, _, err := ParseResize(b); err != nil {
					ended <- EndBadInput
					return
				}
			} else {
				select {
				case input <- struct{}{}:
				default:
				}
			}
			if err := helper.Write(ctx, typ, b); err != nil {
				ended <- EndHelper
				return
			}
		}
	}()
	go func() { // helper -> browser
		for {
			typ, b, err := helper.Read(ctx)
			if err != nil {
				if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
					ended <- EndExited
				} else {
					ended <- EndHelper
				}
				return
			}
			if err := browser.Write(ctx, typ, b); err != nil {
				ended <- EndClosed
				return
			}
		}
	}()

	idle := time.NewTimer(o.Idle)
	defer idle.Stop()
	check := time.NewTicker(o.Check)
	defer check.Stop()
	why := ""
	for why == "" {
		select {
		case why = <-ended:
		case <-input:
			idle.Reset(o.Idle)
		case <-idle.C:
			why = EndIdle
		case <-check.C:
			if o.Alive != nil && o.Alive(ctx) != nil {
				why = EndSignedOut
			}
		case <-ctx.Done():
			why = EndSignedOut
		}
	}
	switch why {
	case EndExited:
		_ = browser.Close(websocket.StatusNormalClosure, "the shell ended")
		_ = helper.CloseNow()
	case EndIdle:
		_ = browser.Close(CloseIdle, "closed after a while without input")
		_ = helper.Close(websocket.StatusNormalClosure, "idle")
	case EndSignedOut:
		_ = browser.Close(CloseSignedOut, "signed out")
		_ = helper.Close(websocket.StatusNormalClosure, "signed out")
	case EndBadInput:
		_ = browser.Close(websocket.StatusPolicyViolation, "unexpected message")
		_ = helper.Close(websocket.StatusNormalClosure, "closed")
	case EndHelper:
		_ = browser.Close(CloseHelper, "the terminal helper failed")
		_ = helper.CloseNow()
	default:
		_ = helper.Close(websocket.StatusNormalClosure, "closed")
		_ = browser.CloseNow()
	}
	return why
}
