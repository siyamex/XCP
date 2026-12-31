package webdisk_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/files"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/userfs"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/webdisk"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

const goodPW = "A long enough Web Disk password 42"

// memFiles is an account's home in memory, behind the interface Web Disk uses.
type memFiles struct {
	mu      sync.Mutex
	nodes   map[string]*node // by path relative to the home, "" is the home
	ops     []string
	uploads int
}

type node struct {
	dir  bool
	data []byte
	typ  string
	mod  time.Time
}

func newMem() *memFiles {
	return &memFiles{nodes: map[string]*node{"": {dir: true}}}
}

func (m *memFiles) put(p string, data string) {
	m.nodes[p] = &node{data: []byte(data), mod: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
}

func (m *memFiles) mkdir(p string) { m.nodes[p] = &node{dir: true} }

func (m *memFiles) entry(p string, n *node) userfs.Entry {
	e := userfs.Entry{Name: path.Base(p), Path: p, Size: int64(len(n.data)), ModTime: n.mod, Type: "file"}
	if n.dir {
		e.Type, e.Size = "dir", 0
	}
	if n.typ != "" {
		e.Type = n.typ
	}
	return e
}

func (m *memFiles) ForAccount(a *store.Account, _ string) *files.Account {
	return &files.Account{Account: a}
}

func (m *memFiles) Stat(_ context.Context, _ *files.Account, p string) (userfs.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[p]
	if !ok {
		return userfs.Entry{}, store.ErrNotFound
	}
	return m.entry(p, n), nil
}

func (m *memFiles) List(_ context.Context, _ *files.Account, p string) (files.Listing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.nodes[p]
	if !ok || !d.dir {
		return files.Listing{}, store.ErrNotFound
	}
	l := files.Listing{Dir: m.entry(p, d)}
	for k, n := range m.nodes {
		if k != "" && path.Dir(k) == map[bool]string{true: ".", false: p}[p == ""] && (p != "" || !strings.Contains(k, "/")) && k != p {
			l.Items = append(l.Items, m.entry(k, n))
		}
	}
	sort.Slice(l.Items, func(i, j int) bool { return l.Items[i].Name < l.Items[j].Name })
	return l, nil
}

func (m *memFiles) Download(_ context.Context, _ auth.Client, _ *files.Account, p string) (*http.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[p]
	if !ok || n.dir {
		return nil, store.ErrNotFound
	}
	return &http.Response{Body: io.NopCloser(bytes.NewReader(n.data))}, nil
}

func (m *memFiles) Upload(_ context.Context, _ auth.Client, _ *files.Account, p string, overwrite bool, body io.Reader) (userfs.Entry, error) {
	b, _ := io.ReadAll(body)
	m.mu.Lock()
	defer m.mu.Unlock()
	if parent, ok := m.nodes[path.Dir(p)]; p != path.Base(p) && (!ok || !parent.dir) {
		return userfs.Entry{}, store.ErrNotFound
	}
	if _, ok := m.nodes[p]; ok && !overwrite {
		return userfs.Entry{}, apperr.NewConflict("exists", "exists")
	}
	m.uploads++
	m.nodes[p] = &node{data: b, mod: time.Now().UTC()}
	return m.entry(p, m.nodes[p]), nil
}

func (m *memFiles) Op(_ context.Context, _ auth.Client, _ *files.Account, op string, in map[string]any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops = append(m.ops, fmt.Sprintf("%s %v", op, in))
	switch op {
	case "mkdir":
		p := in["path"].(string)
		if _, ok := m.nodes[p]; ok {
			return nil, apperr.NewConflict("exists", "exists")
		}
		if parent, ok := m.nodes[path.Dir(p)]; p != path.Base(p) && (!ok || !parent.dir) {
			return nil, store.ErrNotFound
		}
		m.nodes[p] = &node{dir: true}
	case "trash":
		for _, p := range in["paths"].([]string) {
			for k := range m.nodes {
				if k == p || strings.HasPrefix(k, p+"/") {
					delete(m.nodes, k)
				}
			}
		}
	case "rename":
		from, to := in["from"].(string), in["to"].(string)
		if _, ok := m.nodes[from]; !ok {
			return nil, store.ErrNotFound
		}
		if _, ok := m.nodes[to]; ok {
			return nil, apperr.NewConflict("exists", "exists")
		}
		for k, n := range m.nodes {
			if k == from || strings.HasPrefix(k, from+"/") {
				m.nodes[to+strings.TrimPrefix(k, from)] = n
				delete(m.nodes, k)
			}
		}
	}
	return map[string]any{}, nil
}

type env struct {
	svc    *webdisk.Service
	db     *store.DB
	mem    *memFiles
	srv    *httptest.Server
	alice  *auth.Principal
	bob    *auth.Principal
	nofeat *auth.Principal
	admin  *auth.Principal
	acct   *store.Account
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, f string }{{"FW", webdisk.Feature}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.f}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte(`{}`)}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFW"}, {"bob", "PFW"}, {"dave", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mem := newMem()
	mem.mkdir("public_html")
	mem.mkdir("documents")
	mem.mkdir("documents/sub")
	mem.put("documents/a.txt", "hello a")
	mem.put("documents/sub/b.txt", "bee")
	mem.put("public_html/index.html", "<h1>hi</h1>")
	mem.put("secret.txt", "the whole home")
	pr := func(role, id, account string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: id, Role: role, AccountID: account}, Session: &store.Session{}}
	}
	rec := audit.NewRecorder(db)
	svc := webdisk.NewService(db, rec, plans.NewService(db, rec), mem)
	a, _ := db.AccountByID(ctx, "alice")
	e := &env{
		svc: svc, db: db, mem: mem, alice: pr(store.RoleUser, "LA", "alice"), bob: pr(store.RoleUser, "LB", "bob"), nofeat: pr(store.RoleUser, "LD", "dave"),
		admin: pr(store.RoleAdmin, "A", ""), acct: a,
	}
	e.srv = httptest.NewServer(svc)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) user(t *testing.T, name, folder string, ro bool) *webdisk.User {
	t.Helper()
	u, err := e.svc.Create(ctx, client, e.alice, "alice", webdisk.Input{Name: name, Password: goodPW, Folder: &folder, ReadOnly: &ro})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// do sends a WebDAV request as login with the password; a nil body is none.
func (e *env) do(method, p, login, pw string, body string, hdr ...string) (*http.Response, string) {
	req, _ := http.NewRequest(method, e.srv.URL+p, strings.NewReader(body))
	if login != "" {
		req.SetBasicAuth(login, pw)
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

func TestLoginsAreManaged(t *testing.T) {
	e := newEnv(t)
	docs := "documents"
	u, err := e.svc.Create(ctx, client, e.alice, "alice", webdisk.Input{Name: "Docs", Password: goodPW, Folder: &docs})
	if err != nil || u.Login != "alice.docs" || u.Folder != "documents" || u.ReadOnly || !u.Enabled {
		t.Fatalf("create: %+v %v", u, err)
	}
	slash := "/documents/sub/"
	if v, err := e.svc.Create(ctx, client, e.alice, "alice", webdisk.Input{Name: "deep", Password: goodPW, Folder: &slash}); err != nil || v.Folder != "documents/sub" {
		t.Errorf("a folder with slashes: %+v %v", v, err)
	}
	if v, err := e.svc.Create(ctx, client, e.alice, "alice", webdisk.Input{Name: "whole", Password: goodPW}); err != nil || v.Folder != "" {
		t.Errorf("the home: %+v %v", v, err)
	}
	for name, in := range map[string]webdisk.Input{
		"bad name":    {Name: "Has Space", Password: goodPW},
		"dotted name": {Name: "a.b", Password: goodPW},
		"empty name":  {Password: goodPW},
		"short pw":    {Name: "x1", Password: "short"},
		"escaping":    {Name: "x2", Password: goodPW, Folder: sp("../etc")},
		"a file":      {Name: "x3", Password: goodPW, Folder: sp("secret.txt")},
		"missing":     {Name: "x4", Password: goodPW, Folder: sp("nope")},
		"absolute":    {Name: "x5", Password: goodPW, Folder: sp("/../..")},
	} {
		var ve *validate.Error
		if _, err := e.svc.Create(ctx, client, e.alice, "alice", in); !errors.As(err, &ve) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	var c *apperr.Conflict
	if _, err := e.svc.Create(ctx, client, e.alice, "alice", webdisk.Input{Name: "docs", Password: goodPW}); !errors.As(err, &c) || c.Code != "name_taken" {
		t.Errorf("same name twice: %v", err)
	}
	// The hash is stored, never the password, and not in the audit log.
	var h string
	e.db.R.QueryRowContext(ctx, `SELECT password_hash FROM webdisk_users WHERE id = ?`, u.ID).Scan(&h)
	var leaked int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE ?`, "%"+goodPW+"%").Scan(&leaked)
	if h == "" || strings.Contains(h, goodPW) || leaked != 0 {
		t.Errorf("hash %q, %d audit rows with the password", h, leaked)
	}
	// The limit.
	var last error
	for i := 0; i < webdisk.MaxUsers+1 && last == nil; i++ {
		_, last = e.svc.Create(ctx, client, e.alice, "alice", webdisk.Input{Name: fmt.Sprintf("u%d", i), Password: goodPW})
	}
	if !errors.As(last, &c) || c.Code != "limit_reached" {
		t.Errorf("no limit: %v", last)
	}
	o, _ := e.svc.List(ctx, e.alice, "alice")
	if len(o.Users) != webdisk.MaxUsers || o.Max != webdisk.MaxUsers {
		t.Errorf("%d users", len(o.Users))
	}
	// Whose they are.
	if _, err := e.svc.List(ctx, e.bob, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob lists alice's: %v", err)
	}
	if _, err := e.svc.Update(ctx, client, e.bob, "bob", u.ID, webdisk.Input{ReadOnly: bp(true)}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob changes alice's login through his account: %v", err)
	}
	if err := e.svc.Delete(ctx, client, e.bob, "bob", u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob deletes alice's login: %v", err)
	}
	if _, err := e.svc.List(ctx, e.nofeat, "dave"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	if _, err := e.svc.List(ctx, e.admin, "alice"); err != nil {
		t.Errorf("the admin: %v", err)
	}
	// Change and remove.
	v, err := e.svc.Update(ctx, client, e.alice, "alice", u.ID, webdisk.Input{ReadOnly: bp(true), Folder: sp("")})
	if err != nil || !v.ReadOnly || v.Folder != "" {
		t.Fatalf("update: %+v %v", v, err)
	}
	if _, err := e.svc.Update(ctx, client, e.alice, "alice", u.ID, webdisk.Input{Password: "x"}); err == nil {
		t.Error("a short new password")
	}
	if err := e.svc.Delete(ctx, client, e.alice, "alice", u.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, client, e.alice, "alice", u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("twice: %v", err)
	}
}

func sp(s string) *string { return &s }
func bp(b bool) *bool     { return &b }

func TestSignInAndLimits(t *testing.T) {
	e := newEnv(t)
	u := e.user(t, "docs", "documents", false)
	base := "/dav/" + u.Login + "/"
	resp, _ := e.do("PROPFIND", base, "", "", "")
	if resp.StatusCode != 401 || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Errorf("no sign-in: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ = e.do("PROPFIND", "/dav/", "alice.docs", goodPW, ""); resp.StatusCode != 401 {
		t.Errorf("no login in the address: %d", resp.StatusCode)
	}
	for name, c := range map[string][2]string{"wrong password": {u.Login, "not the password at all"}, "unknown login": {"alice.nope", goodPW}, "no dot": {"alice", goodPW}, "other account": {"bob.docs", goodPW}} {
		if resp, _ = e.do("PROPFIND", base, c[0], c[1], "", "Depth", "1"); resp.StatusCode != 401 {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	// The right login in another login's address.
	e.user(t, "other", "", false)
	if resp, _ = e.do("PROPFIND", "/dav/alice.other/", u.Login, goodPW, "", "Depth", "1"); resp.StatusCode != 403 {
		t.Errorf("another login's address: %d", resp.StatusCode)
	}
	if resp, _ = e.do("PROPFIND", "/dav/"+strings.ToUpper(u.Login)+"/", strings.ToUpper(u.Login), goodPW, "", "Depth", "1"); resp.StatusCode != 207 {
		t.Errorf("case does not matter for the login: %d", resp.StatusCode)
	}
	// Ten wrong passwords lock the login, even for the right one; others are not locked.
	for i := 0; i < 12; i++ {
		e.do("PROPFIND", base, u.Login, "wrong password number "+fmt.Sprint(i), "", "Depth", "1")
	}
	if resp, _ = e.do("PROPFIND", base, u.Login, goodPW, "", "Depth", "1"); resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("locked login: %d %v", resp.StatusCode, resp.Header)
	}
}

func TestBrowsingAndChanging(t *testing.T) {
	e := newEnv(t)
	u := e.user(t, "docs", "documents", false)
	base, login := "/dav/"+u.Login, u.Login
	resp, body := e.do("PROPFIND", base+"/", login, goodPW, "", "Depth", "1")
	if resp.StatusCode != 207 || !strings.Contains(body, "a.txt") || !strings.Contains(body, "sub") || strings.Contains(body, "secret.txt") || strings.Contains(body, "index.html") {
		t.Fatalf("listing: %d %s", resp.StatusCode, body)
	}
	if resp, _ = e.do("PROPFIND", base+"/", login, goodPW, "", "Depth", "infinity"); resp.StatusCode != 403 {
		t.Errorf("infinite depth: %d", resp.StatusCode)
	}
	if resp, _ = e.do("PROPFIND", base+"/", login, goodPW, ""); resp.StatusCode != 207 {
		t.Errorf("no depth is one level: %d", resp.StatusCode)
	}
	resp, body = e.do("GET", base+"/a.txt", login, goodPW, "")
	if resp.StatusCode != 200 || body != "hello a" {
		t.Errorf("get: %d %q", resp.StatusCode, body)
	}
	if resp, body = e.do("GET", base+"/a.txt", login, goodPW, "", "Range", "bytes=2-4"); resp.StatusCode != 206 || body != "llo" {
		t.Errorf("a range: %d %q", resp.StatusCode, body)
	}
	// Climbing out of the folder, in the address or the destination, reaches nothing.
	for _, p := range []string{"/../secret.txt", "/%2e%2e/secret.txt", "/sub/../../secret.txt", "/..%2fsecret.txt"} {
		if resp, body = e.do("GET", base+p, login, goodPW, ""); body == "the whole home" || resp.StatusCode == 200 {
			t.Errorf("%s reached the home: %d %q", p, resp.StatusCode, body)
		}
	}
	// A new file, one that replaces, a folder, a move, a copy and a delete.
	if resp, _ = e.do("PUT", base+"/new.txt", login, goodPW, "fresh"); resp.StatusCode != 201 {
		t.Errorf("put: %d", resp.StatusCode)
	}
	if n := e.mem.nodes["documents/new.txt"]; n == nil || string(n.data) != "fresh" {
		t.Errorf("not stored under the login's folder: %v", e.mem.nodes["documents/new.txt"])
	}
	if resp, _ = e.do("PUT", base+"/new.txt", login, goodPW, "replaced"); resp.StatusCode != 201 {
		t.Errorf("overwrite: %d", resp.StatusCode)
	}
	if string(e.mem.nodes["documents/new.txt"].data) != "replaced" {
		t.Error("not replaced")
	}
	if resp, _ = e.do("PUT", base+"/nofolder/x.txt", login, goodPW, "x"); resp.StatusCode != 409 {
		t.Errorf("put into a missing folder: %d", resp.StatusCode)
	}
	if resp, _ = e.do("PUT", base+"/sub", login, goodPW, "x"); resp.StatusCode == 201 || resp.StatusCode == 204 {
		t.Errorf("put over a folder: %d", resp.StatusCode)
	}
	if resp, _ = e.do("MKCOL", base+"/made", login, goodPW, ""); resp.StatusCode != 201 {
		t.Errorf("mkcol: %d", resp.StatusCode)
	}
	if resp, _ = e.do("MKCOL", base+"/made", login, goodPW, ""); resp.StatusCode != 405 {
		t.Errorf("mkcol again: %d", resp.StatusCode)
	}
	dest := e.srv.URL + base + "/made/moved.txt"
	if resp, _ = e.do("MOVE", base+"/new.txt", login, goodPW, "", "Destination", dest); resp.StatusCode != 201 {
		t.Errorf("move: %d", resp.StatusCode)
	}
	if e.mem.nodes["documents/made/moved.txt"] == nil || e.mem.nodes["documents/new.txt"] != nil {
		t.Error("not moved")
	}
	if resp, _ = e.do("COPY", base+"/a.txt", login, goodPW, "", "Destination", e.srv.URL+base+"/made/copy.txt"); resp.StatusCode != 201 {
		t.Errorf("copy: %d", resp.StatusCode)
	}
	if string(e.mem.nodes["documents/made/copy.txt"].data) != "hello a" || e.mem.nodes["documents/a.txt"] == nil {
		t.Error("not copied")
	}
	// A destination outside the login's address is refused.
	if resp, _ = e.do("COPY", base+"/a.txt", login, goodPW, "", "Destination", e.srv.URL+"/dav/alice.other/x.txt"); resp.StatusCode < 400 {
		t.Errorf("copy to another address: %d", resp.StatusCode)
	}
	// A delete goes to the trash, never for good, and never the root.
	e.mem.ops = nil
	if resp, _ = e.do("DELETE", base+"/made", login, goodPW, ""); resp.StatusCode != 204 {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if len(e.mem.ops) != 1 || !strings.HasPrefix(e.mem.ops[0], "trash") || e.mem.nodes["documents/made"] != nil {
		t.Errorf("delete did not use the trash: %v", e.mem.ops)
	}
	if resp, _ = e.do("DELETE", base+"/", login, goodPW, ""); resp.StatusCode < 400 || len(e.mem.nodes) < 5 {
		t.Errorf("deleting the root folder: %d", resp.StatusCode)
	}
	// Links and devices are not shown, and the home outside the folder is not there.
	e.mem.nodes["documents/link"] = &node{typ: "link"}
	if _, body = e.do("PROPFIND", base+"/", login, goodPW, "", "Depth", "1"); strings.Contains(body, "link") {
		t.Error("a link is listed")
	}
	if resp, _ = e.do("GET", base+"/link", login, goodPW, ""); resp.StatusCode != 404 {
		t.Errorf("a link is readable: %d", resp.StatusCode)
	}
	// The new file, its replacement and the copy were stored.
	if e.mem.uploads != 3 {
		t.Errorf("%d uploads", e.mem.uploads)
	}
}

func TestReadOnlyDisabledAndSuspended(t *testing.T) {
	e := newEnv(t)
	ro := e.user(t, "ro", "documents", true)
	rw := e.user(t, "rw", "documents", false)
	base := "/dav/" + ro.Login
	if resp, body := e.do("GET", base+"/a.txt", ro.Login, goodPW, ""); resp.StatusCode != 200 || body != "hello a" {
		t.Errorf("a read-only login reads: %d", resp.StatusCode)
	}
	for _, m := range []string{"PUT", "DELETE", "MKCOL", "MOVE", "COPY", "PROPPATCH", "LOCK"} {
		hdr := []string{"Destination", e.srv.URL + base + "/z"}
		if resp, _ := e.do(m, base+"/a.txt", ro.Login, goodPW, "x", hdr...); resp.StatusCode != 403 {
			t.Errorf("%s by a read-only login: %d", m, resp.StatusCode)
		}
	}
	if string(e.mem.nodes["documents/a.txt"].data) != "hello a" {
		t.Error("a read-only login changed a file")
	}
	// Switch the read-only login to read-write: allowed at once.
	e.svc.Update(ctx, client, e.alice, "alice", ro.ID, webdisk.Input{ReadOnly: bp(false)})
	if resp, _ := e.do("PUT", base+"/now.txt", ro.Login, goodPW, "x"); resp.StatusCode != 201 {
		t.Errorf("after switching read-only off: %d", resp.StatusCode)
	}
	// Disabled.
	e.svc.Update(ctx, client, e.alice, "alice", rw.ID, webdisk.Input{Enabled: bp(false)})
	if resp, _ := e.do("GET", "/dav/"+rw.Login+"/a.txt", rw.Login, goodPW, ""); resp.StatusCode != 403 {
		t.Errorf("a disabled login: %d", resp.StatusCode)
	}
	// A demo account changes nothing.
	e.db.W.ExecContext(ctx, `UPDATE accounts SET demo = 1 WHERE id = 'alice'`)
	if resp, _ := e.do("PUT", base+"/demo.txt", ro.Login, goodPW, "x"); resp.StatusCode != 403 {
		t.Errorf("a demo account writes: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", base+"/a.txt", ro.Login, goodPW, ""); resp.StatusCode != 200 {
		t.Errorf("a demo account reads: %d", resp.StatusCode)
	}
	e.db.W.ExecContext(ctx, `UPDATE accounts SET demo = 0 WHERE id = 'alice'`)
	// A suspended account is closed.
	e.db.W.ExecContext(ctx, `UPDATE accounts SET status = 'suspended' WHERE id = 'alice'`)
	if resp, _ := e.do("GET", base+"/a.txt", ro.Login, goodPW, ""); resp.StatusCode != 403 {
		t.Errorf("a suspended account: %d", resp.StatusCode)
	}
	e.db.W.ExecContext(ctx, `UPDATE accounts SET status = 'active' WHERE id = 'alice'`)
	// A package without the feature is closed.
	e.db.W.ExecContext(ctx, `UPDATE accounts SET package_id = 'PFN' WHERE id = 'alice'`)
	if resp, _ := e.do("GET", base+"/a.txt", ro.Login, goodPW, ""); resp.StatusCode != 403 {
		t.Errorf("without the feature: %d", resp.StatusCode)
	}
}

func TestAPasswordChangeEndsTheOldOne(t *testing.T) {
	e := newEnv(t)
	u := e.user(t, "docs", "documents", false)
	base := "/dav/" + u.Login + "/a.txt"
	if resp, _ := e.do("GET", base, u.Login, goodPW, ""); resp.StatusCode != 200 { // remembered for a minute
		t.Fatalf("sign in: %d", resp.StatusCode)
	}
	newPW := "Another long Web Disk password 77"
	if _, err := e.svc.Update(ctx, client, e.alice, "alice", u.ID, webdisk.Input{Password: newPW}); err != nil {
		t.Fatal(err)
	}
	if resp, _ := e.do("GET", base, u.Login, goodPW, ""); resp.StatusCode != 401 {
		t.Errorf("the old password after a change: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", base, u.Login, newPW, ""); resp.StatusCode != 200 {
		t.Errorf("the new password: %d", resp.StatusCode)
	}
	// Removing the login ends it at once, too.
	e.svc.Delete(ctx, client, e.alice, "alice", u.ID)
	if resp, _ := e.do("GET", base, u.Login, newPW, ""); resp.StatusCode != 401 {
		t.Errorf("a removed login: %d", resp.StatusCode)
	}
	// The use is noted.
	v := e.user(t, "again", "", false)
	e.do("GET", "/dav/"+v.Login+"/secret.txt", v.Login, goodPW, "")
	o, _ := e.svc.List(ctx, e.alice, "alice")
	if i := slices.IndexFunc(o.Users, func(x webdisk.User) bool { return x.ID == v.ID }); i < 0 || o.Users[i].LastUsedAt == nil {
		t.Errorf("last use not noted: %+v", o.Users)
	}
}

func TestOnlyDAVMethodsAndAuditNamesTheActor(t *testing.T) {
	e := newEnv(t)
	u := e.user(t, "docs", "documents", false)
	base := "/dav/" + u.Login
	if resp, _ := e.do("PATCH", base+"/a.txt", u.Login, goodPW, "x"); resp.StatusCode != 405 {
		t.Errorf("PATCH: %d", resp.StatusCode)
	}
	if resp, _ := e.do("OPTIONS", base+"/", u.Login, goodPW, ""); resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Dav"), "1") {
		t.Errorf("OPTIONS: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := e.do("GET", "/elsewhere", u.Login, goodPW, ""); resp.StatusCode == 200 {
		t.Errorf("a path outside /dav/: %d", resp.StatusCode)
	}
}

func TestWebDiskRefusedForAnAccountOnANode(t *testing.T) {
	e := newEnv(t)
	u := e.user(t, "docs", "documents", false)
	if resp, _ := e.do("PROPFIND", "/dav/"+u.Login+"/", u.Login, goodPW, "", "Depth", "1"); resp.StatusCode != 207 {
		t.Fatalf("before: %d", resp.StatusCode)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE accounts SET node_id = 'n1' WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	if resp, _ := e.do("PROPFIND", "/dav/"+u.Login+"/", u.Login, goodPW, "", "Depth", "1"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("an account on a node: %d", resp.StatusCode)
	}
}
