package calendar_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/calendar"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/pwhash"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

var ctx = context.Background()

const (
	pw     = "a mailbox password long enough"
	secret = "the-shared-secret-123"
)

// radicale is a stand-in that records what the panel sent it.
type radicale struct {
	mu   sync.Mutex
	seen []seen
}

type seen struct {
	Method, Path, User, Pass, Script, Cookie, ForwardedFor string
	Body                                                   string
}

func (r *radicale) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	u, p, _ := req.BasicAuth()
	b, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.seen = append(r.seen, seen{req.Method, req.URL.Path, u, p, req.Header.Get("X-Script-Name"), req.Header.Get("Cookie"), req.Header.Get("X-Forwarded-For"), string(b)})
	r.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, "from radicale")
}

func (r *radicale) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

func (r *radicale) last() seen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[len(r.seen)-1]
}

type env struct {
	svc *calendar.Service
	db  *store.DB
	up  *radicale
	srv *httptest.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, f string }{{"FC", calendar.Feature}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.f}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte(`{}`)}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFC"}, {"dave", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
			if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "D" + u.id, AccountID: u.id, Name: u.id + ".example", Kind: "primary", DocRoot: "public_html"}); err != nil {
				return err
			}
		}
		for _, m := range []struct{ id, domain, local string }{{"M1", "Dalice", "ann"}, {"M2", "Dalice", "bob"}, {"M3", "Ddave", "dan"}} {
			if err := store.InsertMailbox(ctx, tx, &store.Mailbox{ID: m.id, DomainID: m.domain, LocalPart: m.local, PasswordHash: pwhash.Hash(pw), CanLogin: true, CanReceive: true, CanSend: true}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	up := &radicale{}
	upSrv := httptest.NewServer(up)
	t.Cleanup(upSrv.Close)
	sf := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(sf, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(db)
	svc := calendar.NewService(db, plans.NewService(db, rec), upSrv.URL)
	svc.SecretFile = sf
	e := &env{svc: svc, db: db, up: up, srv: httptest.NewServer(svc)}
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) do(method, path, user, pass, body string, hdr ...string) (*http.Response, string) {
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if user != "" {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestSignedInRequestsReachRadicaleAsTheMailbox(t *testing.T) {
	e := newEnv(t)
	resp, body := e.do("PROPFIND", "/cal/ann@alice.example/", "ann@alice.example", pw, "<x/>", "Depth", "0", "Cookie", "xcp_session=abc", "X-Forwarded-For", "6.6.6.6")
	if resp.StatusCode != 200 || body != "from radicale" {
		t.Fatalf("answer: %d %q", resp.StatusCode, body)
	}
	g := e.up.last()
	if g.Method != "PROPFIND" || g.Path != "/ann@alice.example/" || g.User != "ann@alice.example" || g.Pass != secret || g.Script != "/cal" || g.Cookie != "" || g.ForwardedFor != "" || g.Body != "<x/>" {
		t.Errorf("what Radicale got: %+v", g)
	}
	// The address is case-insensitive, and the path below it is passed on.
	if resp, _ = e.do("PUT", "/cal/ANN@Alice.example/cal1/ev.ics", "Ann@ALICE.example", pw, "BEGIN:VCALENDAR"); resp.StatusCode != 200 {
		t.Errorf("put: %d", resp.StatusCode)
	}
	if g = e.up.last(); g.Path != "/ann@alice.example/cal1/ev.ics" && g.Path != "/ANN@Alice.example/cal1/ev.ics" {
		t.Errorf("path: %q", g.Path)
	}
	for _, m := range []string{"MKCALENDAR", "MKCOL", "REPORT", "PROPPATCH", "DELETE", "MOVE", "GET", "HEAD", "OPTIONS"} {
		if resp, _ = e.do(m, "/cal/ann@alice.example/x/", "ann@alice.example", pw, ""); resp.StatusCode != 200 {
			t.Errorf("%s: %d", m, resp.StatusCode)
		}
	}
	for _, m := range []string{"PATCH", "TRACE", "CONNECT", "LOCK", "COPY"} {
		if resp, _ = e.do(m, "/cal/ann@alice.example/x/", "ann@alice.example", pw, ""); resp.StatusCode != 405 {
			t.Errorf("%s: %d", m, resp.StatusCode)
		}
	}
}

func TestRefusals(t *testing.T) {
	e := newEnv(t)
	n0 := e.up.count()
	ann := "ann@alice.example"
	for name, c := range map[string]struct {
		path, user, pass string
		want             int
	}{
		"no sign-in":          {"/cal/" + ann + "/", "", "", 401},
		"no address":          {"/cal/", ann, pw, 401},
		"wrong password":      {"/cal/" + ann + "/", ann, "not the password at all", 401},
		"unknown mailbox":     {"/cal/nobody@alice.example/", "nobody@alice.example", pw, 401},
		"no domain":           {"/cal/ann/", "ann", pw, 401},
		"other's address":     {"/cal/bob@alice.example/", ann, pw, 403},
		"a path trick":        {"/cal/" + ann + "%2f..%2fbob@alice.example/", ann, pw, 400},
		"dot dot":             {"/cal/" + ann + "/../bob@alice.example/", ann, pw, 400},
		"encoded dot dot":     {"/cal/" + ann + "/%2e%2e/bob@alice.example/", ann, pw, 400},
		"without the feature": {"/cal/dan@dave.example/", "dan@dave.example", pw, 403},
	} {
		resp, _ := e.do("PROPFIND", c.path, c.user, c.pass, "")
		if resp.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", name, resp.StatusCode, c.want)
		}
	}
	if e.up.count() != n0 {
		t.Errorf("a refused request reached Radicale (%d)", e.up.count()-n0)
	}
	// A mailbox that may not sign in; a suspended account; a demo account.
	e.db.W.ExecContext(ctx, `UPDATE mailboxes SET can_login = 0 WHERE id = 'M1'`)
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 403 {
		t.Errorf("a mailbox that may not sign in: %d", resp.StatusCode)
	}
	e.db.W.ExecContext(ctx, `UPDATE mailboxes SET can_login = 1 WHERE id = 'M1'`)
	e.db.W.ExecContext(ctx, `UPDATE accounts SET status = 'suspended' WHERE id = 'alice'`)
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 403 {
		t.Errorf("a suspended account: %d", resp.StatusCode)
	}
	e.db.W.ExecContext(ctx, `UPDATE accounts SET status = 'active', demo = 1 WHERE id = 'alice'`)
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 200 {
		t.Errorf("a demo account reads: %d", resp.StatusCode)
	}
	for _, m := range []string{"PUT", "MKCALENDAR", "DELETE", "PROPPATCH", "MOVE", "MKCOL"} {
		if resp, _ := e.do(m, "/cal/"+ann+"/x", ann, pw, "x"); resp.StatusCode != 403 {
			t.Errorf("a demo account %s: %d", m, resp.StatusCode)
		}
	}
}

func TestPasswordChangesAndLockout(t *testing.T) {
	e := newEnv(t)
	ann := "ann@alice.example"
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	newPW := "another mailbox password long enough"
	e.db.W.ExecContext(ctx, `UPDATE mailboxes SET password_hash = ? WHERE id = 'M1'`, pwhash.Hash(newPW))
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 401 {
		t.Errorf("the old password after a change: %d", resp.StatusCode)
	}
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, newPW, ""); resp.StatusCode != 200 {
		t.Errorf("the new password: %d", resp.StatusCode)
	}
	for i := 0; i < 12; i++ {
		e.do("PROPFIND", "/cal/bob@alice.example/", "bob@alice.example", "wrong password number "+string(rune('a'+i)), "")
	}
	resp, _ := e.do("PROPFIND", "/cal/bob@alice.example/", "bob@alice.example", pw, "")
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("a mailbox tried too often: %d %v", resp.StatusCode, resp.Header)
	}
	// Others are not locked by it.
	if resp, _ = e.do("PROPFIND", "/cal/"+ann+"/", ann, newPW, ""); resp.StatusCode != 200 {
		t.Errorf("another mailbox: %d", resp.StatusCode)
	}
}

func TestWithoutTheSecretNothingIsPassedOn(t *testing.T) {
	e := newEnv(t)
	n0 := e.up.count()
	e.svc.SecretFile = filepath.Join(t.TempDir(), "missing")
	ann := "ann@alice.example"
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 503 || e.up.count() != n0 {
		t.Errorf("no secret file: %d", resp.StatusCode)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	os.WriteFile(empty, []byte("\n"), 0o600)
	e.svc.SecretFile = empty
	if resp, _ := e.do("PROPFIND", "/cal/"+ann+"/", ann, pw, ""); resp.StatusCode != 503 || e.up.count() != n0 {
		t.Errorf("empty secret: %d", resp.StatusCode)
	}
}

func TestRadicaleDownIsABadGateway(t *testing.T) {
	e := newEnv(t)
	svc := calendar.NewService(e.db, plans.NewService(e.db, audit.NewRecorder(e.db)), "http://127.0.0.1:1")
	svc.SecretFile = e.svc.SecretFile
	srv := httptest.NewServer(svc)
	defer srv.Close()
	req, _ := http.NewRequest("PROPFIND", srv.URL+"/cal/ann@alice.example/", nil)
	req.SetBasicAuth("ann@alice.example", pw)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("Radicale not running: %d", resp.StatusCode)
	}
}

// A mailbox on a node (ADR-0163): the panel signs it in and passes the request through the node's agent with the calendar target, as the mailbox;
// the customer's password, cookie and this server's secret do not go along, and the local Radicale sees nothing.
func TestCalendarsOfAMailboxOnANode(t *testing.T) {
	e := newEnv(t)
	fake := agentrpc.NewFake()
	var got struct {
		method, path, target, mailbox, auth, cookie, depth, body string
	}
	fake.SetHelper(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.target, got.mailbox = r.Method, r.URL.Path, r.Header.Get("X-Fake-Target"), r.Header.Get("X-Fake-Mailbox")
		got.auth, got.cookie, got.depth, got.body = r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("Depth"), string(b)
		w.Header().Set("ETag", `"e1"`)
		w.WriteHeader(207)
		io.WriteString(w, "from the node")
	}))
	e.svc.Agent = fake
	e.svc.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := store.InsertNode(ctx, e.db.W, &store.Node{ID: "N1", Name: "n1", Address: "10.0.0.2:2444"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAccountNode(ctx, e.db.W, "alice", "N1"); err != nil {
		t.Fatal(err)
	}
	before := e.up.count()
	resp, body := e.do("PROPFIND", "/cal/ann@alice.example/cal1/", "ann@alice.example", pw, "<x/>", "Depth", "1", "Cookie", "xcp_session=abc")
	if resp.StatusCode != 207 || body != "from the node" || resp.Header.Get("ETag") != `"e1"` {
		t.Fatalf("answer: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if got.method != "PROPFIND" || got.path != "/ann@alice.example/cal1/" || got.target != "calendar" || got.mailbox != "ann@alice.example" ||
		got.auth != "" || got.cookie != "" || got.depth != "1" || got.body != "<x/>" {
		t.Fatalf("what the node got: %+v", got)
	}
	if e.up.count() != before {
		t.Fatal("this server's Radicale was asked")
	}
	// the node's agent keeps a mailbox to its own collections, whatever the panel's path
	if resp, _ := e.do("PROPFIND", "/cal/ann@alice.example/", "bob@alice.example", pw, ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("another mailbox's path: %d", resp.StatusCode)
	}
	if resp, _ := e.do("PROPFIND", "/cal/ann@alice.example/", "ann@alice.example", "wrong password", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a wrong password: %d", resp.StatusCode)
	}
}
