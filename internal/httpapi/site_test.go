package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/site"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

// Visitors get the home page at /, people with a session the panel; nothing changes until a page is published.
func TestHomePageOnThePanel(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log, rec := slog.New(slog.NewTextHandler(io.Discard, nil)), audit.NewRecorder(db)
	home, err := site.NewService(db, rec, nil, branding.NewService(db, rec), log)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Site: home, Log: log, UI: fstest.MapFS{"index.html": {Data: []byte("<html><head></head>THE PANEL</html>")}}})
	body := func(path string, cookie bool) string {
		r := httptest.NewRequest("GET", path, nil)
		if cookie {
			r.AddCookie(&http.Cookie{Name: s.cookieName, Value: "x"})
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Body.String()
	}
	if !strings.Contains(body("/", false), "THE PANEL") {
		t.Error("before a page is published, / is not the panel")
	}
	admin := &auth.Principal{Login: &store.Login{ID: "a", Role: store.RoleAdmin}, Session: &store.Session{}}
	c := site.Default("Acme")
	c.Sections = c.Sections[:1]
	if _, err := home.Save(ctx, admin, c); err != nil {
		t.Fatal(err)
	}
	if _, err := home.Publish(ctx, auth.Client{}, admin); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		path   string
		cookie bool
		panel  bool
	}{{"/", false, false}, {"/", true, true}, {"/home", true, false}, {"/status", false, false}, {"/login", false, true}, {"/store", false, true}} {
		if got := strings.Contains(body(x.path, x.cookie), "THE PANEL"); got != x.panel {
			t.Errorf("%s with cookie %v: the panel %v, want %v", x.path, x.cookie, got, x.panel)
		}
	}
}
