package uptime_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/uptime"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type sent struct {
	account, kind string
	extra         map[string]string
}

type notes struct {
	mu  sync.Mutex
	out []sent
}

func (n *notes) Notify(_ context.Context, a *store.Account, kind string, extra map[string]string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.out = append(n.out, sent{a.ID, kind, extra})
}

func (n *notes) kinds() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var k []string
	for _, s := range n.out {
		k = append(k, s.kind)
	}
	return k
}

type env struct {
	svc          *uptime.Service
	db           *store.DB
	notes        *notes
	now          time.Time
	result       uptime.Result
	urls         []string
	admin, alice *auth.Principal
	carol, nofe  *auth.Principal
}

func principal(id, role, account string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: "L" + id, Role: role, AccountID: account}, Session: &store.Session{}}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, feature string }{{"FU", uptime.Feature}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.feature}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte(`{}`)}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFU"}, {"carol", "PFU"}, {"dave", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive, Email: u.id + "@example.net"}); err != nil {
				return err
			}
			for _, name := range []string{u.id + ".example", "shop." + u.id + ".example", "*.wild." + u.id + ".example"} {
				kind := "sub"
				if name == u.id+".example" {
					kind = "primary"
				}
				if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "D-" + name, AccountID: u.id, Name: name, Kind: kind, DocRoot: "public_html"}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		db: db, notes: &notes{}, now: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		result: uptime.Result{OK: true, Status: 200, MS: 40},
		admin:  principal("A", store.RoleAdmin, ""), alice: principal("alice", store.RoleUser, "alice"),
		carol: principal("carol", store.RoleUser, "carol"), nofe: principal("dave", store.RoleUser, "dave"),
	}
	rec := audit.NewRecorder(db)
	e.svc = uptime.NewService(db, rec, plans.NewService(db, rec), e.notes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.svc.SetClock(func() time.Time { return e.now })
	e.svc.SetProber(func(_ context.Context, url string) uptime.Result {
		e.urls = append(e.urls, url)
		return e.result
	})
	return e
}

func (e *env) tick(d time.Duration) { e.now = e.now.Add(d) }

func TestUptimeLifecycleAndAlerts(t *testing.T) {
	e := newEnv(t)
	c, err := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example"})
	if err != nil || c.Path != "/" || !c.Enabled || c.State != "unknown" || c.Uptime24h != nil {
		t.Fatalf("created: %+v %v", c, err)
	}
	// A good look makes it up; no mail.
	c, err = e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if err != nil || c.State != "up" || c.LastStatus != 200 || c.LastMS != 40 || c.Uptime24h == nil || *c.Uptime24h != 100 {
		t.Fatalf("first look: %+v %v", c, err)
	}
	if len(e.urls) != 1 || e.urls[0] != "http://alice.example/" {
		t.Errorf("fetched %v", e.urls)
	}
	// One failure is not enough.
	e.result = uptime.Result{Status: 502, Err: "the server answered 502"}
	e.tick(time.Minute)
	c, _ = e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if c.State != "up" || len(e.notes.kinds()) != 0 {
		t.Fatalf("after one failure: %+v %v", c.State, e.notes.kinds())
	}
	// The second one is: down and a mail with the reason.
	e.tick(time.Minute)
	c, _ = e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if c.State != "down" || c.DownSince == nil || c.LastError == "" {
		t.Fatalf("after two: %+v", c)
	}
	k := e.notes.kinds()
	if len(k) != 1 || k[0] != messages.NoticeSiteDown {
		t.Fatalf("notices: %v", k)
	}
	if x := e.notes.out[0].extra; x["name"] != "alice.example" || x["reason"] != "the server answered 502" || !strings.Contains(x["since"], "2026-12-13") || x["url"] != "http://alice.example/" {
		t.Errorf("down notice: %v", x)
	}
	// Staying down is no second mail.
	e.tick(time.Minute)
	e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if len(e.notes.kinds()) != 1 {
		t.Errorf("a second mail while down: %v", e.notes.kinds())
	}
	// Answering again: one mail with how long.
	e.result = uptime.Result{OK: true, Status: 200, MS: 60}
	e.tick(10 * time.Minute)
	c, _ = e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	k = e.notes.kinds()
	if c.State != "up" || c.DownSince != nil || len(k) != 2 || k[1] != messages.NoticeSiteUp {
		t.Fatalf("recovered: %+v %v", c, k)
	}
	if d := e.notes.out[1].extra["duration"]; !strings.Contains(d, "minutes") {
		t.Errorf("duration %q", d)
	}
	// 5 looks, 2 good: 40 %.
	if c.Uptime24h == nil || *c.Uptime24h != 40 {
		t.Errorf("uptime %v", c.Uptime24h)
	}
	ss, err := e.svc.Samples(ctx, e.alice, "alice", c.ID, 24)
	if err != nil || len(ss) != 5 || ss[0].At.After(ss[4].At) || !ss[0].OK || ss[2].OK {
		t.Errorf("samples: %v %v", ss, err)
	}
}

func TestUptimeTransitions(t *testing.T) {
	e := newEnv(t)
	c, _ := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example", Path: "/health"})
	// A site that never answered is down after two looks, too.
	e.result = uptime.Result{Err: "connection refused"}
	e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if len(e.notes.kinds()) != 0 {
		t.Fatal("alert after one look")
	}
	got, _ := e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if got.State != "down" || got.LastError != "connection refused" || got.LastStatus != 0 || len(e.notes.kinds()) != 1 {
		t.Fatalf("%+v %v", got, e.notes.kinds())
	}
	// Changing the path starts over: no down state is kept for the old page.
	got, err := e.svc.Update(ctx, client, e.alice, "alice", c.ID, uptime.Input{Path: "/other"})
	if err != nil || got.State != "unknown" || got.DownSince != nil || got.Path != "/other" {
		t.Fatalf("after changing the path: %+v %v", got, err)
	}
	// Switching off keeps the job away from it, and forgets that it was down.
	e.result = uptime.Result{Err: "connection refused"}
	e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if got, _ = e.svc.CheckNow(ctx, e.alice, "alice", c.ID); got.State != "down" {
		t.Fatalf("down again: %+v", got)
	}
	off := false
	got, _ = e.svc.Update(ctx, client, e.alice, "alice", c.ID, uptime.Input{Enabled: &off})
	if got.State != "unknown" || got.DownSince != nil {
		t.Errorf("after switching off: %+v", got)
	}
	e.urls = nil
	n, err := e.svc.RunAll(ctx)
	if err != nil || n != 0 || len(e.urls) != 0 || got.Enabled {
		t.Fatalf("a switched-off check ran: n=%d urls=%v %v", n, e.urls, err)
	}
	on := true
	e.svc.Update(ctx, client, e.alice, "alice", c.ID, uptime.Input{Enabled: &on})
	e.result = uptime.Result{OK: true, Status: 301, MS: 5}
	if n, _ = e.svc.RunAll(ctx); n != 1 || len(e.urls) != 1 || e.urls[0] != "http://alice.example/other" {
		t.Errorf("the job: %d %v", n, e.urls)
	}
}

func TestUptimeRunAllSkipsInactiveAccounts(t *testing.T) {
	e := newEnv(t)
	a, _ := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example"})
	e.svc.Create(ctx, client, e.carol, "carol", uptime.Input{DomainID: "D-carol.example"})
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE accounts SET status = 'suspended' WHERE id = 'carol'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	n, err := e.svc.RunAll(ctx)
	if err != nil || n != 1 || len(e.urls) != 1 || !strings.Contains(e.urls[0], "alice.example") {
		t.Fatalf("n=%d urls=%v err=%v", n, e.urls, err)
	}
	_ = a
}

func TestUptimeValidationAndLimits(t *testing.T) {
	e := newEnv(t)
	for _, in := range []uptime.Input{
		{DomainID: "D-alice.example", Path: "health"},
		{DomainID: "D-alice.example", Path: "//evil.example/"},
		{DomainID: "D-alice.example", Path: "/a b"},
		{DomainID: "D-alice.example", Path: "/a#frag"},
		{DomainID: "D-alice.example", Path: "/a" + strings.Repeat("x", 250)},
		{DomainID: "D-carol.example"}, // someone else's domain
		{DomainID: "D-*.wild.alice.example"},
		{DomainID: "nope"},
	} {
		_, err := e.svc.Create(ctx, client, e.alice, "alice", in)
		var ve *validate.Error
		if !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example", Path: "/ok?x=1&y=2"}); err != nil {
		t.Fatalf("a path with a query: %v", err)
	}
	_, err := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example"})
	if !isConflict(err, "exists") {
		t.Errorf("the same domain twice: %v", err)
	}
	// The limit.
	for i := 0; i < 8; i++ {
		id := "D-extra" + string(rune('a'+i))
		e.db.Tx(ctx, func(tx *sql.Tx) error {
			return store.InsertDomain(ctx, tx, &store.Domain{ID: id, AccountID: "alice", Name: string(rune('a'+i)) + ".alice.example", Kind: "sub", DocRoot: "x"})
		})
	}
	var limited error
	for i := 0; i < 8 && limited == nil; i++ {
		_, limited = e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-extra" + string(rune('a'+i))})
	}
	if !isConflict(limited, "limit_reached") {
		t.Errorf("no limit: %v", limited)
	}
	list, _ := e.svc.List(ctx, e.alice, "alice")
	if len(list) != uptime.MaxChecks {
		t.Errorf("%d checks", len(list))
	}
}

func TestUptimeAccess(t *testing.T) {
	e := newEnv(t)
	c, _ := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example"})
	// Another customer sees nothing of it, whichever way it asks.
	if _, err := e.svc.List(ctx, e.carol, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("list: %v", err)
	}
	if _, err := e.svc.CheckNow(ctx, e.carol, "carol", c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("run through own account: %v", err)
	}
	if err := e.svc.Delete(ctx, client, e.carol, "carol", c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete: %v", err)
	}
	if _, err := e.svc.Update(ctx, client, e.carol, "carol", c.ID, uptime.Input{Path: "/x"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update: %v", err)
	}
	// An account whose feature list lacks the feature is refused.
	if _, err := e.svc.List(ctx, e.nofe, "dave"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	// The admin sees admin-owned accounts' checks.
	if l, err := e.svc.List(ctx, e.admin, "alice"); err != nil || len(l) != 1 {
		t.Errorf("admin: %v %v", l, err)
	}
	if err := e.svc.Delete(ctx, client, e.alice, "alice", c.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.svc.List(ctx, e.alice, "alice"); len(l) != 0 {
		t.Errorf("not deleted: %v", l)
	}
	var n int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM uptime_samples`).Scan(&n)
	if n != 0 {
		t.Errorf("%d samples left", n)
	}
}

func TestUptimePrunesOldSamples(t *testing.T) {
	e := newEnv(t)
	c, _ := e.svc.Create(ctx, client, e.alice, "alice", uptime.Input{DomainID: "D-alice.example"})
	e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	e.tick(8 * 24 * time.Hour)
	e.svc.CheckNow(ctx, e.alice, "alice", c.ID)
	if err := e.db.PruneUptimeSamples(ctx, e.now.Add(-uptime.Keep)); err != nil {
		t.Fatal(err)
	}
	ss, _ := e.svc.Samples(ctx, e.alice, "alice", c.ID, 168)
	if len(ss) != 1 {
		t.Errorf("%d samples after pruning", len(ss))
	}
}

// The real fetcher: an answer below 500 is up, the rest is down, and it
// never connects to an address that is neither public nor the server's own.
func TestHTTPProber(t *testing.T) {
	var hits int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/boom":
			http.Error(w, "x", http.StatusServiceUnavailable)
		case "/gone":
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	p := uptime.HTTPProber()
	// httptest listens on 127.0.0.1, which is not public: refused before any connection.
	r := p(ctx, ts.URL+"/")
	if r.OK || hits != 0 || !strings.Contains(r.Err, "not a public address") {
		t.Fatalf("loopback was fetched: %+v hits=%d", r, hits)
	}
	// With the guard opened to the test server's own address the answers count.
	uptime.AllowForTest(t, "127.0.0.1")
	for path, want := range map[string]struct {
		ok     bool
		status int
	}{"/": {true, 200}, "/gone": {true, 404}, "/boom": {false, 503}} {
		r := p(ctx, ts.URL+path)
		if r.OK != want.ok || r.Status != want.status {
			t.Errorf("%s: %+v", path, r)
		}
	}
	if r := p(ctx, "http://127.0.0.1:1/"); r.OK || r.Err == "" {
		t.Errorf("a closed port: %+v", r)
	}
}

func TestRedirectsAreGuardedToo(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer target.Close()
	_, tport, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))
	// "Public" server that redirects to an inner address.
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254:"+tport+"/", http.StatusFound)
	}))
	defer front.Close()
	uptime.AllowForTest(t, "127.0.0.1")
	r := uptime.HTTPProber()(ctx, front.URL+"/")
	if r.OK || !strings.Contains(r.Err, "not a public address") {
		t.Errorf("a redirect to the metadata address was followed: %+v", r)
	}
}

func isConflict(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func TestPublicOrOwn(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34": true, "8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "::1": false, "10.1.2.3": false, "172.16.0.9": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false, "198.18.0.5": false,
		"fe80::1": false, "fd00::1": false, "::ffff:10.0.0.1": false, "::ffff:8.8.8.8": true,
	} {
		if got := uptime.PublicOrOwn(addr, nil); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
	// The server's own address is allowed even when it is private.
	if !uptime.PublicOrOwn("10.0.0.5", []string{"10.0.0.5"}) || uptime.PublicOrOwn("10.0.0.6", []string{"10.0.0.5"}) {
		t.Error("own addresses")
	}
}
