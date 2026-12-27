package agentrpc

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

func TestCalendarPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/":                                true,
		"/ann@alice.example":               true,
		"/ann@alice.example/":              true,
		"/ann@alice.example/cal1/":         true,
		"/ANN@Alice.example/cal1/ev.ics":   true,
		"/bob@alice.example/":              false,
		"/ann@alice.example/../bob@x/":     false,
		"/ann@alice.example/%2e%2e/bob@x/": false,
		"/ann@alice.example%2fbob@x/":      false,
		"/ann@alice.example/a%5cb":         false,
		"/ann@alice.example.evil/":         false,
	} {
		if got := calendarPath(path, "ann@alice.example"); got != want {
			t.Errorf("%q: %v, want %v", path, got, want)
		}
	}
}

// The real agent over a real gRPC stream: a CalDAV request reaches the machine's Radicale as the mailbox, with the secret the agent reads itself,
// only the DAV headers carried, a body for PROPFIND, and Radicale's ETag and DAV headers back; another mailbox's path never leaves the agent.
func TestCalendarTunnelOverGRPC(t *testing.T) {
	type seenReq struct{ method, path, user, pass, script, depth, cookie, body string }
	var got seenReq
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		b, _ := io.ReadAll(r.Body)
		got = seenReq{r.Method, r.URL.Path, u, p, r.Header.Get("X-Script-Name"), r.Header.Get("Depth"), r.Header.Get("Cookie"), string(b)}
		w.Header().Set("ETag", `"abc"`)
		w.Header().Set("DAV", "1, 2, calendar-access")
		w.Header().Set("X-Secret-Thing", "no")
		w.WriteHeader(207)
		io.WriteString(w, "<multistatus/>")
	}))
	t.Cleanup(up.Close)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("node-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(gs, &Server{CalendarUpstream: strings.TrimPrefix(up.URL, "http://"), CalendarSecret: secret})
	bl := bufconn.Listen(1 << 20)
	go gs.Serve(bl)
	t.Cleanup(gs.Stop)
	cc, err := grpc.NewClient("passthrough:///agent",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return bl.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	hc := &http.Client{Transport: &TunnelTransport{Agent: agentv1.NewAgentServiceClient(cc), Username: "alice", Target: TunnelCalendar, Mailbox: "ann@alice.example"}}
	req, _ := http.NewRequest("PROPFIND", "http://radicale/ann@alice.example/cal1/", strings.NewReader("<propfind/>"))
	req.Header.Set("Depth", "1")
	req.Header.Set("Cookie", "xcp_session=x")
	req.SetBasicAuth("ann@alice.example", "the customer's password")
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 207 || string(body) != "<multistatus/>" || res.Header.Get("ETag") != `"abc"` || res.Header.Get("DAV") == "" || res.Header.Get("X-Secret-Thing") != "" {
		t.Fatalf("answer: %d %q %v", res.StatusCode, body, res.Header)
	}
	if got != (seenReq{"PROPFIND", "/ann@alice.example/cal1/", "ann@alice.example", "node-secret", "/cal", "1", "", "<propfind/>"}) {
		t.Fatalf("what Radicale got: %+v", got)
	}
	req, _ = http.NewRequest("PROPFIND", "http://radicale/bob@alice.example/", nil)
	if res, err := hc.Do(req); err == nil {
		res.Body.Close()
		t.Fatalf("another mailbox's path reached Radicale: %d", res.StatusCode)
	}
}

// The Mailman target: the agent signs in with the node's own REST login, carries a PATCH body, and refuses paths outside the API.
func TestMailmanTunnelOverGRPC(t *testing.T) {
	var user, pass, method, path, ctype, body string
	var length int64
	var chunked bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ = r.BasicAuth()
		b, _ := io.ReadAll(r.Body)
		method, path, ctype, body = r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(b)
		length, chunked = r.ContentLength, slices.Contains(r.TransferEncoding, "chunked")
		w.WriteHeader(204)
	}))
	t.Cleanup(up.Close)
	login := filepath.Join(t.TempDir(), "mailman-rest")
	if err := os.WriteFile(login, []byte("restadmin:node-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(gs, &Server{MailmanUpstream: strings.TrimPrefix(up.URL, "http://"), MailmanSecret: login})
	bl := bufconn.Listen(1 << 20)
	go gs.Serve(bl)
	t.Cleanup(gs.Stop)
	cc, err := grpc.NewClient("passthrough:///agent",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return bl.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	hc := &http.Client{Transport: &TunnelTransport{Agent: agentv1.NewAgentServiceClient(cc), Username: "alice", Target: TunnelMailman}}
	req, _ := http.NewRequest(http.MethodPatch, "http://mailman/3.1/lists/news@alice.example/config", strings.NewReader("description=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth("someone", "else")
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 || user != "restadmin" || pass != "node-pass" || method != "PATCH" || path != "/3.1/lists/news@alice.example/config" ||
		ctype != "application/x-www-form-urlencoded" || body != "description=x" {
		t.Fatalf("what Mailman got: %d %s:%s %s %s %q %q", res.StatusCode, user, pass, method, path, ctype, body)
	}
	if length != int64(len("description=x")) || chunked { // Mailman's REST server reads no chunked form (nodes.sh: "Missing Parameter: mail_host")
		t.Fatalf("body sent with length %d, chunked %v", length, chunked)
	}
	for _, p := range []string{"http://mailman/system/x", "http://mailman/3.1/../x", "http://mailman/3.1/a%2fb"} {
		req, _ := http.NewRequest(http.MethodGet, p, nil)
		if res, err := hc.Do(req); err == nil {
			res.Body.Close()
			t.Errorf("%s reached Mailman: %d", p, res.StatusCode)
		}
	}
}
