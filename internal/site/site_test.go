package site

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for n, c := range files {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, c)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestBuiltinThemesShowEverything(t *testing.T) {
	th, order, err := builtins()
	if err != nil {
		t.Fatal(err)
	}
	if len(order) < 6 || order[0] != "aurora" {
		t.Fatalf("themes: %v", order)
	}
	for id, x := range th {
		if x.ID != id {
			t.Errorf("%s calls itself %s", id, x.ID)
		}
		for _, p := range samplePages() {
			var b bytes.Buffer
			if err := x.render(&b, p); err != nil {
				t.Errorf("%s, %s: %v", id, p.Kind, err)
			}
			if o := b.String(); !strings.Contains(o, "</html>") || strings.Contains(o, "ZgotmplZ") || strings.Contains(o, "<script") {
				t.Errorf("%s, %s: not a whole or clean page:\n%s", id, p.Kind, o)
			}
		}
	}
}

func TestMarkupEscapes(t *testing.T) {
	same := func(u string) string { return u }
	for in, want := range map[string]string{
		"a <b>x</b>":                   "<p>a &lt;b&gt;x&lt;/b&gt;</p>",
		"[x](javascript:alert(1))":     "<p>[x](javascript:alert(1))</p>",
		"[x](https://a.example/\"o)":   `<p><a href="https://a.example/&#34;o">x</a></p>`,
		"[**b**](/p/x) **c** \"<\"":    `<p><a href="/p/x"><strong>b</strong></a> <strong>c</strong> &#34;&lt;&#34;</p>`,
		"## H\none\ntwo\n\n- a\n- <i>": "<h2>H</h2><p>one<br>two</p><ul><li>a</li><li>&lt;i&gt;</li></ul>",
		"[x](//evil.example)":          "<p>[x](//evil.example)</p>",
	} {
		if got := string(Markup(in, same)); got != want {
			t.Errorf("%q:\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestContentCheck(t *testing.T) {
	ok := Default("Acme")
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Content){
		"colour":       func(c *Content) { c.Primary = "red;}body{" },
		"css closes":   func(c *Content) { c.CSS = "a{}</style><script>" },
		"css import":   func(c *Content) { c.CSS = "@IMPORT url(x)" },
		"script link":  func(c *Content) { c.Sections[0].ButtonURL = "javascript:alert(1)" },
		"other host":   func(c *Content) { c.Links = []Link{{"x", "//evil.example"}} },
		"section type": func(c *Content) { c.Sections[0].Type = "script" },
		"page twice":   func(c *Content) { c.Pages = []Page{{Slug: "a", Title: "A"}, {Slug: "a", Title: "B"}} },
		"word":         func(c *Content) { c.Words = map[string]string{"nope": "x"} },
		"language":     func(c *Content) { c.Lang = `en" onload="` },
	} {
		c := Default("Acme")
		change(&c)
		if err := c.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func testService(t *testing.T) (*Service, *store.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rec := audit.NewRecorder(db)
	s, err := NewService(db, rec, nil, branding.NewService(db, rec), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.Hostname = func(context.Context) string { return "srv.example.com" }
	s.Panel = func(_ context.Context, h string) string {
		if h == "" {
			h = "srv.example.com"
		}
		return "https://" + h + ":2443"
	}
	return s, db
}

func who(role, id string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: id, Role: role, Username: id}, Session: &store.Session{}}
}

func TestThemeUpload(t *testing.T) {
	s, _ := testService(t)
	ctx, admin := context.Background(), who(store.RoleAdmin, "a")
	man := `{"id":"mine","name":"Mine","version":"1.0","primary":"#112233","accent":"#445566"}`
	good := map[string]string{"mine/theme.json": man, "mine/style.css": "a{}", "mine/home.html": `{{define "footer"}}<footer>MY FOOT {{.Name}}</footer>{{end}}`}
	if _, err := s.AddTheme(ctx, auth.Client{}, who(store.RoleReseller, "r"), bytes.NewReader(zipOf(t, good))); err == nil {
		t.Error("a reseller added a theme")
	}
	x, err := s.AddTheme(ctx, auth.Client{}, admin, bytes.NewReader(zipOf(t, good)))
	if err != nil || !x.Custom {
		t.Fatalf("%+v %v", x, err)
	}
	for name, f := range map[string]map[string]string{
		"script file":   {"theme.json": man, "style.css": "a{}", "x.js": "1"},
		"no style":      {"theme.json": man},
		"climbing name": {"theme.json": man, "style.css": "a{}", "../x.css": "a{}"},
		"own id":        {"theme.json": strings.Replace(man, "mine", "aurora", 1), "style.css": "a{}"},
		"broken html":   {"theme.json": man, "style.css": "a{}", "home.html": "{{define \"footer\"}}"},
		"unknown field": {"theme.json": man, "style.css": "a{}", "home.html": `{{define "footer"}}{{.Secret}}{{end}}`},
	} {
		if _, err := s.AddTheme(ctx, auth.Client{}, admin, bytes.NewReader(zipOf(t, f))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// In use it cannot be deleted; the page is made with it, and what it did not replace is the base.
	c := Default("Acme")
	c.Theme, c.Sections = "mine", c.Sections[:1]
	if _, err := s.Save(ctx, admin, c); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(ctx, auth.Client{}, admin); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTheme(ctx, auth.Client{}, admin, "mine"); err == nil {
		t.Error("deleted a theme in use")
	}
	b := get(t, s.Public(), "srv.example.com", "/").Body.String()
	if !strings.Contains(b, "MY FOOT") || !strings.Contains(b, "Web hosting that just works") {
		t.Errorf("the page:\n%s", b)
	}
	if z, err := s.ThemeZip(ctx, admin, "mine"); err != nil || len(z) == 0 {
		t.Errorf("zip: %v", err)
	}
}

func get(t *testing.T, h http.Handler, host, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	r.Host = host
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPublishAndServe(t *testing.T) {
	s, _ := testService(t)
	ctx, admin := context.Background(), who(store.RoleAdmin, "a")
	pub := s.Public()
	if w := get(t, pub, "srv.example.com", "/"); w.Code != 302 || w.Header().Get("Location") != "https://srv.example.com:2443/" {
		t.Errorf("without a page: %d %s", w.Code, w.Header().Get("Location"))
	}
	c := Default("Acme")
	c.Sections = c.Sections[:1]
	c.Pages = []Page{{Slug: "terms", Title: "Terms", Text: "Be **nice**"}, {Slug: "draft", Title: "D", Hidden: true}}
	if _, err := s.Save(ctx, admin, c); err != nil {
		t.Fatal(err)
	}
	if w := get(t, pub, "srv.example.com", "/"); w.Code != 302 {
		t.Errorf("a draft is public: %d", w.Code)
	}
	if v, err := s.Publish(ctx, auth.Client{}, admin); err != nil || !v.Enabled || v.Changed {
		t.Fatalf("%+v %v", v, err)
	}
	w := get(t, pub, "srv.example.com", "/")
	csp := w.Header().Get("Content-Security-Policy")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `href="https://srv.example.com:2443/login"`) || !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("%d %s\n%s", w.Code, csp, w.Body.String())
	}
	for _, p := range []string{"/", "/status"} {
		if b := get(t, pub, "srv.example.com", p).Body.String(); strings.Contains(b, "#plans") || strings.Contains(b, "See plans") {
			t.Errorf("%s links to prices that are not shown:\n%s", p, b)
		}
	}
	for p, want := range map[string]int{
		"/p/terms": 200, "/p/draft": 404, "/status": 200, "/nothing": 404, "/robots.txt": 200, "/sitemap.xml": 200,
		"/site-assets/base.css": 200, "/site-assets/theme/midnight/style.css": 200, "/site-assets/theme/midnight/theme.json": 404, "/site-assets/theme/midnight/../../base.html": 404,
	} {
		if w := get(t, pub, "srv.example.com", p); w.Code != want {
			t.Errorf("%s: %d, want %d", p, w.Code, want)
		}
	}
	if w := get(t, pub, "other.example.com", "/"); w.Code != 404 {
		t.Errorf("another name shows it: %d", w.Code)
	}
	// Changes wait for the next publish; reverting throws them away.
	c.Notice = "New!"
	if v, err := s.Save(ctx, admin, c); err != nil || !v.Changed {
		t.Fatalf("%v", err)
	}
	if strings.Contains(get(t, pub, "srv.example.com", "/").Body.String(), "New!") {
		t.Error("a saved draft shows")
	}
	if v, err := s.Revert(ctx, admin); err != nil || v.Changed || v.Draft.Notice != "" {
		t.Errorf("revert: %v", err)
	}
	if _, err := s.Get(ctx, who(store.RoleUser, "u")); err == nil {
		t.Error("a customer reads the editor")
	}
}

func TestIncidents(t *testing.T) {
	s, _ := testService(t)
	ctx, admin := context.Background(), who(store.RoleAdmin, "a")
	l, err := s.SaveIncident(ctx, auth.Client{}, admin, "", IncidentInput{Title: "Mail is slow", Kind: "incident", Impact: "minor", Status: "investigating", Body: "We look."})
	if err != nil || len(l) != 1 || len(l[0].Updates) != 1 || l[0].EndedAt != nil {
		t.Fatalf("%+v %v", l, err)
	}
	if st, _ := s.status(ctx, "", Words, where{}); st.OK || len(st.Current) != 1 {
		t.Errorf("%+v", st)
	}
	if _, err := s.SaveIncident(ctx, auth.Client{}, who(store.RoleReseller, "r"), l[0].ID, IncidentInput{Title: "x", Kind: "incident", Impact: "minor", Status: "resolved"}); err == nil {
		t.Error("a reseller changed the admins'")
	}
	l, err = s.SaveIncident(ctx, auth.Client{}, admin, l[0].ID, IncidentInput{Title: "Mail is slow", Kind: "incident", Impact: "minor", Status: "resolved", Body: "Done."})
	if err != nil || l[0].EndedAt == nil || len(l[0].Updates) != 2 || l[0].Updates[0].Body != "Done." {
		t.Fatalf("%+v %v", l, err)
	}
	if st, _ := s.status(ctx, "", Words, where{}); !st.OK || len(st.Past) != 1 {
		t.Errorf("%+v", st)
	}
}
