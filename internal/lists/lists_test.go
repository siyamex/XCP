package lists_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/lists"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

// fakeMailman is a small in-memory Mailman REST API: domains, lists with settings, and members.
type fakeMailman struct {
	mu      sync.Mutex
	domains map[string]bool
	lists   map[string]map[string]string // fqdn -> settings
	members map[string]map[string]string // fqdn -> email -> display name
	owners  map[string][]string
	calls   []string
	logins  []string
	refuse  string // a path prefix to answer 400 to
}

func newFake() *fakeMailman {
	return &fakeMailman{domains: map[string]bool{}, lists: map[string]map[string]string{}, members: map[string]map[string]string{}, owners: map[string][]string{}}
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeMailman) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, p, _ := r.BasicAuth()
	f.logins = append(f.logins, u+":"+p)
	if u != "restadmin" || p != "secretpw" {
		jsonOut(w, 401, map[string]string{"title": "401 Unauthorized"})
		return
	}
	_ = r.ParseForm()
	path := strings.TrimPrefix(r.URL.Path, "/3.1")
	f.calls = append(f.calls, r.Method+" "+path)
	if f.refuse != "" && strings.HasPrefix(path, f.refuse) && r.Method != http.MethodGet {
		jsonOut(w, 400, map[string]string{"title": "400 Bad Request", "description": "Mailman does not like this"})
		return
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/system":
		jsonOut(w, 200, map[string]string{"mailman_version": "3.3.8"})
	case path == "/domains" && r.Method == http.MethodPost:
		f.domains[r.Form.Get("mail_host")] = true
		w.WriteHeader(201)
	case len(parts) == 2 && parts[0] == "domains":
		h, _ := url.PathUnescape(parts[1])
		if !f.domains[h] {
			jsonOut(w, 404, map[string]string{"title": "404 Not Found"})
			return
		}
		if r.Method == http.MethodDelete {
			delete(f.domains, h)
			w.WriteHeader(204)
			return
		}
		jsonOut(w, 200, map[string]string{"mail_host": h})
	case path == "/lists" && r.Method == http.MethodPost:
		n := r.Form.Get("fqdn_listname")
		_, host, _ := strings.Cut(n, "@")
		if !f.domains[host] {
			jsonOut(w, 400, map[string]string{"description": "Domain does not exist"})
			return
		}
		if _, ok := f.lists[n]; ok {
			jsonOut(w, 400, map[string]string{"description": "Mailing list exists"})
			return
		}
		f.lists[n] = map[string]string{"description": "", "subscription_policy": "confirm", "default_nonmember_action": "hold", "default_member_action": "defer", "archive_policy": "public"} // as Mailman: archived in public
		f.members[n] = map[string]string{}
		w.WriteHeader(201)
	case path == "/members" && r.Method == http.MethodPost:
		id := r.Form.Get("list_id")
		var fq string
		for n := range f.lists {
			if strings.Replace(n, "@", ".", 1) == id {
				fq = n
			}
		}
		if fq == "" {
			jsonOut(w, 400, map[string]string{"description": "No such list"})
			return
		}
		if r.Form.Get("role") == "owner" {
			f.owners[fq] = append(f.owners[fq], r.Form.Get("subscriber"))
			w.WriteHeader(201)
			return
		}
		if _, dup := f.members[fq][r.Form.Get("subscriber")]; dup {
			jsonOut(w, 409, map[string]string{"description": "Member already subscribed"})
			return
		}
		f.members[fq][r.Form.Get("subscriber")] = r.Form.Get("display_name")
		w.WriteHeader(201)
	case len(parts) >= 2 && parts[0] == "lists":
		fq, _ := url.PathUnescape(parts[1])
		cfg, ok := f.lists[fq]
		if !ok {
			jsonOut(w, 404, map[string]string{"title": "404 Not Found"})
			return
		}
		switch {
		case len(parts) == 2 && r.Method == http.MethodDelete:
			delete(f.lists, fq)
			delete(f.members, fq)
			delete(f.owners, fq)
			w.WriteHeader(204)
		case len(parts) == 2:
			jsonOut(w, 200, map[string]any{"member_count": len(f.members[fq])})
		case parts[2] == "config" && r.Method == http.MethodPatch:
			for k, v := range r.Form {
				cfg[k] = v[0]
			}
			w.WriteHeader(204)
		case parts[2] == "config":
			jsonOut(w, 200, cfg)
		case parts[2] == "roster":
			if r.Form.Get("count") != "" && r.Form.Get("page") == "" {
				jsonOut(w, 500, map[string]string{"title": "500 Internal Server Error"}) // as the real Mailman does
				return
			}
			var es []map[string]string
			if parts[3] == "owner" {
				for _, o := range f.owners[fq] {
					es = append(es, map[string]string{"email": o, "display_name": ""})
				}
			} else {
				for e, n := range f.members[fq] {
					es = append(es, map[string]string{"email": e, "display_name": n})
				}
			}
			jsonOut(w, 200, map[string]any{"entries": es, "total_size": len(es)})
		case parts[2] == "member":
			e, _ := url.PathUnescape(parts[3])
			if _, ok := f.members[fq][e]; !ok {
				jsonOut(w, 404, map[string]string{"title": "404 Not Found"})
				return
			}
			delete(f.members[fq], e)
			w.WriteHeader(204)
		default:
			jsonOut(w, 404, nil)
		}
	default:
		jsonOut(w, 404, nil)
	}
}

type env struct {
	svc    *lists.Service
	db     *store.DB
	mm     *fakeMailman
	srv    *httptest.Server
	agent  *agentrpc.Fake
	secret string // the REST login file of the fake Mailmans
	alice  *auth.Principal
	bob    *auth.Principal
	nofeat *auth.Principal
	admin  *auth.Principal
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, f string }{{"FL", lists.Feature}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.f}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte(`{}`)}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFL"}, {"bob", "PFL"}, {"dave", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
			if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "d-" + u.id, AccountID: u.id, Name: u.id + ".example", Kind: store.DomainPrimary, DocRoot: "public_html"}); err != nil {
				return err
			}
		}
		if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "d-alias", AccountID: "alice", Name: "alias.example", Kind: store.DomainAlias, ParentID: "d-alice"}); err != nil {
			return err
		}
		if err := store.InsertMailbox(ctx, tx, &store.Mailbox{ID: "mb1", DomainID: "d-alice", LocalPart: "sales", PasswordHash: "x", CanLogin: true, CanReceive: true}); err != nil {
			return err
		}
		return store.InsertForwarder(ctx, tx, &store.Forwarder{ID: "fw1", DomainID: "d-alice", LocalPart: "info", Destinations: []string{"a@b.example"}})
	})
	if err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "mailman-rest")
	if err := os.WriteFile(secret, []byte("restadmin:secretpw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &env{db: db, mm: newFake(), agent: agentrpc.NewFake(), secret: secret}
	e.srv = httptest.NewServer(e.mm)
	t.Cleanup(e.srv.Close)
	mm := lists.NewMailman()
	mm.Base, mm.SecretFile = e.srv.URL+"/3.1", secret
	rec := audit.NewRecorder(db)
	e.svc = lists.NewService(db, rec, plans.NewService(db, rec), e.agent, mm)
	pr := func(role, id, account string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: id, Role: role, AccountID: account}, Session: &store.Session{}}
	}
	e.alice, e.bob, e.nofeat, e.admin = pr(store.RoleUser, "LA", "alice"), pr(store.RoleUser, "LB", "bob"), pr(store.RoleUser, "LD", "dave"), pr(store.RoleAdmin, "A", "")
	return e
}

func (e *env) make(t *testing.T, name string) *lists.List {
	t.Helper()
	l, err := e.svc.Create(ctx, client, e.alice, "alice", lists.Input{Name: name, Domain: "alice.example", Owner: "boss@alice.example", Description: "News"})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *env) audits(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = ?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateListAndOverview(t *testing.T) {
	e := newEnv(t)
	o, err := e.svc.Overview(ctx, e.alice, "alice")
	if err != nil || !o.Available || len(o.Lists) != 0 || !slices.Equal(o.Domains, []string{"alice.example"}) {
		t.Fatalf("%+v %v", o, err)
	}
	l := e.make(t, "news")
	if l.Address != "news@alice.example" || l.Description != "News" || l.Subscription != "confirm" || l.Posting != "members" || !slices.Equal(l.Owners, []string{"boss@alice.example"}) {
		t.Errorf("%+v", l)
	}
	if !e.mm.domains["alice.example"] || e.mm.lists["news@alice.example"] == nil {
		t.Error("Mailman has no domain or list")
	}
	if !slices.Contains(e.agent.Calls(), "ServiceAction mta reload") && !strings.Contains(strings.Join(e.agent.Calls(), "|"), "mta") {
		t.Errorf("Postfix was not told: %v", e.agent.Calls())
	}
	if e.audits(t, "list.create") != 1 {
		t.Error("not audited")
	}
	o, _ = e.svc.Overview(ctx, e.alice, "alice")
	if len(o.Lists) != 1 || o.Lists[0].ID != l.ID {
		t.Errorf("%+v", o)
	}
	for _, login := range e.mm.logins {
		if login != "restadmin:secretpw" {
			t.Errorf("the REST login was %q", login)
		}
	}
}

func TestCreateRefusals(t *testing.T) {
	e := newEnv(t)
	in := func(name, domain, owner string) lists.Input {
		return lists.Input{Name: name, Domain: domain, Owner: owner}
	}
	var ve *validate.Error
	for what, i := range map[string]lists.Input{
		"upper case, spaces":  in("My List", "alice.example", "o@alice.example"),
		"leading dash":        in("-x", "alice.example", "o@alice.example"),
		"a Mailman ending":    in("news-owner", "alice.example", "o@alice.example"),
		"request":             in("x-request", "alice.example", "o@alice.example"),
		"postmaster":          in("postmaster", "alice.example", "o@alice.example"),
		"someone's domain":    in("news", "bob.example", "o@alice.example"),
		"an alias domain":     in("news", "alias.example", "o@alice.example"),
		"a domain not theirs": in("news", "nowhere.example", "o@alice.example"),
		"no owner":            in("news", "alice.example", ""),
		"a bad owner":         in("news", "alice.example", "not an address"),
	} {
		if _, err := e.svc.Create(ctx, client, e.alice, "alice", i); !errors.As(err, &ve) {
			t.Errorf("%s: %v", what, err)
		}
	}
	var c *apperr.Conflict
	for what, name := range map[string]string{"a mailbox": "sales", "a forwarder": "info"} {
		if _, err := e.svc.Create(ctx, client, e.alice, "alice", in(name, "alice.example", "o@alice.example")); !errors.As(err, &c) || c.Code != "address_taken" {
			t.Errorf("%s: %v", what, err)
		}
	}
	e.make(t, "news")
	if _, err := e.svc.Create(ctx, client, e.alice, "alice", in("news", "alice.example", "o@alice.example")); !errors.As(err, &c) || c.Code != "name_taken" {
		t.Errorf("a list twice: %v", err)
	}
	if len(e.mm.lists) != 1 {
		t.Errorf("a refused list reached Mailman: %v", e.mm.lists)
	}
	// Mailman refuses: nothing is kept.
	e.mm.refuse = "/lists"
	if _, err := e.svc.Create(ctx, client, e.alice, "alice", in("other", "alice.example", "o@alice.example")); !errors.As(err, &c) || c.Code != "mailman_refused" {
		t.Errorf("Mailman refuses: %v", err)
	}
	if ls, _ := e.db.AccountMailingLists(ctx, "alice"); len(ls) != 1 {
		t.Errorf("a record stayed: %v", ls)
	}
	e.mm.refuse = ""
	// The limit.
	for i := 1; i < lists.MaxLists; i++ {
		e.make(t, "l"+strings.Repeat("x", i))
	}
	if _, err := e.svc.Create(ctx, client, e.alice, "alice", in("one-too-many", "alice.example", "o@alice.example")); !errors.As(err, &c) || c.Code != "limit_reached" {
		t.Errorf("the limit: %v", err)
	}
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	l := e.make(t, "news")
	if _, err := e.svc.Overview(ctx, e.bob, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another customer's account: %v", err)
	}
	if _, err := e.svc.Overview(ctx, e.nofeat, "dave"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a package without the feature: %v", err)
	}
	if _, err := e.svc.Overview(ctx, nil, "alice"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
	// Another account's list through one's own account id.
	if _, err := e.svc.Members(ctx, e.bob, "bob", l.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another account's list: %v", err)
	}
	if err := e.svc.Delete(ctx, client, e.bob, "bob", l.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting another account's list: %v", err)
	}
	if e.mm.lists["news@alice.example"] == nil {
		t.Error("another account deleted the list")
	}
	if _, err := e.svc.Overview(ctx, e.admin, "alice"); err != nil {
		t.Errorf("an admin: %v", err)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	l := e.make(t, "news")
	s := func(v string) *string { return &v }
	got, err := e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Subscription: s("moderate"), Posting: s("anyone"), Description: s("Open news")})
	if err != nil || got.Subscription != "moderate" || got.Posting != "anyone" || got.Description != "Open news" {
		t.Fatalf("%+v %v", got, err)
	}
	if cfg := e.mm.lists["news@alice.example"]; cfg["default_nonmember_action"] != "accept" || cfg["default_member_action"] != "defer" {
		t.Errorf("%v", cfg)
	}
	got, _ = e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Posting: s("moderated")})
	if got.Posting != "moderated" || got.Subscription != "moderate" {
		t.Errorf("a field left out changed: %+v", got)
	}
	got, _ = e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Posting: s("members")})
	if got.Posting != "members" || e.mm.lists["news@alice.example"]["default_nonmember_action"] != "reject" {
		t.Errorf("%+v %v", got, e.mm.lists["news@alice.example"])
	}
	var ve *validate.Error
	for _, p := range []lists.Patch{{Subscription: s("whenever")}, {Posting: s("nobody")}, {Description: s("two\nlines")}, {Description: s(strings.Repeat("x", 201))}} {
		if _, err := e.svc.Update(ctx, client, e.alice, "alice", l.ID, p); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", p, err)
		}
	}
	if e.audits(t, "list.update") != 3 {
		t.Errorf("updates audited: %d", e.audits(t, "list.update"))
	}
}

func TestMembers(t *testing.T) {
	e := newEnv(t)
	l := e.make(t, "news")
	for _, m := range []lists.MemberIn{{Email: "a@x.example", Name: "Ann"}, {Email: "b@x.example"}} {
		if err := e.svc.AddMember(ctx, client, e.alice, "alice", l.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := e.svc.Members(ctx, e.alice, "alice", l.ID)
	if err != nil || ms.Total != 2 || len(ms.Items) != 2 {
		t.Fatalf("%+v %v", ms, err)
	}
	var c *apperr.Conflict
	if err := e.svc.AddMember(ctx, client, e.alice, "alice", l.ID, lists.MemberIn{Email: "a@x.example"}); !errors.As(err, &c) || c.Code != "mailman_refused" {
		t.Errorf("a duplicate: %v", err)
	}
	var ve *validate.Error
	if err := e.svc.AddMember(ctx, client, e.alice, "alice", l.ID, lists.MemberIn{Email: "nonsense"}); !errors.As(err, &ve) {
		t.Errorf("a bad address: %v", err)
	}
	if err := e.svc.RemoveMember(ctx, client, e.alice, "alice", l.ID, "a@x.example"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemoveMember(ctx, client, e.alice, "alice", l.ID, "a@x.example"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("one that is gone: %v", err)
	}
	if got, _ := e.svc.Overview(ctx, e.alice, "alice"); got.Lists[0].Members != 1 {
		t.Errorf("member count %d", got.Lists[0].Members)
	}
	if e.audits(t, "list.member.add") != 2 || e.audits(t, "list.member.remove") != 1 {
		t.Error("members not audited")
	}
}

func TestDeleteAndPurge(t *testing.T) {
	e := newEnv(t)
	l1, l2 := e.make(t, "one"), e.make(t, "two")
	if err := e.svc.Delete(ctx, client, e.alice, "alice", l1.ID); err != nil {
		t.Fatal(err)
	}
	if e.mm.lists["one@alice.example"] != nil || e.mm.lists["two@alice.example"] == nil || !e.mm.domains["alice.example"] {
		t.Errorf("after one delete: %v %v", e.mm.lists, e.mm.domains)
	}
	// The account is terminated: its lists and the domain go, and a Mailman that is gone does not stop that.
	e.svc.PurgeAccount(ctx, "alice", "", "alice")
	if len(e.mm.lists) != 0 || e.mm.domains["alice.example"] {
		t.Errorf("after the purge: %v %v", e.mm.lists, e.mm.domains)
	}
	if ls, _ := e.db.AccountMailingLists(ctx, "alice"); len(ls) != 0 {
		t.Errorf("records stay: %v", ls)
	}
	_ = l2
	e2 := newEnv(t)
	e2.make(t, "x")
	e2.srv.Close()
	e2.svc.PurgeAccount(ctx, "alice", "", "alice")
	if ls, _ := e2.db.AccountMailingLists(ctx, "alice"); len(ls) != 0 {
		t.Errorf("a list record outlives the account when Mailman is down: %v", ls)
	}
}

func TestUnavailable(t *testing.T) {
	e := newEnv(t)
	e.srv.Close()
	o, err := e.svc.Overview(ctx, e.alice, "alice")
	if err != nil || o.Available || o.Reason == "" {
		t.Fatalf("%+v %v", o, err)
	}
	var c *apperr.Conflict
	if _, err := e.svc.Create(ctx, client, e.alice, "alice", lists.Input{Name: "news", Domain: "alice.example", Owner: "o@alice.example"}); !errors.As(err, &c) || c.Code != "lists_unavailable" {
		t.Errorf("create: %v", err)
	}
	if ls, _ := e.db.AccountMailingLists(ctx, "alice"); len(ls) != 0 {
		t.Errorf("a record stayed: %v", ls)
	}
	// No secret file: not installed.
	mm := lists.NewMailman()
	mm.SecretFile = filepath.Join(t.TempDir(), "none")
	if err := mm.Ping(ctx); !errors.Is(err, lists.ErrUnavailable) {
		t.Errorf("no secret: %v", err)
	}
}

// An account on a node has its lists in the node's Mailman (ADR-0164), reached through the node's agent: the panel's client goes through the tunnel
// with no password of its own (the node's agent signs in there; here the stand-in does), and this server's Mailman is never asked.
func TestListsOfAnAccountOnANode(t *testing.T) {
	e := newEnv(t)
	if _, err := e.db.W.ExecContext(ctx, `INSERT INTO nodes (id, name, address, public_ip, status, detail, version, hostname, created_at) VALUES ('n1', 'N1', 'n1:2444', '', 'online', '', '', 'n1.example', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE accounts SET node_id = 'n1' WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	node := newFake()
	e.agent.SetHelper(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "the panel sent a password", 400)
			return
		}
		r.SetBasicAuth("restadmin", "secretpw") // what the node's agent adds from its own file
		node.ServeHTTP(w, r)
	}))
	ov, err := e.svc.Overview(ctx, e.alice, "alice")
	if err != nil || !ov.Available {
		t.Fatalf("the overview of an account on a node: %+v %v", ov, err)
	}
	l := e.make(t, "news")
	if l.Address != "news@alice.example" || node.lists["news@alice.example"] == nil || e.mm.lists["news@alice.example"] != nil {
		t.Fatalf("the list is on the node's Mailman, not here: %+v node=%v here=%v", l, node.lists, e.mm.lists)
	}
	if node.lists["news@alice.example"]["archive_policy"] != "never" {
		t.Fatalf("archive policy on the node: %v", node.lists["news@alice.example"])
	}
	if err := e.svc.AddMember(ctx, client, e.alice, "alice", l.ID, lists.MemberIn{Email: "m@example.org"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := node.members["news@alice.example"]["m@example.org"]; !ok {
		t.Fatal("the member went elsewhere")
	}
	if _, err := e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Posting: ptr("anyone")}); err != nil || node.lists["news@alice.example"]["default_nonmember_action"] != "accept" {
		t.Fatalf("a change on the node: %v %v", err, node.lists["news@alice.example"])
	}
	e.svc.PurgeAccount(ctx, "alice", "n1", "alice")
	if len(node.lists) != 0 || node.domains["alice.example"] {
		t.Fatalf("a terminated account's lists stay on the node: %v", node.lists)
	}
	if len(e.mm.calls) != 0 {
		t.Fatalf("this server's Mailman was asked: %v", e.mm.calls)
	}
}

// Moving an account to a node takes its lists along (ADR-0165): made in the node's Mailman with their settings, owners and subscribers; finish removes
// them from this server, undo from the node.
func TestListsMoveWithTheAccount(t *testing.T) {
	e := newEnv(t)
	node := newFake()
	e.svc.NodeMailman = func(_, _ string) *lists.Mailman {
		mm := lists.NewMailman()
		srv := httptest.NewServer(node)
		t.Cleanup(srv.Close)
		mm.Base, mm.SecretFile = srv.URL+"/3.1", e.secret
		return mm
	}
	l := e.make(t, "news")
	if err := e.svc.AddMember(ctx, client, e.alice, "alice", l.ID, lists.MemberIn{Email: "m1@example.org", Name: "M One"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Posting: ptr("anyone"), Archive: ptr("private")}); err != nil {
		t.Fatal(err)
	}
	a, err := e.db.AccountByID(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	finish, _, err := e.svc.MoveAccount(ctx, a, "", "n1")
	if err != nil {
		t.Fatal(err)
	}
	got := node.lists["news@alice.example"]
	if got == nil || got["default_nonmember_action"] != "accept" || got["archive_policy"] != "private" || got["description"] != "News" {
		t.Fatalf("the list on the node: %v", got)
	}
	if node.members["news@alice.example"]["m1@example.org"] != "M One" || len(node.owners["news@alice.example"]) != 1 {
		t.Fatalf("its people on the node: %v %v", node.members, node.owners)
	}
	if e.mm.lists["news@alice.example"] == nil {
		t.Fatal("removed from this server before the move was done")
	}
	finish()
	if e.mm.lists["news@alice.example"] != nil || e.mm.domains["alice.example"] {
		t.Fatalf("still on this server after the move: %v %v", e.mm.lists, e.mm.domains)
	}
	// a move back that fails later is undone on the side it made the lists
	if _, err := e.db.W.ExecContext(ctx, `UPDATE accounts SET node_id = 'n1' WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	_, undo, err := e.svc.MoveAccount(ctx, a, "n1", "")
	if err != nil || e.mm.lists["news@alice.example"] == nil {
		t.Fatalf("made back here: %v %v", err, e.mm.lists)
	}
	undo()
	if e.mm.lists["news@alice.example"] != nil {
		t.Fatal("undo left the list here")
	}
}
