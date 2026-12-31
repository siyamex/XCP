package term

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// echo is a fake shell: it echoes input, "exit N" ends it with code N.
type echo struct {
	mu      sync.Mutex
	r       *io.PipeReader
	w       *io.PipeWriter
	size    [2]int
	done    chan int
	once    sync.Once
	hungUp  bool
	exiting sync.Once
}

func newEcho(cols, rows int) *echo {
	r, w := io.Pipe()
	return &echo{r: r, w: w, size: [2]int{cols, rows}, done: make(chan int, 1)}
}

func (e *echo) Read(b []byte) (int, error) { return e.r.Read(b) }

func (e *echo) Write(b []byte) (int, error) {
	s := string(b)
	if code, ok := strings.CutPrefix(s, "exit "); ok {
		e.exiting.Do(func() {
			go func() {
				_, _ = e.w.Write([]byte("bye\r\n"))
				e.done <- len(code)
			}()
		})
		return len(b), nil
	}
	go func() { _, _ = e.w.Write(b) }()
	return len(b), nil
}

func (e *echo) Resize(cols, rows int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.size = [2]int{cols, rows}
	_, err := e.w.Write([]byte("resized\r\n"))
	return err
}

func (e *echo) Wait() int { return <-e.done }

func (e *echo) Hangup() {
	e.once.Do(func() {
		e.mu.Lock()
		e.hungUp = true
		e.mu.Unlock()
		_ = e.w.Close()
		select {
		case e.done <- 129:
		default:
		}
	})
}

func helperServer(t *testing.T, limit int) (*httptest.Server, *Helper, chan *echo) {
	t.Helper()
	made := make(chan *echo, 10)
	h := &Helper{Max: limit, Spawn: func(cols, rows int) (Process, error) {
		if cols == 13 {
			return nil, ErrNoShell
		}
		e := newEcho(cols, rows)
		made <- e
		return e, nil
	}}
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	return srv, h, made
}

func dial(ctx context.Context, t *testing.T, url string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http"), nil)
}

func read(ctx context.Context, t *testing.T, c *websocket.Conn) (websocket.MessageType, string) {
	t.Helper()
	typ, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return typ, string(b)
}

func TestParseResize(t *testing.T) {
	if c, r, err := ParseResize([]byte(`{"type":"resize","cols":80,"rows":24}`)); err != nil || c != 80 || r != 24 {
		t.Fatal(c, r, err)
	}
	for _, bad := range []string{`{"type":"resize","cols":0,"rows":24}`, `{"type":"resize","cols":80,"rows":9999}`, `{"type":"exit"}`, `nope`, `{"type":"resize","cols":80,"rows":24,"x":"` + strings.Repeat("a", 300) + `"}`} {
		if _, _, err := ParseResize([]byte(bad)); err == nil {
			t.Errorf("%.40s: no error", bad)
		}
	}
}

func TestHelper(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv, h, made := helperServer(t, 2)

	for _, q := range []string{"", "?cols=0&rows=10", "?cols=80&rows=301"} {
		if _, resp, err := dial(ctx, t, srv.URL+"/v1/terminal"+q); err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %v", q, err)
		}
	}
	if _, resp, err := dial(ctx, t, srv.URL+"/v1/terminal?cols=13&rows=10"); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no shell: %v", err)
	} else {
		var e Error
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Code != CodeNoShell {
			t.Errorf("no shell: %+v", e)
		}
	}

	c, _, err := dial(ctx, t, srv.URL+"/v1/terminal?cols=80&rows=24")
	if err != nil {
		t.Fatal(err)
	}
	e := <-made
	if e.size != [2]int{80, 24} {
		t.Errorf("size %v", e.size)
	}
	_ = c.Write(ctx, websocket.MessageBinary, []byte("ls\r"))
	if typ, s := read(ctx, t, c); typ != websocket.MessageBinary || s != "ls\r" {
		t.Errorf("echo: %v %q", typ, s)
	}
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":100,"rows":30}`))
	if _, s := read(ctx, t, c); s != "resized\r\n" {
		t.Errorf("resize: %q", s)
	}

	// A second terminal is fine, a third is one too many.
	c2, _, err := dial(ctx, t, srv.URL+"/v1/terminal?cols=80&rows=24")
	if err != nil {
		t.Fatal(err)
	}
	e2 := <-made
	if _, resp, err := dial(ctx, t, srv.URL+"/v1/terminal?cols=80&rows=24"); err == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third: %v", err)
	}
	if h.Open() != 2 {
		t.Errorf("open %d", h.Open())
	}

	// The shell ends: the output, then exit and a normal close.
	_ = c.Write(ctx, websocket.MessageBinary, []byte("exit 42"))
	if _, s := read(ctx, t, c); s != "bye\r\n" {
		t.Errorf("last output %q", s)
	}
	if typ, s := read(ctx, t, c); typ != websocket.MessageText || s != `{"type":"exit","code":2}` {
		t.Errorf("exit %v %q", typ, s)
	}
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Errorf("close: %v", err)
	}

	// The client goes: the shell is hung up.
	_ = c2.CloseNow()
	deadline := time.Now().Add(60 * time.Second)
	for h.Open() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	e2.mu.Lock()
	hung := e2.hungUp
	e2.mu.Unlock()
	if !hung || h.Open() != 0 {
		t.Errorf("hung up %v, open %d", hung, h.Open())
	}

	// A bad control message ends the terminal.
	c3, _, err := dial(ctx, t, srv.URL+"/v1/terminal?cols=80&rows=24")
	if err != nil {
		t.Fatal(err)
	}
	<-made
	_ = c3.Write(ctx, websocket.MessageText, []byte(`{"type":"exit"}`))
	if _, _, err := c3.Read(ctx); err == nil {
		t.Error("a bad control was taken")
	}
}

// proxied sets up browser -> proxy -> helper and returns the browser's end
// and the proxy's result.
func proxied(ctx context.Context, t *testing.T, o ProxyOptions) (*websocket.Conn, chan string) {
	t.Helper()
	helper, _, _ := helperServer(t, 3)
	why := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hc, _, err := dial(r.Context(), t, helper.URL+"/v1/terminal?cols=80&rows=24")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		bc, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		why <- Proxy(context.Background(), bc, hc, o)
	}))
	t.Cleanup(proxy.Close)
	c, _, err := dial(ctx, t, proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, why
}

func TestProxy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("passes and ends with the shell", func(t *testing.T) {
		c, why := proxied(ctx, t, ProxyOptions{Idle: time.Minute, Check: time.Minute})
		_ = c.Write(ctx, websocket.MessageBinary, []byte("pwd\r"))
		if _, s := read(ctx, t, c); s != "pwd\r" {
			t.Errorf("echo %q", s)
		}
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":120,"rows":40}`))
		if _, s := read(ctx, t, c); s != "resized\r\n" {
			t.Errorf("resize %q", s)
		}
		_ = c.Write(ctx, websocket.MessageBinary, []byte("exit 0"))
		read(ctx, t, c) // bye
		if _, s := read(ctx, t, c); !strings.Contains(s, `"exit"`) {
			t.Errorf("exit %q", s)
		}
		if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
			t.Errorf("close %v", err)
		}
		if w := <-why; w != EndExited {
			t.Errorf("why %q", w)
		}
	})
	t.Run("idle", func(t *testing.T) {
		c, why := proxied(ctx, t, ProxyOptions{Idle: 200 * time.Millisecond, Check: time.Minute})
		if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != CloseIdle {
			t.Errorf("close %v", err)
		}
		if w := <-why; w != EndIdle {
			t.Errorf("why %q", w)
		}
	})
	t.Run("signed out", func(t *testing.T) {
		c, why := proxied(ctx, t, ProxyOptions{Idle: time.Minute, Check: 50 * time.Millisecond, Alive: func(context.Context) error { return errors.New("gone") }})
		if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != CloseSignedOut {
			t.Errorf("close %v", err)
		}
		if w := <-why; w != EndSignedOut {
			t.Errorf("why %q", w)
		}
	})
	t.Run("bad input", func(t *testing.T) {
		c, why := proxied(ctx, t, ProxyOptions{Idle: time.Minute, Check: time.Minute})
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"exit","code":1}`))
		if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Errorf("close %v", err)
		}
		if w := <-why; w != EndBadInput {
			t.Errorf("why %q", w)
		}
	})
	t.Run("browser leaves", func(t *testing.T) {
		c, why := proxied(ctx, t, ProxyOptions{Idle: time.Minute, Check: time.Minute})
		_ = c.Close(websocket.StatusNormalClosure, "")
		if w := <-why; w != EndClosed {
			t.Errorf("why %q", w)
		}
	})
}
