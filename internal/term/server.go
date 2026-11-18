package term

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Process is a shell on a pseudo terminal.
type Process interface {
	io.ReadWriter
	Resize(cols, rows int) error
	// Wait waits for the shell to end and returns its exit code.
	Wait() int
	// Hangup ends the shell and what it started on the terminal, and
	// releases the terminal; reads fail afterwards.
	Hangup()
}

// Spawner starts a shell with a terminal of the given size.
type Spawner func(cols, rows int) (Process, error)

// ErrNoShell is an account without a login shell.
var ErrNoShell = errors.New("the account has no login shell")

// Error codes from the helper.
const (
	CodeTooMany = "too_many"
	CodeNoShell = "no_shell"
	CodeInvalid = "invalid"
	CodeFailed  = "failed"
)

// Error is the helper's refusal before the WebSocket is set up.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (e *Error) Error() string { return e.Message }

// Helper serves terminals for one account (xcp-userd --terminal).
type Helper struct {
	Spawn Spawner
	Max   int
	open  atomic.Int32
	last  atomic.Int64
}

// Open is how many terminals are open.
func (h *Helper) Open() int { return int(h.open.Load()) }

// IdleSince is when the last terminal closed (or the helper started).
func (h *Helper) IdleSince() time.Time { return time.Unix(0, h.last.Load()) }

func refuse(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(&Error{Code: code, Message: msg})
}

// Handler serves GET /v1/terminal?cols=&rows=.
func (h *Helper) Handler() http.Handler {
	if h.last.Load() == 0 {
		h.last.Store(time.Now().UnixNano())
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/terminal", func(w http.ResponseWriter, r *http.Request) {
		cols, err1 := strconv.Atoi(r.URL.Query().Get("cols"))
		rows, err2 := strconv.Atoi(r.URL.Query().Get("rows"))
		if err1 != nil || err2 != nil || cols < 1 || cols > MaxCols || rows < 1 || rows > MaxRows {
			refuse(w, http.StatusBadRequest, CodeInvalid, "give the terminal's size")
			return
		}
		if n := h.open.Add(1); int(n) > h.Max {
			h.open.Add(-1)
			refuse(w, http.StatusTooManyRequests, CodeTooMany, "at most "+strconv.Itoa(h.Max)+" terminals at once")
			return
		}
		defer func() {
			h.last.Store(time.Now().UnixNano())
			h.open.Add(-1)
		}()
		p, err := h.Spawn(cols, rows)
		switch {
		case errors.Is(err, ErrNoShell):
			refuse(w, http.StatusForbidden, CodeNoShell, err.Error())
			return
		case err != nil:
			refuse(w, http.StatusInternalServerError, CodeFailed, "start the shell: "+err.Error())
			return
		}
		// Only xcp-api reaches the socket; it sends no Origin.
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			p.Hangup()
			p.Wait()
			return
		}
		Serve(r.Context(), c, p)
	})
	return mux
}

// Serve connects a shell to a WebSocket until the shell ends (the client
// gets {"type":"exit"} and a normal close) or the client goes (the shell is
// hung up).
func Serve(ctx context.Context, c *websocket.Conn, p Process) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.SetReadLimit(maxMessage)
	out := make(chan struct{})
	go func() { // shell -> client
		defer close(out)
		buf := make([]byte, 32<<10)
		for {
			n, err := p.Read(buf)
			if n > 0 {
				if c.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	exited := make(chan int, 1)
	go func() { exited <- p.Wait() }()
	gone := make(chan struct{})
	go func() { // client -> shell
		defer close(gone)
		for {
			typ, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageText {
				cols, rows, err := ParseResize(b)
				if err != nil {
					return
				}
				_ = p.Resize(cols, rows)
				continue
			}
			if _, err := p.Write(b); err != nil {
				return
			}
		}
	}()
	select {
	case code := <-exited:
		// Let the last output through, then release the terminal.
		select {
		case <-out:
		case <-time.After(300 * time.Millisecond):
		}
		p.Hangup()
		<-out
		msg, _ := json.Marshal(Control{Type: "exit", Code: code})
		_ = c.Write(ctx, websocket.MessageText, msg)
		_ = c.Close(websocket.StatusNormalClosure, "the shell ended")
	case <-gone:
		p.Hangup()
		<-out
		<-exited
		_ = c.CloseNow()
	}
}
