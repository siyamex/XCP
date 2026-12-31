package branding_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
	pw     = "a long enough test password"
)

type env struct {
	svc                    *branding.Service
	admin, reseller        *auth.Principal
	direct, resold, plain  *auth.Principal
	resellerID, otherResID string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	au, err := auth.NewService(db, rec, box, auth.Options{SessionIdle: time.Hour, SessionMax: time.Hour, Argon: auth.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	pl := plans.NewService(db, rec)
	if err := pl.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	pr := func(l *store.Login) *auth.Principal { return &auth.Principal{Login: l, Session: &store.Session{}} }
	login := func(in auth.NewLogin) *store.Login {
		in.Password = pw
		l, err := au.CreateLogin(ctx, client, nil, in)
		if err != nil {
			t.Fatal(in.Username, err)
		}
		return l
	}
	admin := login(auth.NewLogin{Username: "root", Role: store.RoleAdmin})
	res := login(auth.NewLogin{Username: "res1", Role: store.RoleReseller})
	res2 := login(auth.NewLogin{Username: "res2", Role: store.RoleReseller})
	pkgs, _ := pl.ListPackages(ctx, pr(admin))
	account := func(name, owner string, uid int) *store.Login {
		a := &store.Account{ID: "acc-" + name, Username: name, UID: uid, OwnerID: owner, PackageID: pkgs[0].ID, PrimaryDomain: name + ".example", Status: store.AccountActive}
		if err := store.InsertAccount(ctx, db.W, a); err != nil {
			t.Fatal(err)
		}
		return login(auth.NewLogin{Username: name, Role: store.RoleUser, AccountID: a.ID, OwnerID: owner})
	}
	return &env{
		svc: branding.NewService(db, rec), admin: pr(admin), reseller: pr(res),
		direct: pr(account("direct1", "", 10001)), resold: pr(account("resold1", res.ID, 10002)), plain: pr(account("plain1", res2.ID, 10003)),
		resellerID: res.ID, otherResID: res2.ID,
	}
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func field(err error) string {
	var ve *validate.Error
	if errors.As(err, &ve) {
		return ve.Field
	}
	return ""
}

func TestEffective(t *testing.T) {
	e := newEnv(t)
	if v, err := e.svc.Public(ctx); err != nil || v.ProductName != "" || v.LogoURL != "" || len(v.CSSURLs) != 0 {
		t.Fatalf("nothing set: %+v %v", v, err)
	}
	if _, err := e.svc.Save(ctx, client, e.admin, branding.Settings{ProductName: "HostCo", Color: "#E11D48", Footer: "© HostCo", LoginMessage: "Welcome\nback", CustomCSS: ".x{color:red}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetImage(ctx, client, e.admin, branding.ImageLogo, pngOf(t, 120, 40)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{ProductName: "ResCo", Color: "#16a34a"}); err != nil {
		t.Fatal(err)
	}

	pub, _ := e.svc.Public(ctx)
	if pub.ProductName != "HostCo" || pub.LoginMessage != "Welcome\nback" || !strings.HasPrefix(pub.LogoURL, "/api/v1/branding/assets/admin/logo?v=") || len(pub.CSSURLs) != 1 {
		t.Errorf("public: %+v", pub)
	}
	for name, c := range map[string]struct {
		p          *auth.Principal
		name, col  string
		css        int
		footer     string
		ownLogoFor string
	}{
		"admin":             {e.admin, "HostCo", "#e11d48", 1, "© HostCo", "admin"},
		"admin's customer":  {e.direct, "HostCo", "#e11d48", 1, "© HostCo", "admin"},
		"reseller":          {e.reseller, "ResCo", "#16a34a", 2, "© HostCo", "admin"},
		"reseller customer": {e.resold, "ResCo", "#16a34a", 2, "© HostCo", "admin"},
		"other reseller's":  {e.plain, "HostCo", "#e11d48", 1, "© HostCo", "admin"},
	} {
		v, err := e.svc.Effective(ctx, c.p)
		if err != nil || v.ProductName != c.name || v.Color != c.col || len(v.CSSURLs) != c.css || v.Footer != c.footer ||
			!strings.Contains(v.LogoURL, "/branding/assets/"+c.ownLogoFor+"/logo") || v.LoginMessage != "" {
			t.Errorf("%s: %+v %v", name, v, err)
		}
	}
	// The reseller's own logo wins for its customers.
	if _, err := e.svc.SetImage(ctx, client, e.reseller, branding.ImageLogo, pngOf(t, 50, 50)); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.svc.Effective(ctx, e.resold); !strings.Contains(v.LogoURL, "/branding/assets/"+e.resellerID+"/logo") {
		t.Errorf("reseller logo: %s", v.LogoURL)
	}

	// Assets.
	a, err := e.svc.AssetOf(ctx, "admin", "logo")
	if err != nil || a.Type != "image/png" {
		t.Errorf("logo: %s %v", a.Type, err)
	}
	css, err := e.svc.AssetOf(ctx, e.resellerID, "style.css")
	if err != nil || !strings.Contains(string(css.Data), "--color-blue-600: oklch(from #16a34a 54.6% calc(c * 1.000) h);") {
		t.Errorf("css: %s %v", css.Data, err)
	}
	if _, err := e.svc.AssetOf(ctx, e.otherResID, "style.css"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no branding: %v", err)
	}
	if _, err := e.svc.AssetOf(ctx, "admin", "favicon"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("no favicon: %v", err)
	}
	if _, err := e.svc.AssetOf(ctx, "", "logo"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("empty owner: %v", err)
	}

	// Removing the logo.
	s, err := e.svc.SetImage(ctx, client, e.admin, branding.ImageLogo, nil)
	if err != nil || s.HasLogo {
		t.Errorf("remove: %+v %v", s, err)
	}
}

func TestInput(t *testing.T) {
	e := newEnv(t)
	for name, in := range map[string]branding.Settings{
		"product_name":  {ProductName: strings.Repeat("x", 41)},
		"footer":        {Footer: "a\nb"},
		"color":         {Color: "red"},
		"custom_css":    {CustomCSS: "@import url(x.css);"},
		"login_message": {LoginMessage: strings.Repeat("x", 501)},
	} {
		if _, err := e.svc.Save(ctx, client, e.admin, in); field(err) != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{LoginMessage: "hi"}); field(err) != "login_message" {
		t.Errorf("reseller login message: %v", err)
	}
	if _, err := e.svc.Save(ctx, client, e.direct, branding.Settings{}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("customer: %v", err)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	for name, data := range map[string][]byte{"svg": svg, "huge": pngOf(t, 3000, 10), "not an image": []byte("hello")} {
		if _, err := e.svc.SetImage(ctx, client, e.admin, branding.ImageFavicon, data); field(err) != "data" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.SetImage(ctx, client, e.admin, "banner", pngOf(t, 10, 10)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown image: %v", err)
	}
}

func TestLinks(t *testing.T) {
	e := newEnv(t)
	adminLinks := []branding.Link{{Label: "Billing", URL: "https://billing.hostco.example/"}, {Label: "Support", URL: "mailto:support@hostco.example"}}
	s, err := e.svc.Save(ctx, client, e.admin, branding.Settings{Links: adminLinks})
	if err != nil || len(s.Links) != 2 || s.Links[1].URL != "mailto:support@hostco.example" {
		t.Fatalf("%+v %v", s, err)
	}
	// Everyone starts from the admin's links, and so does the login page.
	for name, p := range map[string]*auth.Principal{"admin": e.admin, "reseller": e.reseller, "reseller's customer": e.resold, "admin's customer": e.direct} {
		if v, err := e.svc.Effective(ctx, p); err != nil || len(v.Links) != 2 || v.Links[0].Label != "Billing" {
			t.Errorf("%s: %+v %v", name, v.Links, err)
		}
	}
	if v, _ := e.svc.Public(ctx); len(v.Links) != 2 {
		t.Errorf("login page: %+v", v.Links)
	}
	// A reseller's own links replace them for their customers only.
	if _, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{Links: []branding.Link{{Label: "Help desk", URL: "http://help.resco.example"}}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.svc.Effective(ctx, e.resold); len(v.Links) != 1 || v.Links[0].Label != "Help desk" {
		t.Errorf("reseller's customer: %+v", v.Links)
	}
	if v, _ := e.svc.Effective(ctx, e.plain); len(v.Links) != 2 {
		t.Errorf("another reseller's customer: %+v", v.Links)
	}
	// A save without links leaves them; an empty list removes them and the admin's show again.
	if s, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{ProductName: "ResCo"}); err != nil || len(s.Links) != 1 {
		t.Errorf("unchanged: %+v %v", s.Links, err)
	}
	if s, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{ProductName: "ResCo", Links: []branding.Link{}}); err != nil || len(s.Links) != 0 {
		t.Errorf("removed: %+v %v", s.Links, err)
	}
	if v, _ := e.svc.Effective(ctx, e.resold); len(v.Links) != 2 {
		t.Errorf("back to the admin's: %+v", v.Links)
	}
	// Refused: script addresses, bad forms, long texts, too many.
	many := make([]branding.Link, branding.MaxLinks+1)
	for i := range many {
		many[i] = branding.Link{Label: "x", URL: "https://x.example"}
	}
	for name, in := range map[string][]branding.Link{
		"javascript":   {{Label: "x", URL: "javascript:alert(1)"}},
		"data":         {{Label: "x", URL: "data:text/html,<script>1</script>"}},
		"ftp":          {{Label: "x", URL: "ftp://x.example/"}},
		"no host":      {{Label: "x", URL: "https:///path"}},
		"relative":     {{Label: "x", URL: "/admin"}},
		"credentials":  {{Label: "x", URL: "https://user:pw@x.example/"}},
		"a space":      {{Label: "x", URL: "https://x.example/a b"}},
		"no name":      {{Label: " ", URL: "https://x.example"}},
		"a new line":   {{Label: "x\ny", URL: "https://x.example"}},
		"long name":    {{Label: strings.Repeat("n", branding.MaxLinkLabel+1), URL: "https://x.example"}},
		"long address": {{Label: "x", URL: "https://x.example/" + strings.Repeat("a", branding.MaxLinkURL)}},
		"mail no @":    {{Label: "x", URL: "mailto:nobody"}},
		"too many":     many,
	} {
		if _, err := e.svc.Save(ctx, client, e.admin, branding.Settings{Links: in}); field(err) != "links" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if v, _ := e.svc.Effective(ctx, e.admin); len(v.Links) != 2 {
		t.Errorf("a refused save changed them: %+v", v.Links)
	}
}

func TestPanelHost(t *testing.T) {
	e := newEnv(t)
	asked := 0
	e.svc.SetPanelHostPolicy(func(_ context.Context, host string) error {
		if host == "panel.server.example" {
			return errors.New("that is this server's own name")
		}
		return nil
	}, func(context.Context) { asked++ })
	host := func(s string) *string { return &s }
	save := func(p *auth.Principal, h *string) (branding.Settings, error) {
		return e.svc.Save(ctx, client, p, branding.Settings{ProductName: "ResCo", PanelHost: h})
	}

	// Only a reseller has one; a customer has no settings of its own.
	if _, err := save(e.admin, host("panel.admin.example")); field(err) != "panel_host" {
		t.Errorf("the admin set a panel host name: %v", err)
	}
	for name, h := range map[string]string{"not a name": "not a host", "a wildcard": "*.example.com", "one label": "panel", "the server's": "panel.server.example", "a url": "https://panel.example.com"} {
		if _, err := save(e.reseller, host(h)); field(err) != "panel_host" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if asked != 0 {
		t.Error("the certificate was asked for although nothing was saved")
	}

	got, err := save(e.reseller, host(" Panel.ResCo.example "))
	if err != nil || got.PanelHost == nil || *got.PanelHost != "panel.resco.example" || got.PanelHostStatus != "pending" {
		t.Fatalf("saved: %+v %v", got, err)
	}
	if asked != 1 {
		t.Errorf("the certificate was asked for %d times", asked)
	}
	// Saving the same name again, or another field, asks for nothing more and keeps the state.
	if _, err := save(e.reseller, host("panel.resco.example")); err != nil || asked != 1 {
		t.Errorf("the same name: %v (asked %d)", err, asked)
	}
	if got, _ := e.svc.Save(ctx, client, e.reseller, branding.Settings{ProductName: "ResCo 2"}); got.PanelHost == nil || *got.PanelHost != "panel.resco.example" {
		t.Errorf("a save without the field changed it: %+v", got)
	}

	// Another reseller cannot take it.
	other := &auth.Principal{Login: &store.Login{ID: e.otherResID, Role: store.RoleReseller}, Session: &store.Session{}}
	if _, err := save(other, host("panel.resco.example")); !conflictCode(err, "host_taken") {
		t.Errorf("a second reseller took the name: %v", err)
	}

	// The login page of that name shows the reseller's branding; any other the admin's.
	if _, err := e.svc.Save(ctx, client, e.admin, branding.Settings{ProductName: "HostCo", LoginMessage: "admin only"}); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.PublicFor(ctx, "Panel.ResCo.example:2443")
	if err != nil || v.ProductName != "ResCo 2" || v.LoginMessage != "" {
		t.Errorf("the reseller's host: %+v %v", v, err)
	}
	for _, h := range []string{"panel.server.example", "", "other.example:2443", "resco.example"} {
		v, err := e.svc.PublicFor(ctx, h)
		if err != nil || v.ProductName != "HostCo" || v.LoginMessage != "admin only" {
			t.Errorf("host %q: %+v %v", h, v, err)
		}
	}

	// Clearing it.
	got, err = save(e.reseller, host(""))
	if err != nil || got.PanelHost == nil || *got.PanelHost != "" || got.PanelHostStatus != "" {
		t.Errorf("cleared: %+v %v", got, err)
	}
	if v, _ := e.svc.PublicFor(ctx, "panel.resco.example"); v.ProductName != "HostCo" {
		t.Errorf("a cleared name still shows the reseller's branding: %+v", v)
	}
}

func conflictCode(err error, code string) bool {
	var c *apperr.Conflict
	return errors.As(err, &c) && c.Code == code
}

func TestHelpURL(t *testing.T) {
	e := newEnv(t)
	str := func(s string) *string { return &s }
	s, err := e.svc.Save(ctx, client, e.admin, branding.Settings{HelpURL: str(" https://docs.hostco.example/panel/ ")})
	if err != nil || s.HelpURL == nil || *s.HelpURL != "https://docs.hostco.example/panel" {
		t.Fatalf("%+v %v", s.HelpURL, err)
	}
	for name, p := range map[string]*auth.Principal{"admin": e.admin, "reseller": e.reseller, "reseller's customer": e.resold, "admin's customer": e.direct} {
		if v, err := e.svc.Effective(ctx, p); err != nil || v.HelpURL != "https://docs.hostco.example/panel" {
			t.Errorf("%s: %q %v", name, v.HelpURL, err)
		}
	}
	if v, _ := e.svc.Public(ctx); v.HelpURL != "https://docs.hostco.example/panel" {
		t.Errorf("login page: %q", v.HelpURL)
	}
	// A reseller's own address is for their customers only; a save without one leaves it; empty removes it.
	if _, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{HelpURL: str("http://help.resco.example/kb")}); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.svc.Effective(ctx, e.resold); v.HelpURL != "http://help.resco.example/kb" {
		t.Errorf("reseller's customer: %q", v.HelpURL)
	}
	if v, _ := e.svc.Effective(ctx, e.plain); v.HelpURL != "https://docs.hostco.example/panel" {
		t.Errorf("another reseller's customer: %q", v.HelpURL)
	}
	if _, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{ProductName: "ResCo"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.svc.Effective(ctx, e.resold); v.HelpURL != "http://help.resco.example/kb" {
		t.Errorf("unchanged: %q", v.HelpURL)
	}
	if _, err := e.svc.Save(ctx, client, e.reseller, branding.Settings{HelpURL: str("")}); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.svc.Effective(ctx, e.resold); v.HelpURL != "https://docs.hostco.example/panel" {
		t.Errorf("back to the admin's: %q", v.HelpURL)
	}
	for _, bad := range []string{"javascript:alert(1)", "mailto:a@b.example", "ftp://x.example", "https://x.example/p?q=1", "https://x.example/p#f", "https://u:p@x.example/", "https://x .example", "//x.example", "https://" + strings.Repeat("a", 300) + ".example"} {
		if _, err := e.svc.Save(ctx, client, e.admin, branding.Settings{HelpURL: str(bad)}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
