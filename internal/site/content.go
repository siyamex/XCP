// Package site is a hosting provider's own public home page (ADR-0247): sections and pages the admin (or a reseller) writes in the
// panel, shown with a theme, with the live prices of the store, sign-in links and a status page. Pages are made on the server and
// carry no script.
package site

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/validate"
)

// Bounds of what is stored.
const (
	MaxSections = 24
	MaxItems    = 24
	MaxPages    = 30
	MaxText     = 5000
	MaxPageText = 60000
	MaxCSS      = 20000
	MaxImage    = 1 << 20
	MaxImages   = 60
)

// Section types.
const (
	Hero         = "hero"
	Domains      = "domains"
	Plans        = "plans"
	Features     = "features"
	Stats        = "stats"
	Logins       = "logins"
	Testimonials = "testimonials"
	FAQ          = "faq"
	Text         = "text"
	Banner       = "banner"
	Compare      = "compare" // a table: the first item names the columns, each other one is a row, with its cells between | in the text
	Contact      = "contact"
)

var sectionTypes = []string{Hero, Domains, Plans, Features, Stats, Logins, Testimonials, FAQ, Compare, Text, Banner, Contact}

// Content is all an owner writes.
type Content struct {
	Theme       string            `json:"theme"`
	Lang        string            `json:"lang"`    // of the text, like "en"
	Primary     string            `json:"primary"` // "" = the theme's
	Accent      string            `json:"accent"`
	Title       string            `json:"title"`       // of the browser tab; "" = the product name
	Description string            `json:"description"` // for search engines
	Notice      string            `json:"notice"`      // a line above the page; "" = none
	Sections    []Section         `json:"sections"`
	Pages       []Page            `json:"pages"`
	Links       []Link            `json:"links"` // more links in the menu
	Footer      string            `json:"footer"`
	Words       map[string]string `json:"words"` // the fixed words of the page, for another language (WordKeys)
	CSS         string            `json:"css"`
}

// Section is one block of the home page. Which fields it uses depends on its type.
type Section struct {
	Type       string `json:"type"`
	Hidden     bool   `json:"hidden"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	Button     string `json:"button"`
	ButtonURL  string `json:"button_url"`
	Button2    string `json:"button2"`
	Button2URL string `json:"button2_url"`
	Image      string `json:"image"`    // the id of an uploaded image; "" = none
	Featured   string `json:"featured"` // plans: the package that stands out
	Items      []Item `json:"items"`
}

// Item is an entry of a section: a feature, a figure, a question, a quote or a login.
type Item struct {
	Icon  string `json:"icon"`
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
}

// Page is a page of its own at /p/<slug>.
type Page struct {
	Slug   string `json:"slug"`
	Title  string `json:"title"`
	Text   string `json:"text"`
	Menu   bool   `json:"menu"` // in the menu above; every page is in the footer
	Hidden bool   `json:"hidden"`
}

// Link is an entry of the menu.
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

var (
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	langRe  = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`)
	slugRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,59}$`)
	idRe    = regexp.MustCompile(`^[0-9A-Z]{26}$`)
	themeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,39}$`)
)

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

// text checks one field: no control characters, one line unless lines, at most n characters.
func text(field string, v *string, n int, lines bool) error {
	*v = strings.TrimSpace(strings.ReplaceAll(*v, "\r\n", "\n"))
	if utf8.RuneCountInString(*v) > n || strings.ContainsFunc(*v, func(r rune) bool { return unicode.IsControl(r) && (r != '\n' || !lines) && r != '\t' }) {
		return bad(field, fmt.Sprintf("up to %d characters of plain text", n))
	}
	return nil
}

// CheckURL accepts what a link of the page may be: a web address, a mail or phone link, a page of this site (/…) or a place on it (#…).
func CheckURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 500 || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", bad("url", "not a usable address: "+raw)
	}
	switch {
	case (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil:
	case (u.Scheme == "mailto" || u.Scheme == "tel") && u.Opaque != "":
	case u.Scheme == "" && u.Host == "" && (strings.HasPrefix(raw, "#") || (strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.Contains(raw, `\`))):
	default:
		return "", bad("url", "use https://…, mailto:…, tel:…, /page or #section: "+raw)
	}
	return raw, nil
}

// Check cleans and validates c; what it returns is safe to store and to show.
func (c *Content) Check() error {
	if !themeRe.MatchString(c.Theme) {
		return bad("theme", "a theme's id")
	}
	if c.Lang == "" {
		c.Lang = "en"
	}
	if !langRe.MatchString(c.Lang) {
		return bad("lang", "a language code like en or pt-BR")
	}
	for f, v := range map[string]*string{"primary": &c.Primary, "accent": &c.Accent} {
		*v = strings.ToLower(strings.TrimSpace(*v))
		if *v != "" && !colorRe.MatchString(*v) {
			return bad(f, "a colour like #2563eb")
		}
	}
	for _, x := range []struct {
		f string
		v *string
		n int
	}{{"title", &c.Title, 120}, {"description", &c.Description, 300}, {"notice", &c.Notice, 200}, {"footer", &c.Footer, 300}} {
		if err := text(x.f, x.v, x.n, false); err != nil {
			return err
		}
	}
	if err := checkCSS(c.CSS); err != nil {
		return err
	}
	if len(c.Sections) > MaxSections || len(c.Pages) > MaxPages || len(c.Links) > 10 {
		return bad("sections", fmt.Sprintf("at most %d sections, %d pages and 10 links", MaxSections, MaxPages))
	}
	for i := range c.Sections {
		if err := c.Sections[i].check(); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for i := range c.Pages {
		p := &c.Pages[i]
		p.Slug = strings.ToLower(strings.TrimSpace(p.Slug))
		if !slugRe.MatchString(p.Slug) || seen[p.Slug] {
			return bad("slug", "each page needs its own address of small letters, digits and hyphens")
		}
		seen[p.Slug] = true
		if err := text("title", &p.Title, 120, false); err != nil {
			return err
		}
		if p.Title == "" {
			return bad("title", "every page needs a title")
		}
		if err := text("text", &p.Text, MaxPageText, true); err != nil {
			return err
		}
	}
	for i := range c.Links {
		if err := text("label", &c.Links[i].Label, 40, false); err != nil {
			return err
		}
		u, err := CheckURL(c.Links[i].URL)
		if err != nil {
			return err
		}
		if c.Links[i].Label == "" || u == "" {
			return bad("links", "every link needs a name and an address")
		}
		c.Links[i].URL = u
	}
	if c.Sections == nil {
		c.Sections = []Section{}
	}
	if c.Pages == nil {
		c.Pages = []Page{}
	}
	if c.Links == nil {
		c.Links = []Link{}
	}
	if c.Words == nil {
		c.Words = map[string]string{}
	}
	for k, v := range c.Words {
		if _, ok := Words[k]; !ok {
			return bad("words", "no such word: "+k)
		}
		if err := text("words", &v, 80, false); err != nil {
			return err
		}
		if v == "" || v == Words[k] {
			delete(c.Words, k)
		} else {
			c.Words[k] = v
		}
	}
	return nil
}

func (s *Section) check() error {
	if !slices.Contains(sectionTypes, s.Type) {
		return bad("type", "no such section: "+s.Type)
	}
	for _, x := range []struct {
		f string
		v *string
		n int
		l bool
	}{{"title", &s.Title, 160, false}, {"text", &s.Text, MaxText, true}, {"button", &s.Button, 60, false}, {"button2", &s.Button2, 60, false}, {"featured", &s.Featured, 60, false}} {
		if err := text(x.f, x.v, x.n, x.l); err != nil {
			return err
		}
	}
	if s.Image != "" && !idRe.MatchString(s.Image) {
		return bad("image", "an uploaded image")
	}
	for _, u := range []*string{&s.ButtonURL, &s.Button2URL} {
		v, err := CheckURL(*u)
		if err != nil {
			return err
		}
		*u = v
	}
	if len(s.Items) > MaxItems {
		return bad("items", fmt.Sprintf("at most %d entries", MaxItems))
	}
	if s.Items == nil {
		s.Items = []Item{}
	}
	for i := range s.Items {
		it := &s.Items[i]
		if it.Icon != "" && icons[it.Icon] == "" {
			it.Icon = ""
		}
		if err := text("title", &it.Title, 200, false); err != nil {
			return err
		}
		if err := text("text", &it.Text, 2000, true); err != nil {
			return err
		}
		v, err := CheckURL(it.URL)
		if err != nil {
			return err
		}
		it.URL = v
	}
	return nil
}

func checkCSS(css string) error {
	l := strings.ToLower(css)
	if len(css) > MaxCSS || strings.Contains(l, "@import") || strings.Contains(l, "</") || strings.ContainsRune(css, 0) {
		return bad("css", fmt.Sprintf("at most %d bytes of CSS, without @import", MaxCSS))
	}
	return nil
}

// Words are the fixed words of the pages, which the owner may put in another language.
var Words = map[string]string{
	"sign_in": "Sign in", "order": "Order now", "free": "Free", "popular": "Most popular", "search": "Search", "domain_placeholder": "yourname.com",
	"home": "Home", "status": "Status", "pages": "Pages", "customers": "Customers", "store": "Order", "webmail": "Webmail", "menu": "Menu", "skip": "Skip to content",
	"per_monthly": "/ month", "per_quarterly": "/ 3 months", "per_semiannually": "/ 6 months", "per_yearly": "/ year", "per_biennially": "/ 2 years", "per_triennially": "/ 3 years", "per_once": "once",
	"monthly": "Monthly", "quarterly": "3 months", "semiannually": "6 months", "yearly": "Yearly", "biennially": "2 years", "triennially": "3 years", "once": "One time",
	"setup": "setup fee", "trial": "days free", "unlimited": "Unlimited",
	"disk_mb": "disk space", "bandwidth_mb": "traffic a month", "mailboxes": "email accounts", "databases": "databases", "addon_domains": "extra domains", "ftp_accounts": "FTP accounts",
	"all_ok": "Everything is working", "some_down": "We are working on a problem", "current": "Now", "past": "Earlier", "planned": "Planned", "no_incidents": "Nothing to report.", "affects": "Affects", "ok": "Working", "down": "Problem",
	"sv_web": "Websites", "sv_mail": "Email", "sv_db": "Databases", "sv_dns": "Domain names (DNS)", "sv_ftp": "File transfer (FTP)", "sv_panel": "Control panel",
	"not_found": "This page does not exist.", "your_account": "Manage your hosting, invoices and tickets.", "your_mail": "Read your email in the browser.",
	"st_scheduled": "Planned", "st_investigating": "Looking into it", "st_identified": "Cause found", "st_monitoring": "Fixed, watching", "st_resolved": "Solved",
}

// Default is the page a provider starts from.
func Default(name string) Content {
	if name == "" {
		name = "Our hosting"
	}
	return Content{
		Theme:       "aurora",
		Lang:        "en",
		Description: "Fast web hosting with free SSL, email and one-click WordPress.",
		Sections: []Section{
			{Type: Hero, Title: "Web hosting that just works", Text: "Put your website, shop or blog online in minutes. Free SSL, email and daily care are included.", Button: "See plans", ButtonURL: "#plans", Button2: "Sign in", Button2URL: "/login", Items: []Item{}},
			{Type: Domains, Title: "Find your domain name", Items: []Item{}},
			{Type: Plans, Title: "Simple prices", Text: "Pick a plan. You can move to a bigger one at any time.", Items: []Item{}},
			{Type: Features, Title: "Everything you need", Items: []Item{
				{Icon: "bolt", Title: "Fast servers", Text: "Quick pages keep your visitors and help you in search results."},
				{Icon: "lock", Title: "Free SSL", Text: "Every site gets a certificate, renewed by itself."},
				{Icon: "download", Title: "One-click apps", Text: "WordPress, Joomla, a shop or a cloud drive: installed in a minute."},
				{Icon: "mail", Title: "Email on your name", Text: "Mailboxes at your own domain, on your phone and on the web."},
				{Icon: "archive", Title: "Backups", Text: "Download a copy or bring back a file when you need it."},
				{Icon: "chat", Title: "Real help", Text: "Ask us from the panel. A person answers."},
			}},
			{Type: FAQ, Title: "Questions people ask", Items: []Item{
				{Title: "How quickly is my account ready?", Text: "Usually within a minute after you pay."},
				{Title: "Can I use a domain I already have?", Text: "Yes. Point it to us, or move it here. We show you how."},
				{Title: "Can I change my plan later?", Text: "Yes. You pay only the difference for the time that is left."},
			}},
			{Type: Logins, Title: "Already a customer?", Items: []Item{}},
			{Type: Contact, Title: "Talk to us", Text: "Tell visitors here how to reach you.", Items: []Item{}},
		},
		Pages:  []Page{},
		Links:  []Link{{"Plans", "#plans"}, {"Features", "#features"}, {"Status", "/status"}},
		Footer: "© " + name,
		Words:  map[string]string{},
	}
}
