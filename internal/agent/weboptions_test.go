package agent

import (
	"strings"
	"testing"
	"time"
)

func TestWebOptionsClean(t *testing.T) {
	good := WebOptions{
		ErrorPages: map[string]string{"404": "/errors/404.html", "500": ""},
		Hotlink:    Hotlink{Enabled: true, Hosts: []string{"Partner.example", "partner.example"}, Extensions: []string{".JPG", "png", "jpg"}},
		Blocked:    []string{"203.0.113.9", "198.51.100.0/24", "203.0.113.9/32", "2001:db8::/32"},
		Compress:   true,
		CacheRules: []CacheRule{{Extensions: []string{"css", "js"}, Days: 30}},
	}
	c, err := good.Clean()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.ErrorPages) != 1 || len(c.Blocked) != 3 || len(c.Hotlink.Hosts) != 1 || len(c.Hotlink.Extensions) != 2 {
		t.Errorf("not normalised: %+v", c)
	}
	for name, o := range map[string]WebOptions{
		"code":        {ErrorPages: map[string]string{"418": "/x.html"}},
		"path":        {ErrorPages: map[string]string{"404": "/../etc/passwd"}},
		"quote":       {ErrorPages: map[string]string{"404": "/a\"b"}},
		"relative":    {ErrorPages: map[string]string{"404": "errors/404.html"}},
		"ip":          {Blocked: []string{"not-an-ip"}},
		"everyone":    {Blocked: []string{"0.0.0.0/0"}},
		"injection":   {Blocked: []string{"1.2.3.4\nRequire all granted"}},
		"host":        {Hotlink: Hotlink{Enabled: true, Hosts: []string{"a b"}, Extensions: []string{"jpg"}}},
		"no types":    {Hotlink: Hotlink{Enabled: true}},
		"bad type":    {Hotlink: Hotlink{Enabled: true, Extensions: []string{"jp|g"}}},
		"days":        {CacheRules: []CacheRule{{Extensions: []string{"css"}, Days: 0}}},
		"dup caching": {CacheRules: []CacheRule{{Extensions: []string{"css"}, Days: 1}, {Extensions: []string{"css"}, Days: 2}}},
	} {
		if _, err := o.Clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWebOptionsRender(t *testing.T) {
	o, err := WebOptions{
		ErrorPages: map[string]string{"404": "/errors/404.html"},
		Hotlink:    Hotlink{Enabled: true, Hosts: []string{"partner.example"}, Extensions: []string{"jpg", "png"}, AllowEmpty: true},
		Compress:   true,
		CacheRules: []CacheRule{{Extensions: []string{"css"}, Days: 7}},
	}.Clean()
	if err != nil {
		t.Fatal(err)
	}
	got := o.directives("shop.example", "")
	for _, want := range []string{
		`ErrorDocument 404 "/errors/404.html"`,
		`RewriteCond %{HTTP_REFERER} !^$`,
		`(shop\.example|partner\.example)`,
		`RewriteRule "\.(jpg|png)$" - [F,NC]`,
		`DEFLATE`,
		`ExpiresDefault "access plus 7 days"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if (WebOptions{}).directives("x.example", "") != "" {
		t.Error("empty options render something")
	}
}

const testHash = "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"

func TestProtectedDirsClean(t *testing.T) {
	good := WebOptions{ProtectedDirs: []ProtectedDir{
		{Path: "/private/", Users: []HtUser{{Name: "zed", Hash: testHash}, {Name: "amy@example.test", Hash: testHash}}},
		{Path: "/admin", Realm: "Staff only"},
	}}
	c, err := good.Clean()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.ProtectedDirs) != 2 || c.ProtectedDirs[0].Path != "/admin" || c.ProtectedDirs[1].Path != "/private" || c.ProtectedDirs[1].Realm != "Restricted area" ||
		c.ProtectedDirs[1].Users[0].Name != "amy@example.test" {
		t.Errorf("%+v", c.ProtectedDirs)
	}
	for name, d := range map[string]ProtectedDir{
		"root":     {Path: "/"},
		"dots":     {Path: "/a/../b"},
		"relative": {Path: "private"},
		"quote":    {Path: "/a\"b"},
		"realm":    {Path: "/a", Realm: "bad\"realm"},
		"user":     {Path: "/a", Users: []HtUser{{Name: "a b", Hash: testHash}}},
		"colon":    {Path: "/a", Users: []HtUser{{Name: "a:b", Hash: testHash}}},
		"no hash":  {Path: "/a", Users: []HtUser{{Name: "amy"}}},
		"plain":    {Path: "/a", Users: []HtUser{{Name: "amy", Hash: "secret"}}},
		"newline":  {Path: "/a", Users: []HtUser{{Name: "amy", Hash: testHash + "\nroot:x"}}},
		"dup user": {Path: "/a", Users: []HtUser{{Name: "amy", Hash: testHash}, {Name: "amy", Hash: testHash}}},
	} {
		if _, err := (WebOptions{ProtectedDirs: []ProtectedDir{d}}).Clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := (WebOptions{ProtectedDirs: []ProtectedDir{{Path: "/a"}, {Path: "/a/"}}}).Clean(); err == nil {
		t.Error("a folder listed twice")
	}
}

func TestMaintenanceClean(t *testing.T) {
	m, err := Maintenance{Enabled: true}.Clean()
	if err != nil || m.Title != DefaultMaintenanceTitle || m.Message != DefaultMaintenanceMessage || m.RetryMinutes != DefaultRetryMinutes || m.Allow == nil || len(m.Allow) != 0 {
		t.Fatalf("defaults: %+v %v", m, err)
	}
	m, err = Maintenance{
		Enabled: true, Title: "  We are\n updating  ", Message: "Back at\t10:00.\n\nThanks!", RetryMinutes: 15,
		Allow: []string{"203.0.113.9", "203.0.113.9/32", "198.51.100.0/24", " 2001:db8::7 ", "::ffff:192.0.2.5"},
	}.Clean()
	if err != nil || m.Title != "We are updating" || m.Message != "Back at 10:00. Thanks!" || m.RetryMinutes != 15 {
		t.Fatalf("%+v %v", m, err)
	}
	if got := strings.Join(m.Allow, ","); got != "203.0.113.9,198.51.100.0/24,2001:db8::7,192.0.2.5" {
		t.Errorf("allow: %s", got)
	}
	for name, in := range map[string]Maintenance{
		"long title":      {Title: strings.Repeat("a", MaxMaintenanceTitle+1)},
		"long message":    {Message: strings.Repeat("a", MaxMaintenanceMessage+1)},
		"control":         {Title: "a\x00b"},
		"escape":          {Message: "a\x1bb"},
		"retry too long":  {RetryMinutes: MaxRetryMinutes + 1},
		"retry negative":  {RetryMinutes: -5},
		"not an address":  {Allow: []string{"home"}},
		"everyone":        {Allow: []string{"0.0.0.0/0"}},
		"everyone (IPv6)": {Allow: []string{"::/0"}},
		"too many":        {Allow: manyAddresses(MaxMaintenanceAllow + 1)},
		"injection":       {Allow: []string{"1.2.3.4' || true || '"}},
		"long page":       {HTML: strings.Repeat("a", MaxMaintenanceHTML+1)},
		"page of quotes":  {HTML: strings.Repeat(`"`, MaxMaintenanceHTML)}, // doubles when quoted for Apache
		"control in page": {HTML: "a\x00b"},
		"not a time":      {From: "tomorrow"},
		"ends first":      {From: "2026-12-30T12:00:00Z", Until: "2026-12-30T11:00:00Z"},
		"time injection":  {Until: "2026-12-30T11:00:00Z\nRewriteRule"},
	} {
		if _, err := in.Clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Whole options keep it through Clean.
	o, err := WebOptions{Maintenance: Maintenance{Enabled: true, Title: "Soon"}}.Clean()
	if err != nil || !o.Maintenance.Enabled || o.Maintenance.Title != "Soon" {
		t.Errorf("%+v %v", o.Maintenance, err)
	}
}

func manyAddresses(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "203.0.113." + string(rune('0'+i/10)) + string(rune('0'+i%10))
	}
	return out
}

func TestMaintenanceOwnPageAndWindow(t *testing.T) {
	old := maintenanceZone
	maintenanceZone = time.FixedZone("UTC+2", 2*3600)
	t.Cleanup(func() { maintenanceZone = old })
	m, err := Maintenance{
		Enabled: true, HTML: "<h1 class=\"big\">Moving</h1>\r\n  <p>C:\\new</p>\n", Allow: []string{"203.0.113.9"},
		From: "2026-12-30T23:30:00+01:00", Until: "2026-12-31T04:00:00Z",
	}.Clean()
	if err != nil || m.From != "2026-12-30T22:30:00Z" || m.Until != "2026-12-31T04:00:00Z" {
		t.Fatalf("%+v %v", m, err)
	}
	got := WebOptions{Maintenance: m}.directives("shop.example", "")
	for _, want := range []string{
		`    ErrorDocument 503 "<h1 class=\"big\">Moving</h1> <p>C:\\new</p>"` + "\n",
		"    RewriteCond %{TIME} >=20261231003000\n", // in the server's zone
		"    RewriteCond %{TIME} <20261231060000\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	// The conditions belong to the rule that closes the site.
	if strings.Index(got, "%{TIME}") > strings.Index(got, "R=503") {
		t.Errorf("the window comes after the rule:\n%s", got)
	}
	// Without a window there is no condition on the time.
	m.From, m.Until = "", ""
	if got := (WebOptions{Maintenance: m}).directives("shop.example", ""); strings.Contains(got, "%{TIME}") {
		t.Errorf("a window from nowhere:\n%s", got)
	}
}

func TestMaintenanceDirectives(t *testing.T) {
	m, err := Maintenance{Enabled: true, Title: `Back <soon> "really" \o/`, Message: "Updating & 100% done.", RetryMinutes: 120, Allow: []string{"203.0.113.9", "198.51.100.0/24"}}.Clean()
	if err != nil {
		t.Fatal(err)
	}
	o := WebOptions{Maintenance: m, Hotlink: Hotlink{Enabled: true, Extensions: []string{"jpg"}}, ErrorPages: map[string]string{"404": "/e.html"}}
	got := o.directives("shop.example", "")
	for _, want := range []string{
		"RewriteEngine On\n",
		`RewriteCond %{REQUEST_URI} !^/\.well-known/acme-challenge/`,
		`RewriteCond expr "! ( %{REMOTE_ADDR} -ipmatch '203.0.113.9' || %{REMOTE_ADDR} -ipmatch '198.51.100.0/24' )"`,
		"RewriteRule ^ - [R=503,L]",
		`Header always set Retry-After "7200" "expr=%{REQUEST_STATUS} == 503"`,
		"&lt;soon&gt;", "&amp; 100% done.", `\o/`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	// The page is one line, and no raw markup or quote gets out of it.
	var page string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "ErrorDocument 503 ") {
			page = l
		}
	}
	if page == "" || strings.Contains(page, "<soon>") || strings.Count(strings.TrimPrefix(strings.TrimSpace(page), "ErrorDocument 503 "), `"`) != strings.Count(page, `\"`)+2 {
		t.Errorf("the page line: %s", page)
	}
	// Maintenance comes before everything else that can answer, and the user's own 404 page stays.
	if strings.Index(got, "R=503") > strings.Index(got, "[F,NC]") || !strings.Contains(got, `ErrorDocument 404 "/e.html"`) {
		t.Errorf("order or error pages:\n%s", got)
	}
	// Without addresses there is no condition on them; off renders nothing.
	m.Allow = nil
	if got := (WebOptions{Maintenance: m}).directives("x.example", ""); strings.Contains(got, "ipmatch") || !strings.Contains(got, "R=503") {
		t.Errorf("no addresses:\n%s", got)
	}
	m.Enabled = false
	if got := (WebOptions{Maintenance: m}).directives("x.example", ""); got != "" {
		t.Errorf("off still renders: %s", got)
	}
}

func TestVhostMaintenance(t *testing.T) {
	s := demoSite()
	m, _ := Maintenance{Enabled: true, Title: "Back soon", Allow: []string{"203.0.113.9"}}.Clean()
	s.Vhosts[1].Web.Maintenance = m
	if err := CheckSite(s); err != nil {
		t.Fatal(err)
	}
	out := string(render(vhostTmpl, testWeb().data(s, false)))
	// Only the domain that has it is in maintenance.
	if n := strings.Count(out, "RewriteRule ^ - [R=503,L]"); n != 1 {
		t.Errorf("%d maintenance rules:\n%s", n, out)
	}
	i := strings.Index(out, "ServerName shop.example")
	j := strings.Index(out[i:], "</VirtualHost>")
	if !strings.Contains(out[i:i+j], "R=503") || strings.Contains(out[:i], "R=503") {
		t.Errorf("the rule is not in shop.example's vhost:\n%s", out)
	}
}

func TestMimeTypesAndHandlers(t *testing.T) {
	o, err := WebOptions{
		MimeTypes: []MimeType{{Extensions: []string{".Wasm", "mjs"}, Type: "Application/Wasm+X"}},
		Handlers: []Handler{
			{Extensions: []string{"html", "htm"}, Handler: HandlerPHP},
			{Extensions: []string{"inc"}, Handler: HandlerStatic},
			{Extensions: []string{"pdf"}, Handler: HandlerDownload},
		},
	}.Clean()
	if err != nil {
		t.Fatal(err)
	}
	if o.MimeTypes[0].Type != "application/wasm+x" || o.MimeTypes[0].Extensions[0] != "mjs" {
		t.Errorf("not normalised: %+v", o.MimeTypes)
	}
	got := o.directives("x.example", "/run/php/xcp-a-8.3.sock")
	for _, want := range []string{
		"AddType application/wasm+x .mjs .wasm\n",
		`<FilesMatch "\.(htm|html)$">` + "\n        SetHandler \"proxy:unix:/run/php/xcp-a-8.3.sock|fcgi://localhost\"",
		`<FilesMatch "\.(inc)$">` + "\n        SetHandler None",
		"ForceType application/octet-stream\n        Header set Content-Disposition attachment",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if x := o.PHPExtensions(); len(x) != 2 || x[0] != "htm" {
		t.Errorf("php extensions: %v", x)
	}
	if strings.Contains((WebOptions{Handlers: o.Handlers}).directives("x", ""), "proxy:unix") {
		t.Error("a PHP handler with no pool was rendered")
	}
	for name, w := range map[string]WebOptions{
		"no types":        {MimeTypes: []MimeType{{Type: "text/plain"}}},
		"bad type":        {MimeTypes: []MimeType{{Extensions: []string{"x"}, Type: "text/plain\nRequire all granted"}}},
		"no slash":        {MimeTypes: []MimeType{{Extensions: []string{"x"}, Type: "plain"}}},
		"two rules":       {MimeTypes: []MimeType{{Extensions: []string{"x"}, Type: "a/b"}, {Extensions: []string{"x"}, Type: "a/c"}}},
		"bad extension":   {MimeTypes: []MimeType{{Extensions: []string{"a b"}, Type: "a/b"}}},
		"unknown handler": {Handlers: []Handler{{Extensions: []string{"x"}, Handler: "cgi-script"}}},
		"handler twice":   {Handlers: []Handler{{Extensions: []string{"x"}, Handler: HandlerPHP}, {Extensions: []string{"x"}, Handler: HandlerDownload}}},
		"php as text":     {Handlers: []Handler{{Extensions: []string{"php"}, Handler: HandlerStatic}}},
		"phtml as text":   {Handlers: []Handler{{Extensions: []string{"PHTML"}, Handler: HandlerStatic}}},
		"no extensions":   {Handlers: []Handler{{Handler: HandlerPHP}}},
		"too many":        {MimeTypes: make([]MimeType, MaxMimeRules+1)},
	} {
		if _, err := w.Clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEnvVars(t *testing.T) {
	o, err := WebOptions{Env: []EnvVar{{Name: "STRIPE_KEY", Value: `sk "live" \ 1`}, {Name: " app_env ", Value: "production"}, {Name: "EMPTY", Value: ""}}}.Clean()
	if err != nil {
		t.Fatal(err)
	}
	if o.Env[0].Name != "EMPTY" || o.Env[1].Name != "STRIPE_KEY" || o.Env[2].Name != "app_env" {
		t.Errorf("not sorted and trimmed: %+v", o.Env)
	}
	got := o.directives("x.example", "")
	for _, want := range []string{
		`SetEnv STRIPE_KEY "sk \"live\" ` + `\\` + ` 1"` + "\n",
		`SetEnv app_env "production"`,
		`SetEnv EMPTY ""` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	long := strings.Repeat("x", MaxEnvValue+1)
	many := make([]EnvVar, MaxEnvVars+1)
	for i := range many {
		many[i] = EnvVar{Name: "V" + strings.Repeat("A", i%5) + string(rune('A'+i%26)) + string(rune('a'+i/26))}
	}
	for name, v := range map[string][]EnvVar{
		"empty name":      {{Name: ""}},
		"digit first":     {{Name: "1A"}},
		"dash":            {{Name: "A-B"}},
		"injection name":  {{Name: "A B"}},
		"newline value":   {{Name: "A", Value: "x\nRequire all granted"}},
		"tab value":       {{Name: "A", Value: "x\ty"}},
		"substitution":    {{Name: "A", Value: "${APACHE_RUN_USER}"}},
		"long value":      {{Name: "A", Value: long}},
		"twice":           {{Name: "A"}, {Name: "A"}},
		"path":            {{Name: "PATH", Value: "/tmp"}},
		"preload":         {{Name: "ld_preload", Value: "/tmp/x.so"}},
		"php ini scan":    {{Name: "PHPRC", Value: "/tmp"}},
		"httpoxy":         {{Name: "HTTP_PROXY", Value: "http://evil"}},
		"server variable": {{Name: "REMOTE_ADDR", Value: "1.2.3.4"}},
		"too many":        many,
	} {
		if _, err := (WebOptions{Env: v}).Clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
