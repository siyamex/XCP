package agentrpc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// tunnelChunk is how much body travels in one message.
const tunnelChunk = 64 << 10

// tunnelReplyHeaders are the helper's response headers worth carrying back.
var tunnelReplyHeaders = []string{"Content-Type", "Content-Length", "Content-Disposition", "X-Entry-Name", "Last-Modified", "Upgrade", "Connection", "Sec-WebSocket-Accept", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"}

// tunnelRequestHeaders are the request headers of a WebSocket upgrade (the terminal); no other request header is carried.
var tunnelRequestHeaders = []string{"Upgrade", "Connection", "Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"}

// terminalPath is the one path that is the account's terminal helper, not its file helper.
const terminalPath = "/v1/terminal"

// UserHelperTunnel implements agentv1.AgentServiceServer: it makes one HTTP request to the account's file helper (xcp-userd, as the account) and streams
// the answer back. It is how the controller's file manager reaches a home that is on this machine (ADR-0148). Only the helper's socket of an account of
// this panel can be reached; the path must start with a slash and the method is one the helper uses.
func (s *Server) UserHelperTunnel(stream grpc.BidiStreamingServer[agentv1.TunnelMessage, agentv1.TunnelMessage]) error {
	ctx := stream.Context()
	head, err := stream.Recv()
	if err != nil {
		return err
	}
	if err := checkTunnelHead(head); err != nil {
		return err
	}
	switch head.GetTarget() {
	case tunnelCalendar:
		return s.serveCalendar(ctx, stream, head)
	case TunnelMailman:
		return s.serveMailman(ctx, stream, head)
	}
	if head.GetTarget() != "" {
		return status.Error(codes.InvalidArgument, "target")
	}
	terminal := head.GetPath() == terminalPath
	if err := s.Accounts.StartUserHelper(ctx, head.GetUsername(), terminal); err != nil {
		return s.toStatus(err)
	}
	socket := agent.UserHelperSocket(head.GetUsername())
	if terminal {
		socket = agent.UserTerminalSocket(head.GetUsername())
	}
	return serveTunnel(ctx, stream, head, helperTarget(socket))
}

// helperTarget is an account's file or terminal helper on its Unix socket.
func helperTarget(socket string) tunnelTarget {
	return tunnelTarget{
		base: "http://userd",
		dial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
		},
		reqHeaders:   tunnelRequestHeaders,
		replyHeaders: tunnelReplyHeaders,
		hasBody:      func(m string) bool { return m == http.MethodPost || m == http.MethodPut },
	}
}

// tunnelTarget is where a tunnelled request goes and what of it is carried.
type tunnelTarget struct {
	base         string // scheme and host of the URL the request is made to
	dial         func(ctx context.Context) (net.Conn, error)
	reqHeaders   []string          // request headers carried from the panel
	replyHeaders []string          // response headers carried back
	set          map[string]string // request headers the agent sets itself
	hasBody      func(method string) bool
	wholeBody    int64 // > 0: the body is read first, up to this size, and sent with its length (Mailman's REST server reads no chunked body)
}

func checkTunnelHead(h *agentv1.TunnelMessage) error {
	if h.GetTarget() == "" { // the file helper (a calendar request is checked by serveCalendar)
		switch h.GetMethod() {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
		default:
			return status.Error(codes.InvalidArgument, "method")
		}
	}
	if !strings.HasPrefix(h.GetPath(), "/") || strings.HasPrefix(h.GetPath(), "//") || strings.ContainsAny(h.GetPath(), "?#\x00\r\n ") || len(h.GetPath()) > 512 {
		return status.Error(codes.InvalidArgument, "path")
	}
	if len(h.GetQuery()) > 4096 || strings.ContainsAny(h.GetQuery(), "\x00\r\n") {
		return status.Error(codes.InvalidArgument, "query")
	}
	return nil
}

// serveTunnel runs the request against the target and relays the body both ways.
func serveTunnel(ctx context.Context, stream grpc.BidiStreamingServer[agentv1.TunnelMessage, agentv1.TunnelMessage], head *agentv1.TunnelMessage, t tunnelTarget) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var body io.Reader
	if t.hasBody(head.GetMethod()) {
		pr, pw := io.Pipe()
		body = pr
		go func() {
			for {
				m, err := stream.Recv()
				if err != nil {
					if errors.Is(err, io.EOF) {
						err = nil
					}
					pw.CloseWithError(err) // a nil error closes with EOF
					return
				}
				if _, err := pw.Write(m.GetData()); err != nil {
					return
				}
			}
		}()
	}
	if body != nil && t.wholeBody > 0 {
		b, err := io.ReadAll(io.LimitReader(body, t.wholeBody+1))
		if err != nil {
			return status.Error(codes.Aborted, err.Error())
		}
		if int64(len(b)) > t.wholeBody {
			return status.Error(codes.InvalidArgument, "the body is too big")
		}
		body = bytes.NewReader(b)
	}
	u := t.base + head.GetPath()
	if head.GetQuery() != "" {
		u += "?" + head.GetQuery()
	}
	req, err := http.NewRequestWithContext(ctx, head.GetMethod(), u, body)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	upgrade := false
	for _, k := range t.reqHeaders {
		if v := head.GetHeaders()[k]; v != "" {
			req.Header.Set(k, v)
			upgrade = upgrade || k == "Upgrade"
		}
	}
	for k, v := range t.set {
		req.Header.Set(k, v)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return t.dial(ctx) }, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return status.Error(codes.Unavailable, "the helper did not answer: "+err.Error())
	}
	defer res.Body.Close()
	hdr := map[string]string{}
	for _, k := range t.replyHeaders {
		if v := res.Header.Get(k); v != "" {
			hdr[k] = v
		}
	}
	if err := stream.Send(&agentv1.TunnelMessage{Status: int32(res.StatusCode), Headers: hdr}); err != nil { //nolint:gosec // G115: an HTTP status
		return err
	}
	if rw, ok := res.Body.(io.ReadWriteCloser); ok && upgrade && res.StatusCode == http.StatusSwitchingProtocols {
		return pumpUpgraded(stream, rw)
	}
	buf := make([]byte, tunnelChunk)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			if err := stream.Send(&agentv1.TunnelMessage{Data: append([]byte(nil), buf[:n]...)}); err != nil {
				return err
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return nil
			}
			return status.Error(codes.Unavailable, rerr.Error())
		}
	}
}

// TunnelTransport is an http.RoundTripper that sends each request through the agent of the node named in ctx (the router follows store.WithNode): the
// controller's file manager talks to an account's helper on a node as if it were local.
type TunnelTransport struct {
	Agent    Client
	Username string
	Target   string // "" the file helper; tunnelCalendar: the node's Radicale (ADR-0163)
	Mailbox  string // with the calendar target: the mailbox the panel signed in
}

// RoundTrip implements http.RoundTripper.
func (t *TunnelTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	st, err := t.Agent.UserHelperTunnel(ctx)
	if err != nil {
		return nil, err
	}
	head := &agentv1.TunnelMessage{Username: t.Username, Method: req.Method, Path: req.URL.EscapedPath(), Query: req.URL.RawQuery, Target: t.Target, Mailbox: t.Mailbox}
	if t.Target == tunnelCalendar || t.Target == TunnelMailman {
		keep := calendarRequestHeaders
		if t.Target == TunnelMailman {
			keep = []string{"Content-Type"}
		}
		head.Headers = map[string]string{}
		for _, k := range keep {
			if v := req.Header.Get(k); v != "" {
				head.Headers[k] = v
			}
		}
	}
	upgrade := req.Header.Get("Upgrade") != ""
	if upgrade {
		head.Headers = map[string]string{}
		for _, k := range tunnelRequestHeaders {
			if v := req.Header.Get(k); v != "" {
				head.Headers[k] = v
			}
		}
	}
	if err := st.Send(head); err != nil {
		return nil, err
	}
	sendDone := make(chan error, 1)
	if upgrade { // the stream stays open both ways: the connection is the WebSocket
		close(sendDone)
	} else {
		go func() {
			defer close(sendDone)
			if req.Body != nil {
				buf := make([]byte, tunnelChunk)
				for {
					n, rerr := req.Body.Read(buf)
					if n > 0 {
						if err := st.Send(&agentv1.TunnelMessage{Data: append([]byte(nil), buf[:n]...)}); err != nil {
							sendDone <- err
							return
						}
					}
					if rerr != nil {
						if !errors.Is(rerr, io.EOF) {
							sendDone <- rerr
						}
						break
					}
				}
			}
			_ = st.CloseSend()
		}()
	}
	first, err := st.Recv()
	if err != nil {
		select {
		case serr := <-sendDone:
			if serr != nil {
				return nil, serr
			}
		default:
		}
		return nil, err
	}
	res := &http.Response{
		StatusCode: int(first.GetStatus()), Status: http.StatusText(int(first.GetStatus())), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Request: req, Body: &tunnelBody{st: st},
	}
	if upgrade && first.GetStatus() == http.StatusSwitchingProtocols {
		res.Body = &tunnelConn{tunnelBody{st: st}}
	}
	for k, v := range first.GetHeaders() {
		res.Header.Set(k, v)
	}
	if v := res.Header.Get("Content-Length"); v != "" {
		if n, err := parseLen(v); err == nil {
			res.ContentLength = n
		}
	} else {
		res.ContentLength = -1
	}
	return res, nil
}

func parseLen(s string) (int64, error) {
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}

// tunnelBody reads the reply's chunks as a body.
type tunnelBody struct {
	st   grpc.BidiStreamingClient[agentv1.TunnelMessage, agentv1.TunnelMessage]
	rest []byte
	done bool
}

func (b *tunnelBody) Read(p []byte) (int, error) {
	for len(b.rest) == 0 {
		if b.done {
			return 0, io.EOF
		}
		m, err := b.st.Recv()
		if err != nil {
			b.done = true
			return 0, err // io.EOF when the helper finished
		}
		b.rest = m.GetData()
	}
	n := copy(p, b.rest)
	b.rest = b.rest[n:]
	return n, nil
}

func (b *tunnelBody) Close() error {
	b.done = true
	return b.st.CloseSend()
}

// Helper is the file helper the Fake answers tunnel calls with (tests set it to userfs.Handler over a temporary folder).
type fakeHelper struct{ h http.Handler }

// SetHelper makes the Fake answer UserHelperTunnel calls with h.
func (f *Fake) SetHelper(h http.Handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.helper = fakeHelper{h}
}

// UserHelperTunnel implements Client for tests: the request is served by the handler given to SetHelper, in this process.
func (f *Fake) UserHelperTunnel(ctx context.Context, _ ...grpc.CallOption) (grpc.BidiStreamingClient[agentv1.TunnelMessage, agentv1.TunnelMessage], error) {
	f.mu.Lock()
	h := f.helper.h
	f.record("UserHelperTunnel")
	f.mu.Unlock()
	if h == nil {
		return nil, status.Error(codes.Unavailable, "the fake has no file helper")
	}
	pr, pw := io.Pipe()
	return &fakeTunnel{ctx: ctx, h: h, pr: pr, pw: pw, out: make(chan *agentv1.TunnelMessage, 16)}, nil
}

type fakeTunnel struct {
	grpc.ClientStream
	ctx     context.Context
	h       http.Handler
	pr      *io.PipeReader
	pw      *io.PipeWriter
	out     chan *agentv1.TunnelMessage
	started bool
}

func (t *fakeTunnel) Context() context.Context { return t.ctx }

func (t *fakeTunnel) Send(m *agentv1.TunnelMessage) error {
	if !t.started {
		t.started = true
		if err := checkTunnelHead(m); err != nil {
			close(t.out)
			return err
		}
		var body io.Reader
		withBody := m.GetMethod() == http.MethodPost || m.GetMethod() == http.MethodPut
		if m.GetTarget() == tunnelCalendar { // checked as the real agent does (ADR-0163)
			if !slices.Contains(calendarMethods, m.GetMethod()) || !calendarPath(m.GetPath(), strings.ToLower(m.GetMailbox())) {
				close(t.out)
				return status.Error(codes.PermissionDenied, "a path of another mailbox")
			}
			withBody = m.GetMethod() != http.MethodGet && m.GetMethod() != http.MethodHead && m.GetMethod() != http.MethodOptions && m.GetMethod() != http.MethodDelete
		}
		if m.GetTarget() == TunnelMailman { // as serveMailman
			if !slices.Contains(mailmanMethods, m.GetMethod()) || !strings.HasPrefix(m.GetPath(), "/3.1/") || !safePath(m.GetPath()) {
				close(t.out)
				return status.Error(codes.InvalidArgument, "a path of Mailman's API")
			}
			withBody = m.GetMethod() == http.MethodPost || m.GetMethod() == http.MethodPatch
		}
		if withBody {
			body = t.pr
		}
		u := "http://userd" + m.GetPath()
		if m.GetQuery() != "" {
			u += "?" + m.GetQuery()
		}
		req, err := http.NewRequestWithContext(t.ctx, m.GetMethod(), u, body)
		if err != nil {
			close(t.out)
			return err
		}
		for k, v := range m.GetHeaders() {
			req.Header.Set(k, v)
		}
		if m.GetTarget() != "" { // for the test's handler: what the real agent would act on
			req.Header.Set("X-Fake-Target", m.GetTarget())
			req.Header.Set("X-Fake-Mailbox", m.GetMailbox())
		}
		go func() {
			defer close(t.out)
			w := &tunnelWriter{out: t.out, h: http.Header{}, calendar: m.GetTarget() == tunnelCalendar}
			t.h.ServeHTTP(w, req)
			w.head(http.StatusOK)
		}()
		return nil
	}
	_, err := t.pw.Write(m.GetData())
	return err
}

func (t *fakeTunnel) CloseSend() error { return t.pw.Close() }

func (t *fakeTunnel) Recv() (*agentv1.TunnelMessage, error) {
	m, ok := <-t.out
	if !ok {
		return nil, io.EOF
	}
	return m, nil
}

type tunnelWriter struct {
	calendar bool // the calendar target: Radicale's headers go back
	out      chan *agentv1.TunnelMessage
	h        http.Header
	sent     bool
}

func (w *tunnelWriter) Header() http.Header { return w.h }

func (w *tunnelWriter) WriteHeader(code int) { w.head(code) }

func (w *tunnelWriter) head(code int) {
	if w.sent {
		return
	}
	w.sent = true
	hdr := map[string]string{}
	keep := tunnelReplyHeaders
	if w.calendar {
		keep = calendarReplyHeaders
	}
	for _, k := range keep {
		if v := w.h.Get(k); v != "" {
			hdr[k] = v
		}
	}
	w.out <- &agentv1.TunnelMessage{Status: int32(code), Headers: hdr} //nolint:gosec // G115: an HTTP status
}

func (w *tunnelWriter) Write(p []byte) (int, error) {
	w.head(http.StatusOK)
	for off := 0; off < len(p); off += tunnelChunk {
		end := min(off+tunnelChunk, len(p))
		w.out <- &agentv1.TunnelMessage{Data: append([]byte(nil), p[off:end]...)}
	}
	return len(p), nil
}

// pumpUpgraded relays an upgraded connection (the terminal's WebSocket) between the stream and the helper until either side ends.
func pumpUpgraded(stream grpc.BidiStreamingServer[agentv1.TunnelMessage, agentv1.TunnelMessage], rw io.ReadWriteCloser) error {
	defer rw.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			m, err := stream.Recv()
			if err != nil {
				_ = rw.Close()
				return
			}
			if _, err := rw.Write(m.GetData()); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, tunnelChunk)
	for {
		n, err := rw.Read(buf)
		if n > 0 {
			if serr := stream.Send(&agentv1.TunnelMessage{Data: append([]byte(nil), buf[:n]...)}); serr != nil {
				return serr
			}
		}
		if err != nil {
			return nil // the helper closed it
		}
	}
}

// tunnelConn is the body of a 101 response: the upgraded connection, which a WebSocket client reads and writes.
type tunnelConn struct{ tunnelBody }

func (c *tunnelConn) Write(p []byte) (int, error) {
	for off := 0; off < len(p); off += tunnelChunk {
		end := min(off+tunnelChunk, len(p))
		if err := c.st.Send(&agentv1.TunnelMessage{Data: append([]byte(nil), p[off:end]...)}); err != nil {
			return off, err
		}
	}
	return len(p), nil
}
