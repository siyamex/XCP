package agent

import (
	"errors"
	"fmt"
	"html"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/validate"
)

// WebOptions are the per-domain web settings of a user (ADR-0020):
// custom error pages, hotlink protection, an IP blocker, compression and
// browser caching. The panel stores them as JSON, so the tags matter.
type WebOptions struct {
	ErrorPages    map[string]string `json:"error_pages"` // status code -> URL path of the page, like "/errors/404.html"
	Hotlink       Hotlink           `json:"hotlink"`
	Blocked       []string          `json:"blocked"`  // addresses and networks refused
	Compress      bool              `json:"compress"` // gzip text responses
	CacheRules    []CacheRule       `json:"cache_rules"`
	ProtectedDirs []ProtectedDir    `json:"protected_dirs"` // folders behind a password
	Indexes       []string          `json:"indexes"`        // folders that list their files (USR-WEB-06); "/" = the whole site
	HSTS          HSTS              `json:"hsts"`           // over HTTPS (USR-SSL-05)
	Maintenance   Maintenance       `json:"maintenance"`    // the site answers "back soon" (USR-WEB-12)
	MimeTypes     []MimeType        `json:"mime_types"`     // content types of file types (USR-WEB-07)
	Handlers      []Handler         `json:"handlers"`       // what the server does with file types (USR-WEB-07)
	Env           []EnvVar          `json:"env"`            // environment variables of the site's scripts (USR-ADV-05)
	Preview       bool              `json:"preview"`        // the site also answers on a temporary name (USR-DOM-08)
	Microcache    bool              `json:"microcache"`     // Nginx in front keeps pages for a few seconds (ADM-WEB-09)
}

// EnvVar is an environment variable given to the site's scripts and apps.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Bounds of the environment variables (ADR-0076).
const (
	MaxEnvVars  = 50
	MaxEnvValue = 1024
)

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// envReserved are names, and starts of names, that a site may not set: the
// server's and the request's own variables and what changes how programs load.
var envReserved = []string{
	"LD_", "XCP_", "PHP", "APACHE_", "HTTP", "SSL_", "REMOTE_", "SERVER_", "REQUEST_", "DOCUMENT_", "SCRIPT_", "QUERY_", "CONTENT_",
	"GATEWAY_", "REDIRECT_", "PATH", "HOME", "USER", "LOGNAME", "SHELL", "IFS", "BASH", "PWD", "TMPDIR", "LANG", "LC_", "TZ", "ORIG_",
	"AUTH_TYPE", "CONTEXT_", "UNIQUE_ID", "PYTHON", "NODE_OPTIONS", "RUBY", "PERL", "GCONV_", "LOCALDOMAIN", "RES_OPTIONS", "HOSTALIASES",
}

func cleanEnv(in []EnvVar) ([]EnvVar, error) {
	if len(in) > MaxEnvVars {
		return nil, fmt.Errorf("at most %d environment variables", MaxEnvVars)
	}
	out := make([]EnvVar, 0, len(in))
	seen := map[string]bool{}
	for _, v := range in {
		name := strings.TrimSpace(v.Name)
		if !envNameRe.MatchString(name) {
			return nil, fmt.Errorf("environment variable %q: letters, digits and underscores, not starting with a digit, up to 64", v.Name)
		}
		up := strings.ToUpper(name)
		for _, r := range envReserved {
			if strings.HasPrefix(up, r) {
				return nil, fmt.Errorf("environment variable %s: names starting with %s belong to the server", name, r)
			}
		}
		if seen[name] {
			return nil, fmt.Errorf("environment variable %s is listed twice", name)
		}
		seen[name] = true
		if len(v.Value) > MaxEnvValue {
			return nil, fmt.Errorf("environment variable %s: the value is at most %d bytes", name, MaxEnvValue)
		}
		for _, r := range v.Value {
			if r < ' ' || r == 0x7f {
				return nil, fmt.Errorf("environment variable %s: the value has a control character or a new line", name)
			}
		}
		if strings.Contains(v.Value, "${") {
			return nil, fmt.Errorf("environment variable %s: ${...} is not allowed in a value", name)
		}
		out = append(out, EnvVar{Name: name, Value: v.Value})
	}
	slices.SortFunc(out, func(a, b EnvVar) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// MimeType gives files of some types a content type (Apache AddType).
type MimeType struct {
	Extensions []string `json:"extensions"`
	Type       string   `json:"type"`
}

// The handlers a file type can be given (USR-WEB-07, ADR-0075): run as PHP
// (the account's PHP-FPM pool), send as it is even when the type is
// normally run, or force a download.
const (
	HandlerPHP      = "php"
	HandlerStatic   = "static"
	HandlerDownload = "download"
)

// Handler tells the server what to do with files of some types.
type Handler struct {
	Extensions []string `json:"extensions"`
	Handler    string   `json:"handler"`
}

// Maintenance makes a site answer every request with 503 and a page that
// says it is down for maintenance (USR-WEB-12, ADR-0071), except for the
// addresses in Allow and for the certificate checks.
type Maintenance struct {
	Enabled      bool     `json:"enabled"`
	Title        string   `json:"title"`
	Message      string   `json:"message"`
	RetryMinutes int      `json:"retry_minutes"` // Retry-After, for browsers and search engines
	Allow        []string `json:"allow"`         // addresses and networks that see the site as usual
	HTML         string   `json:"html"`          // a page of the customer's own instead of title and message (ADR-0241)
	From         string   `json:"from"`          // RFC 3339, UTC: the page starts then; "" at once
	Until        string   `json:"until"`         // RFC 3339, UTC: the page ends then; "" when turned off
}

// Bounds of the maintenance page.
const (
	MaxMaintenanceTitle   = 80
	MaxMaintenanceMessage = 500
	MaxMaintenanceAllow   = 20
	MaxMaintenanceHTML    = 6000
	maxErrorDocumentLine  = 7800 // Apache reads configuration lines of up to 8 KB
	DefaultRetryMinutes   = 60
	MaxRetryMinutes       = 1440
)

// Default texts of the maintenance page.
const (
	DefaultMaintenanceTitle   = "Back soon"
	DefaultMaintenanceMessage = "This site is down for maintenance. Please try again in a little while."
)

// Clean checks the maintenance settings and returns them in their normal
// form, with the default texts where they are empty.
func (m Maintenance) Clean() (Maintenance, error) {
	out := Maintenance{Enabled: m.Enabled, Allow: []string{}}
	clean := func(field, s string, limit int) (string, error) {
		s = strings.Join(strings.Fields(s), " ") // one line: no new lines, tabs or runs of spaces
		if len([]rune(s)) > limit {
			return "", fmt.Errorf("maintenance %s: at most %d characters", field, limit)
		}
		for _, r := range s {
			if r < ' ' || r == 0x7f {
				return "", fmt.Errorf("maintenance %s: control characters are not allowed", field)
			}
		}
		return s, nil
	}
	var err error
	if out.Title, err = clean("title", m.Title, MaxMaintenanceTitle); err != nil {
		return out, err
	}
	if out.Message, err = clean("message", m.Message, MaxMaintenanceMessage); err != nil {
		return out, err
	}
	if out.Title == "" {
		out.Title = DefaultMaintenanceTitle
	}
	if out.Message == "" {
		out.Message = DefaultMaintenanceMessage
	}
	out.RetryMinutes = m.RetryMinutes
	if out.RetryMinutes == 0 {
		out.RetryMinutes = DefaultRetryMinutes
	}
	if out.RetryMinutes < 1 || out.RetryMinutes > MaxRetryMinutes {
		return out, fmt.Errorf("maintenance: the time to try again is 1 to %d minutes", MaxRetryMinutes)
	}
	if len(m.Allow) > MaxMaintenanceAllow {
		return out, fmt.Errorf("maintenance: at most %d addresses", MaxMaintenanceAllow)
	}
	for _, a := range m.Allow {
		p, err := addrOrPrefix(strings.TrimSpace(a))
		if err != nil {
			return out, fmt.Errorf("maintenance: %q is not an IP address or network", a)
		}
		s := p.String()
		if p.IsSingleIP() {
			s = p.Addr().String()
		}
		if p.Bits() == 0 {
			return out, fmt.Errorf("maintenance: %q would let everyone in", a)
		}
		if !slices.Contains(out.Allow, s) {
			out.Allow = append(out.Allow, s)
		}
	}
	out.HTML = strings.TrimSpace(strings.ReplaceAll(m.HTML, "\r", ""))
	if len(out.HTML) > MaxMaintenanceHTML {
		return out, fmt.Errorf("maintenance page: at most %d bytes", MaxMaintenanceHTML)
	}
	for _, r := range out.HTML {
		if (r < ' ' && r != '\n' && r != '\t') || r == 0x7f {
			return out, errors.New("maintenance page: control characters are not allowed")
		}
	}
	if len(out.page()) > maxErrorDocumentLine {
		return out, errors.New("maintenance page: too long once written on one line; make it shorter")
	}
	var from, until time.Time
	for _, w := range []struct {
		in  string
		out *string
		t   *time.Time
	}{{m.From, &out.From, &from}, {m.Until, &out.Until, &until}} {
		if s := strings.TrimSpace(w.in); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return out, fmt.Errorf("maintenance: %q is not a time like 2026-12-30T22:00:00Z", s)
			}
			*w.t, *w.out = t.UTC(), t.UTC().Format(time.RFC3339)
		}
	}
	if !from.IsZero() && !until.IsZero() && !until.After(from) {
		return out, errors.New("maintenance: the end must be after the start")
	}
	return out, nil
}

// maintenanceZone is the zone of Apache's %{TIME}: the server's own. Tests change it.
var maintenanceZone = time.Local

// apacheTime is an RFC 3339 time as Apache's %{TIME} writes it, in the server's zone.
func apacheTime(rfc3339 string) string {
	t, _ := time.Parse(time.RFC3339, rfc3339) // Clean checked it
	return t.In(maintenanceZone).Format("20060102150405")
}

// page is the maintenance page as the one line Apache's ErrorDocument takes:
// the text is escaped for HTML, then for the quoted directive.
func (m Maintenance) page() string {
	// In the quoted text of the directive only the backslash and the quote need a backslash.
	quote := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	if m.HTML != "" {
		// The customer's own markup (ADR-0241), on one line: each line break with its indent becomes a space.
		lines := strings.Split(m.HTML, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimSpace(l)
		}
		return quote.Replace(strings.Join(lines, " "))
	}
	esc := func(s string) string { return quote.Replace(html.EscapeString(s)) }
	return `<!doctype html><html lang=en><head><meta charset=utf-8><meta name=viewport content='width=device-width,initial-scale=1'><title>` + esc(m.Title) +
		`</title><style>body{font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;background:#f8fafc;color:#0f172a}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.6rem}p{color:#475569;line-height:1.5}</style></head><body><main><h1>` +
		esc(m.Title) + `</h1><p>` + esc(m.Message) + `</p></main></body></html>`
}

// HSTS tells browsers to use only HTTPS for the site (Strict-Transport-Security).
type HSTS struct {
	Enabled    bool `json:"enabled"`
	MaxAgeDays int  `json:"max_age_days"` // 1 to 730
	Subdomains bool `json:"subdomains"`   // includeSubDomains
	Preload    bool `json:"preload"`      // for the browsers' preload lists: needs subdomains and a year
}

// header is the Strict-Transport-Security value.
func (h HSTS) header() string {
	if !h.Enabled {
		return ""
	}
	v := fmt.Sprintf("max-age=%d", h.MaxAgeDays*86400)
	if h.Subdomains {
		v += "; includeSubDomains"
	}
	if h.Preload {
		v += "; preload"
	}
	return v
}

// Hotlink stops other sites from embedding this site's files.
type Hotlink struct {
	Enabled    bool     `json:"enabled"`
	Hosts      []string `json:"hosts"`       // other sites that may embed (this one always may)
	Extensions []string `json:"extensions"`  // protected file types: jpg, png, mp4, ...
	AllowEmpty bool     `json:"allow_empty"` // requests without a referrer (direct visits, privacy tools) pass
}

// ProtectedDir is a folder of the site that needs a user name and password
// (HTTP basic authentication). Hash is a bcrypt hash; the password itself is
// never stored.
type ProtectedDir struct {
	Path  string   `json:"path"`  // folder below the document root, like "/private"
	Realm string   `json:"realm"` // the prompt's title
	Users []HtUser `json:"users"`
	// Leech protection (USR-WEB-11, ADR-0196): a user who signs in from more
	// than MaxIPs addresses within LeechWindow is locked; 0 is off.
	MaxIPs int `json:"max_ips,omitempty"`
}

// HtUser is one login of a protected folder.
type HtUser struct {
	Name   string `json:"name"`
	Hash   string `json:"hash,omitempty"`
	Locked bool   `json:"locked,omitempty"` // by leech protection: left out of the password file
}

// Bounds of directory privacy.
const (
	MaxProtectedDirs  = 20
	MaxProtectedUsers = 30
	MaxLeechIPs       = 100
	LeechWindow       = 2 * time.Hour
)

var (
	htNameRe  = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,40}$`)
	htRealmRe = regexp.MustCompile(`^[A-Za-z0-9 ._-]{1,50}$`)
	bcryptRe  = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)
)

// CacheRule tells browsers to keep files of some types for Days.
type CacheRule struct {
	Extensions []string `json:"extensions"`
	Days       int      `json:"days"`
}

// Bounds of the web options.
const (
	MaxErrorPages   = 10
	MaxBlocked      = 200
	MaxHotlinkHosts = 50
	MaxExtensions   = 30
	MaxCacheRules   = 20
	MaxIndexDirs    = 20
	MaxMimeRules    = 20
)

// ErrorCodes are the statuses that can have a page of their own.
var ErrorCodes = []string{"400", "401", "403", "404", "500", "502", "503"}

var (
	errorPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{1,200}$`)
	extRe       = regexp.MustCompile(`^[a-z0-9]{1,10}$`)
	mimeRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]{0,60}/[a-z0-9][a-z0-9.+-]{0,60}$`)
)

func cleanExts(field string, in []string) ([]string, error) {
	if len(in) > MaxExtensions {
		return nil, fmt.Errorf("%s: at most %d file types", field, MaxExtensions)
	}
	out := make([]string, 0, len(in))
	for _, e := range in {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if !extRe.MatchString(e) {
			return nil, fmt.Errorf("%s: %q is not a file type like jpg", field, e)
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out, nil
}

// Clean checks the options and returns them in their normal form
// (lower-case, sorted, without duplicates).
func (o WebOptions) Clean() (WebOptions, error) {
	out := WebOptions{ErrorPages: map[string]string{}, Compress: o.Compress, Microcache: o.Microcache, Preview: o.Preview, Blocked: []string{}, CacheRules: []CacheRule{}}
	if len(o.ErrorPages) > MaxErrorPages {
		return out, fmt.Errorf("at most %d error pages", MaxErrorPages)
	}
	for code, p := range o.ErrorPages {
		if !slices.Contains(ErrorCodes, code) {
			return out, fmt.Errorf("error page %q: the codes are %s", code, strings.Join(ErrorCodes, ", "))
		}
		if p == "" {
			continue // unset
		}
		if !errorPathRe.MatchString(p) || strings.Contains(p, "..") || strings.Contains(p, "//") {
			return out, fmt.Errorf("error page %s: %q is not a clean URL path like /errors/%s.html", code, p, code)
		}
		out.ErrorPages[code] = p
	}
	if len(o.Blocked) > MaxBlocked {
		return out, fmt.Errorf("at most %d blocked addresses", MaxBlocked)
	}
	for _, b := range o.Blocked {
		p, err := addrOrPrefix(strings.TrimSpace(b))
		if err != nil {
			return out, fmt.Errorf("blocked %q: not an IP address or network", b)
		}
		if p.Bits() == 0 {
			return out, fmt.Errorf("blocked %q would block everyone", b)
		}
		s := p.String()
		if p.IsSingleIP() {
			s = p.Addr().String()
		}
		if !slices.Contains(out.Blocked, s) {
			out.Blocked = append(out.Blocked, s)
		}
	}
	h := o.Hotlink
	out.Hotlink = Hotlink{Enabled: h.Enabled, AllowEmpty: h.AllowEmpty, Hosts: []string{}, Extensions: []string{}}
	if len(h.Hosts) > MaxHotlinkHosts {
		return out, fmt.Errorf("at most %d allowed sites", MaxHotlinkHosts)
	}
	for _, host := range h.Hosts {
		n, err := validate.Domain(strings.TrimSpace(host))
		if err != nil {
			return out, fmt.Errorf("hotlink site %q is not a domain name", host)
		}
		if !slices.Contains(out.Hotlink.Hosts, n) {
			out.Hotlink.Hosts = append(out.Hotlink.Hosts, n)
		}
	}
	var err error
	if out.Hotlink.Extensions, err = cleanExts("hotlink", h.Extensions); err != nil {
		return out, err
	}
	if h.Enabled && len(out.Hotlink.Extensions) == 0 {
		return out, fmt.Errorf("hotlink protection needs at least one file type")
	}
	if len(o.CacheRules) > MaxCacheRules {
		return out, fmt.Errorf("at most %d caching rules", MaxCacheRules)
	}
	seen := map[string]bool{}
	for _, r := range o.CacheRules {
		if r.Days < 1 || r.Days > 365 {
			return out, fmt.Errorf("caching: days are 1 to 365")
		}
		exts, err := cleanExts("caching", r.Extensions)
		if err != nil {
			return out, err
		}
		if len(exts) == 0 {
			return out, fmt.Errorf("caching: a rule needs at least one file type")
		}
		for _, e := range exts {
			if seen[e] {
				return out, fmt.Errorf("caching: %s has two rules", e)
			}
			seen[e] = true
		}
		out.CacheRules = append(out.CacheRules, CacheRule{Extensions: exts, Days: r.Days})
	}
	if len(o.ProtectedDirs) > MaxProtectedDirs {
		return out, fmt.Errorf("at most %d protected folders", MaxProtectedDirs)
	}
	seenDir := map[string]bool{}
	out.ProtectedDirs = []ProtectedDir{}
	for _, d := range o.ProtectedDirs {
		if !errorPathRe.MatchString(d.Path) || strings.Contains(d.Path, "..") || strings.Contains(d.Path, "//") || d.Path == "/" {
			return out, fmt.Errorf("protected folder %q is not a clean folder like /private", d.Path)
		}
		d.Path = strings.TrimSuffix(d.Path, "/")
		if seenDir[d.Path] {
			return out, fmt.Errorf("protected folder %s is listed twice", d.Path)
		}
		seenDir[d.Path] = true
		if d.Realm == "" {
			d.Realm = "Restricted area"
		}
		if !htRealmRe.MatchString(d.Realm) {
			return out, fmt.Errorf("protected folder %s: the title is 1 to 50 letters, digits, spaces, . _ -", d.Path)
		}
		if len(d.Users) > MaxProtectedUsers {
			return out, fmt.Errorf("protected folder %s: at most %d users", d.Path, MaxProtectedUsers)
		}
		if d.MaxIPs < 0 || d.MaxIPs > MaxLeechIPs {
			return out, fmt.Errorf("protected folder %s: leech protection allows 1 to %d addresses (0: off)", d.Path, MaxLeechIPs)
		}
		seenUser := map[string]bool{}
		users := []HtUser{}
		for _, u := range d.Users {
			if !htNameRe.MatchString(u.Name) {
				return out, fmt.Errorf("protected folder %s: user name %q is 1 to 40 letters, digits and . _ @ -", d.Path, u.Name)
			}
			if !bcryptRe.MatchString(u.Hash) {
				return out, fmt.Errorf("protected folder %s: user %s has no valid password hash", d.Path, u.Name)
			}
			if seenUser[u.Name] {
				return out, fmt.Errorf("protected folder %s: user %s is listed twice", d.Path, u.Name)
			}
			seenUser[u.Name] = true
			users = append(users, u)
		}
		slices.SortFunc(users, func(a, b HtUser) int { return strings.Compare(a.Name, b.Name) })
		out.ProtectedDirs = append(out.ProtectedDirs, ProtectedDir{Path: d.Path, Realm: d.Realm, Users: users, MaxIPs: d.MaxIPs})
	}
	slices.SortFunc(out.ProtectedDirs, func(a, b ProtectedDir) int { return strings.Compare(a.Path, b.Path) })
	if len(o.Indexes) > MaxIndexDirs {
		return out, fmt.Errorf("at most %d folders with file lists", MaxIndexDirs)
	}
	out.Indexes = []string{}
	for _, p := range o.Indexes {
		p = strings.TrimSpace(p)
		if p != "/" {
			if !errorPathRe.MatchString(p) || strings.Contains(p, "..") || strings.Contains(p, "//") {
				return out, fmt.Errorf("file list folder %q is not a clean folder like /downloads", p)
			}
			p = strings.TrimSuffix(p, "/")
		}
		if !slices.Contains(out.Indexes, p) {
			out.Indexes = append(out.Indexes, p)
		}
	}
	slices.Sort(out.Indexes)
	out.HSTS = HSTS{}
	if o.HSTS.Enabled {
		h := o.HSTS
		if h.MaxAgeDays == 0 {
			h.MaxAgeDays = 180
		}
		if h.MaxAgeDays < 1 || h.MaxAgeDays > 730 {
			return out, fmt.Errorf("HSTS: the time is 1 to 730 days")
		}
		if h.Preload && (!h.Subdomains || h.MaxAgeDays < 365) {
			return out, fmt.Errorf("HSTS: preloading needs subdomains included and at least 365 days")
		}
		out.HSTS = h
	}
	slices.Sort(out.Blocked)
	slices.Sort(out.Hotlink.Hosts)
	slices.Sort(out.Hotlink.Extensions)
	var eerr error
	if out.Env, eerr = cleanEnv(o.Env); eerr != nil {
		return out, eerr
	}
	var terr error
	if out.MimeTypes, out.Handlers, terr = cleanTypes(o.MimeTypes, o.Handlers); terr != nil {
		return out, terr
	}
	var merr error
	if out.Maintenance, merr = o.Maintenance.Clean(); merr != nil {
		return out, merr
	}
	return out, nil
}

// cleanTypes checks the content types and handlers: each file type in at most
// one rule of its kind, known handlers, and nothing that would show a script's
// source (php and phtml are never sent as they are).
func cleanTypes(mt []MimeType, hs []Handler) ([]MimeType, []Handler, error) {
	if len(mt) > MaxMimeRules || len(hs) > MaxMimeRules {
		return nil, nil, fmt.Errorf("at most %d content type rules and %d handler rules", MaxMimeRules, MaxMimeRules)
	}
	outM, outH := []MimeType{}, []Handler{}
	seen := map[string]bool{}
	for _, r := range mt {
		exts, err := cleanExts("content type", r.Extensions)
		if err != nil {
			return nil, nil, err
		}
		if len(exts) == 0 {
			return nil, nil, fmt.Errorf("content type %q: name at least one file type", r.Type)
		}
		typ := strings.ToLower(strings.TrimSpace(r.Type))
		if !mimeRe.MatchString(typ) {
			return nil, nil, fmt.Errorf("content type %q is not like text/plain or application/x-custom", r.Type)
		}
		for _, e := range exts {
			if seen[e] {
				return nil, nil, fmt.Errorf("content type: file type %s is in two rules", e)
			}
			seen[e] = true
		}
		slices.Sort(exts)
		outM = append(outM, MimeType{Extensions: exts, Type: typ})
	}
	seen = map[string]bool{}
	for _, r := range hs {
		exts, err := cleanExts("handler", r.Extensions)
		if err != nil {
			return nil, nil, err
		}
		if len(exts) == 0 {
			return nil, nil, fmt.Errorf("handler %q: name at least one file type", r.Handler)
		}
		if !slices.Contains([]string{HandlerPHP, HandlerStatic, HandlerDownload}, r.Handler) {
			return nil, nil, fmt.Errorf("handler %q: use %s, %s or %s", r.Handler, HandlerPHP, HandlerStatic, HandlerDownload)
		}
		for _, e := range exts {
			if seen[e] {
				return nil, nil, fmt.Errorf("handler: file type %s is in two rules", e)
			}
			seen[e] = true
			if r.Handler == HandlerStatic && (e == "php" || e == "phtml") {
				return nil, nil, fmt.Errorf("handler: %s files cannot be sent as they are, that would show the code", e)
			}
		}
		slices.Sort(exts)
		outH = append(outH, Handler{Extensions: exts, Handler: r.Handler})
	}
	slices.SortFunc(outM, func(a, b MimeType) int { return strings.Compare(a.Extensions[0], b.Extensions[0]) })
	slices.SortFunc(outH, func(a, b Handler) int { return strings.Compare(a.Extensions[0], b.Extensions[0]) })
	return outM, outH, nil
}

// PHPExtensions are the extra file types the options have run as PHP, which
// the PHP-FPM pool must also accept.
func (o WebOptions) PHPExtensions() []string {
	var out []string
	for _, h := range o.Handlers {
		if h.Handler == HandlerPHP {
			out = append(out, h.Extensions...)
		}
	}
	return out
}

// directives renders the options that are not an access rule, for the body
// of a virtual host. Clean must have accepted them. host is the vhost's name.
func (o WebOptions) directives(host, socket string) string {
	var b strings.Builder
	if m := o.Maintenance; m.Enabled {
		// First, so that nothing else is tried: every request but the certificate checks, and the
		// addresses that may see the site, gets 503 with the page and a time to try again.
		b.WriteString("    RewriteEngine On\n")
		b.WriteString("    RewriteCond %{REQUEST_URI} !^/\\.well-known/acme-challenge/\n")
		if m.From != "" { // a window (ADR-0241): %{TIME} compares as text, digits of the same length
			fmt.Fprintf(&b, "    RewriteCond %%{TIME} >=%s\n", apacheTime(m.From))
		}
		if m.Until != "" {
			fmt.Fprintf(&b, "    RewriteCond %%{TIME} <%s\n", apacheTime(m.Until))
		}
		if len(m.Allow) > 0 {
			parts := make([]string, len(m.Allow))
			for i, a := range m.Allow {
				parts[i] = "%{REMOTE_ADDR} -ipmatch '" + a + "'"
			}
			fmt.Fprintf(&b, "    RewriteCond expr \"! ( %s )\"\n", strings.Join(parts, " || "))
		}
		b.WriteString("    RewriteRule ^ - [R=503,L]\n")
		fmt.Fprintf(&b, "    ErrorDocument 503 \"%s\"\n", m.page())
		fmt.Fprintf(&b, "    Header always set Retry-After \"%d\" \"expr=%%{REQUEST_STATUS} == 503\"\n", m.RetryMinutes*60)
	}
	for _, code := range ErrorCodes {
		if p := o.ErrorPages[code]; p != "" {
			fmt.Fprintf(&b, "    ErrorDocument %s \"%s\"\n", code, p)
		}
	}
	if o.Hotlink.Enabled && len(o.Hotlink.Extensions) > 0 {
		names := []string{regexp.QuoteMeta(strings.TrimPrefix(host, "*."))}
		for _, h := range o.Hotlink.Hosts {
			names = append(names, regexp.QuoteMeta(h))
		}
		b.WriteString("    RewriteEngine On\n")
		if o.Hotlink.AllowEmpty {
			b.WriteString("    RewriteCond %{HTTP_REFERER} !^$\n")
		}
		fmt.Fprintf(&b, "    RewriteCond %%{HTTP_REFERER} !^https?://([^/]+\\.)?(%s)(:[0-9]+)?(/|$) [NC]\n", strings.Join(names, "|"))
		fmt.Fprintf(&b, "    RewriteRule \"\\.(%s)$\" - [F,NC]\n", strings.Join(o.Hotlink.Extensions, "|"))
	}
	if o.Compress {
		b.WriteString("    <IfModule mod_deflate.c>\n        AddOutputFilterByType DEFLATE text/html text/plain text/css text/xml text/javascript application/javascript application/json application/xml image/svg+xml\n    </IfModule>\n")
	}
	for _, r := range o.CacheRules {
		fmt.Fprintf(&b, "    <IfModule mod_expires.c>\n        <FilesMatch \"\\.(%s)$\">\n            ExpiresActive On\n            ExpiresDefault \"access plus %d days\"\n        </FilesMatch>\n    </IfModule>\n", strings.Join(r.Extensions, "|"), r.Days)
	}
	for _, v := range o.Env {
		fmt.Fprintf(&b, "    SetEnv %s \"%s\"\n", v.Name, strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(v.Value))
	}
	for _, r := range o.MimeTypes {
		fmt.Fprintf(&b, "    AddType %s .%s\n", r.Type, strings.Join(r.Extensions, " ."))
	}
	for _, h := range o.Handlers {
		re := strings.Join(h.Extensions, "|")
		switch h.Handler {
		case HandlerPHP:
			if socket != "" {
				fmt.Fprintf(&b, "    <FilesMatch \"\\.(%s)$\">\n        SetHandler \"proxy:unix:%s|fcgi://localhost\"\n    </FilesMatch>\n", re, socket)
			}
		case HandlerStatic:
			fmt.Fprintf(&b, "    <FilesMatch \"\\.(%s)$\">\n        SetHandler None\n    </FilesMatch>\n", re)
		case HandlerDownload:
			fmt.Fprintf(&b, "    <FilesMatch \"\\.(%s)$\">\n        ForceType application/octet-stream\n        Header set Content-Disposition attachment\n    </FilesMatch>\n", re)
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// addrOrPrefix parses an address (a network of one) or a network.
func addrOrPrefix(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return p.Masked(), nil
}
