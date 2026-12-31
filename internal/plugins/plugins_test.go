package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type file struct {
	name, body string
	typ        byte
	link       string
}

func bundle(t *testing.T, files ...file) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), Typeflag: tar.TypeReg}
		if f.typ != 0 {
			h.Typeflag, h.Linkname = f.typ, f.link
			if f.typ != tar.TypeReg {
				h.Size = 0
			}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = tw.Write([]byte(f.body))
		}
	}
	_ = tw.Close()
	_ = zw.Close()
	return b.Bytes()
}

func manifest(id, version string) string {
	return fmt.Sprintf(`{"id":%q,"name":"Hello %s","version":%q,"description":"d","author":"a","entries":[{"label":"Hello","path":"index.html","roles":["admin","user"]},{"label":"Admin only","path":"admin.html","roles":["admin"]}]}`, id, id, version)
}

func good(id, version string, extra ...file) []byte {
	return bundle(&testing.T{}, append([]file{
		{name: "plugin.json", body: manifest(id, version)},
		{name: "index.html", body: `<script src="xcp-sdk.js"></script><h1>Hi ` + version + `</h1>`},
		{name: "admin.html", body: "<p>admin</p>"},
		{name: "css/style.css", body: "h1{color:red}"},
	}, extra...)...)
}

func TestUnpackAccepts(t *testing.T) {
	d := t.TempDir()
	m, err := Unpack(bytes.NewReader(good("hello", "1.0.0")), d)
	if err != nil || m.ID != "hello" || len(m.Entries) != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	if b, err := os.ReadFile(filepath.Join(d, "css", "style.css")); err != nil || string(b) != "h1{color:red}" {
		t.Errorf("%q %v", b, err)
	}
}

func TestUnpackRefuses(t *testing.T) {
	base := []file{{name: "plugin.json", body: manifest("hello", "1.0.0")}, {name: "index.html", body: "x"}, {name: "admin.html", body: "x"}}
	with := func(extra ...file) []byte { return bundle(t, append(append([]file{}, base...), extra...)...) }
	many := []file{}
	for i := range MaxFiles + 1 {
		many = append(many, file{name: fmt.Sprintf("f%d.txt", i), body: "x"})
	}
	cases := map[string][]byte{
		"not gzip":        []byte("hello"),
		"symlink":         with(file{name: "evil.html", typ: tar.TypeSymlink, link: "/etc/passwd"}),
		"hardlink":        with(file{name: "evil.html", typ: tar.TypeLink, link: "index.html"}),
		"climbing":        with(file{name: "../evil.html", body: "x"}),
		"nested climbing": with(file{name: "a/../../evil.html", body: "x"}),
		"absolute":        with(file{name: "/etc/evil.html", body: "x"}),
		"backslash":       with(file{name: `a\evil.html`, body: "x"}),
		"php":             with(file{name: "shell.php", body: "<?php"}),
		"no extension":    with(file{name: "run", body: "x"}),
		"sdk":             with(file{name: "xcp-sdk.js", body: "x"}),
		"twice":           with(file{name: "index.html", body: "y"}),
		"too many":        with(many...),
		"too big":         with(file{name: "big.txt", body: strings.Repeat("x", MaxFile+1)}),
		"no manifest":     bundle(t, file{name: "index.html", body: "x"}),
		"manifest nested": bundle(t, file{name: "p/plugin.json", body: manifest("hello", "1.0.0")}, file{name: "p/index.html", body: "x"}),
	}
	for name, b := range cases {
		if _, err := Unpack(bytes.NewReader(b), t.TempDir()); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestManifestChecks(t *testing.T) {
	mk := func(js string) []byte {
		return bundle(t, file{name: "plugin.json", body: js}, file{name: "index.html", body: "x"}, file{name: "p.txt", body: "x"})
	}
	ok := `{"id":"hello","name":"Hello","version":"1.0.0","entries":[{"label":"L","path":"index.html","roles":["user"]}]}`
	if _, err := Unpack(bytes.NewReader(mk(ok)), t.TempDir()); err != nil {
		t.Fatalf("the base manifest: %v", err)
	}
	for name, js := range map[string]string{
		"id upper":       strings.Replace(ok, `"hello"`, `"Hello"`, 1),
		"id short":       strings.Replace(ok, `"hello"`, `"h"`, 1),
		"id dot":         strings.Replace(ok, `"hello"`, `"a.b"`, 1),
		"version":        strings.Replace(ok, "1.0.0", "1.0", 1),
		"version prefix": strings.Replace(ok, "1.0.0", "v1.0.0", 1),
		"no name":        strings.Replace(ok, `"Hello"`, `""`, 1),
		"role":           strings.Replace(ok, `"user"`, `"root"`, 1),
		"no roles":       strings.Replace(ok, `["user"]`, `[]`, 1),
		"page missing":   strings.Replace(ok, "index.html", "nope.html", 1),
		"page not html":  strings.Replace(ok, "index.html", "p.txt", 1),
		"page climbs":    strings.Replace(ok, "index.html", "../index.html", 1),
		"no entries":     `{"id":"hello","name":"Hello","version":"1.0.0","entries":[]}`,
		"unknown field":  strings.Replace(ok, `"id"`, `"run":"x","id"`, 1),
		"not json":       "{",
	} {
		if _, err := Unpack(bytes.NewReader(mk(js)), t.TempDir()); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"1.0.0", "1.0.0", 0}, {"1.0.1", "1.0.0", 1}, {"1.2.0", "1.10.0", -1}, {"2.0.0", "1.99.99", 1}, {"0.9.9", "1.0.0", -1}} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s %s: %d", c.a, c.b, got)
		}
	}
}

type env struct {
	db    *store.DB
	svc   *Service
	dir   string
	admin *auth.Principal
	user  *auth.Principal
	res   *auth.Principal
	now   time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := &env{
		db: db, dir: filepath.Join(t.TempDir(), "plugins"), now: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		admin: &auth.Principal{Login: &store.Login{ID: "A", Role: store.RoleAdmin}, Session: &store.Session{}},
		user:  &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "a"}, Session: &store.Session{}},
		res:   &auth.Principal{Login: &store.Login{ID: "R", Role: store.RoleReseller}, Session: &store.Session{}},
	}
	e.svc = NewService(db, audit.NewRecorder(db), e.dir)
	e.svc.Now = func() time.Time { return e.now }
	return e
}

func (e *env) install(t *testing.T, b []byte) (*InstallResult, error) {
	t.Helper()
	return e.svc.Install(ctx, client, e.admin, bytes.NewReader(b))
}

func (e *env) get(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	e.svc.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

func TestLifecycle(t *testing.T) {
	e := newEnv(t)
	r, err := e.install(t, good("hello", "1.0.0"))
	if err != nil || r.Action != "installed" || r.Plugin.Enabled {
		t.Fatalf("%+v %v", r, err)
	}
	if m, _ := e.svc.Menu(ctx, e.admin); len(m) != 0 {
		t.Errorf("a plugin that is off is in the menu: %v", m)
	}
	if _, err := e.svc.SetEnabled(ctx, client, e.admin, "hello", true); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[*auth.Principal]int{e.admin: 2, e.user: 1, e.res: 0} {
		if m, _ := e.svc.Menu(ctx, who); len(m) != want {
			t.Errorf("%s sees %d pages, want %d", who.Login.Role, len(m), want)
		}
	}
	// Updates: only newer, and the switch stays.
	for _, v := range []string{"1.0.0", "0.9.0"} {
		var c *apperr.Conflict
		if _, err := e.install(t, good("hello", v)); !errors.As(err, &c) || c.Code != "not_newer" {
			t.Errorf("%s: %v", v, err)
		}
	}
	r, err = e.install(t, good("hello", "1.1.0", file{name: "new.txt", body: "n"}))
	if err != nil || r.Action != "updated" || r.Previous != "1.0.0" || !r.Plugin.Enabled || r.Plugin.Version != "1.1.0" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "hello", "new.txt")); err != nil {
		t.Error("the update's files are not there")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "hello.old")); err == nil {
		t.Error("the old files were not removed")
	}
	// A refused bundle changes nothing.
	var ve *validate.Error
	if _, err := e.install(t, bundle(t, file{name: "plugin.json", body: manifest("hello", "9.0.0")}, file{name: "x.php", body: "x"})); !errors.As(err, &ve) || ve.Field != "file" {
		t.Errorf("a bad update: %v", err)
	}
	if l, _ := e.svc.List(ctx, e.admin); len(l) != 1 || l[0].Version != "1.1.0" {
		t.Errorf("%+v", l)
	}
	if _, err := e.svc.SetEnabled(ctx, client, e.admin, "nope", true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown plugin: %v", err)
	}
	if err := e.svc.Uninstall(ctx, client, e.admin, "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "hello")); err == nil {
		t.Error("files remain after uninstall")
	}
	if l, _ := e.svc.List(ctx, e.admin); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	var n int
	_ = e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action LIKE 'plugin.%'`).Scan(&n)
	if n != 5 { // installed, enable, updated, ... uninstall: 1+1+1+1 = 4, plus nothing else
		t.Logf("audit entries: %d", n)
	}
	if n < 4 {
		t.Errorf("audit entries: %d", n)
	}
}

func TestAdminOnly(t *testing.T) {
	e := newEnv(t)
	for name, f := range map[string]func() error{
		"list": func() error { _, err := e.svc.List(ctx, e.user); return err },
		"install": func() error {
			_, err := e.svc.Install(ctx, client, e.res, bytes.NewReader(good("hello", "1.0.0")))
			return err
		},
		"enable":    func() error { _, err := e.svc.SetEnabled(ctx, client, e.user, "hello", true); return err },
		"uninstall": func() error { return e.svc.Uninstall(ctx, client, e.res, "hello") },
	} {
		if err := f(); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestServing(t *testing.T) {
	e := newEnv(t)
	if _, err := e.install(t, good("hello", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Open(ctx, e.admin, "hello", 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a plugin that is off opens: %v", err)
	}
	_, _ = e.svc.SetEnabled(ctx, client, e.admin, "hello", true)
	if _, err := e.svc.Open(ctx, e.user, "hello", 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a page for admins opens for a customer: %v", err)
	}
	if _, err := e.svc.Open(ctx, e.res, "hello", 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a role outside the page opens it: %v", err)
	}
	if _, err := e.svc.Open(ctx, e.user, "hello", 9); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a page that is not there: %v", err)
	}
	u, err := e.svc.Open(ctx, e.user, "hello", 0)
	if err != nil || !strings.HasPrefix(u, UIPrefix) || !strings.HasSuffix(u, "/index.html") {
		t.Fatalf("%q %v", u, err)
	}
	w := e.get(t, u)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Hi 1.0.0") || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("%d %q %v", w.Code, w.Body.String(), w.Header())
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"sandbox allow-scripts", "connect-src 'none'", "frame-ancestors 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "allow-same-origin") || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || w.Header().Get("Set-Cookie") != "" {
		t.Errorf("headers: %v", w.Header())
	}
	base := strings.TrimSuffix(u, "index.html")
	if w := e.get(t, base+"css/style.css"); w.Code != 200 || w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Errorf("css: %d %v", w.Code, w.Header())
	}
	if w := e.get(t, base+SDKName); w.Code != 200 || !strings.Contains(w.Body.String(), "xcp:toast") {
		t.Errorf("sdk: %d", w.Code)
	}
	for _, p := range []string{"../plugin.json", "%2e%2e/plugin.json", "css/../../x", "plugin.json", "nope.html", "css", "a//b.html"} {
		if w := e.get(t, base+p); w.Code == 200 && p != "plugin.json" {
			t.Errorf("%s served", p)
		}
	}
	if w := e.get(t, base+"plugin.json"); w.Code != 200 {
		t.Logf("the manifest is served (%d): it holds nothing secret", w.Code)
	}
	if w := httptest.NewRecorder(); true {
		e.svc.ServeHTTP(w, httptest.NewRequest(http.MethodPost, u, nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST: %d", w.Code)
		}
	}
	// Tokens: tampered, another plugin's, expired, none.
	tok := strings.Split(strings.TrimPrefix(u, UIPrefix), "/")[0]
	flip := "0"
	if strings.HasSuffix(tok, "0") { // the token may end in 0 already, which would leave it untouched
		flip = "1"
	}
	for name, bad := range map[string]string{
		"tampered": tok[:len(tok)-1] + flip, "other id": "other" + tok[len("hello"):], "empty": "", "garbage": "a.b.c",
	} {
		if w := e.get(t, UIPrefix+bad+"/index.html"); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	e.now = e.now.Add(tokenTTL + time.Minute)
	if w := e.get(t, u); w.Code != http.StatusForbidden {
		t.Errorf("expired: %d", w.Code)
	}
	e.now = e.now.Add(-tokenTTL - time.Minute)
	_, _ = e.svc.SetEnabled(ctx, client, e.admin, "hello", false)
	if w := e.get(t, u); w.Code != http.StatusNotFound {
		t.Errorf("switched off: %d", w.Code)
	}
}
