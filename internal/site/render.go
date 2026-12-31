package site

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/billing"
	"github.com/siyamex/XCP/internal/store"
)

// view is all a template gets. Its exported fields are what docs/guides/themes.md promises to theme authors.
type view struct {
	Kind        string // home, page, status or missing
	Lang, Dir   string
	Name        string // of the company
	Title       string // of the browser tab
	Description string
	Notice      string
	Logo        string
	Favicon     string
	Canonical   string
	BaseCSS     string
	ThemeCSS    string
	Vars        template.CSS // the colours
	CSS         template.CSS // the owner's
	Nonce       string
	Hero        string // center or split, of the theme
	Home        string
	Login       string
	Store       string
	StatusURL   string
	Menu        []Link
	FooterLinks []Link
	Footer      string
	Sections    []sectionView
	Heading     string // of a page
	Body        template.HTML
	Status      *statusView
	W           map[string]string // the fixed words
}

type sectionView struct {
	Type       string
	ID         string // the place a link like #plans goes to
	Title      string
	Text       template.HTML
	Button     string
	ButtonURL  string
	Button2    string
	Button2URL string
	Image      string
	Items      []itemView
	Groups     []planGroup // plans
	Cycles     []cycleView // plans: what a visitor can switch between; none when there is one
	Endings    []endingView
	Search     string   // domains: where the search form goes
	Head       tableRow // compare
	Rows       []tableRow
}

type itemView struct {
	Icon, Title string
	Text        template.HTML
	URL         string
}

type tableRow struct {
	Name  string
	Cells []string
}

// table reads a comparison; every row gets as many cells as the head has.
func (v *sectionView) table(items []Item) {
	for i, it := range items {
		r := tableRow{Name: it.Title}
		for _, c := range strings.Split(it.Text, "|") {
			r.Cells = append(r.Cells, strings.TrimSpace(c))
		}
		if i == 0 {
			v.Head = r
			continue
		}
		for len(r.Cells) < len(v.Head.Cells) {
			r.Cells = append(r.Cells, "")
		}
		r.Cells = r.Cells[:len(v.Head.Cells)]
		v.Rows = append(v.Rows, r)
	}
}

type planGroup struct {
	Name  string
	Plans []planView
}

type planView struct {
	Name     string
	Text     string
	Featured bool
	Prices   []priceView // one for each cycle of the section
	Setup    string
	Trial    int
	Limits   []limitView
}

type priceView struct {
	Cycle, Amount, Per, URL string
}

type cycleView struct {
	ID, Name string
	Checked  bool
}

type limitView struct{ Value, Name string }

type endingView struct{ Name, Price string }

type statusView struct {
	OK       bool
	Services []serviceView
	Planned  []incidentView
	Current  []incidentView
	Past     []incidentView
}

type serviceView struct {
	Name string
	OK   bool
}

type incidentView struct {
	Title, Impact, Status, Affects, When string
	Updates                              []updateView
}

type updateView struct {
	Status, When string
	Text         template.HTML
}

var cycleOrder = []string{"once", "monthly", "quarterly", "semiannually", "yearly", "biennially", "triennially"}

var limitOrder = []string{"disk_mb", "bandwidth_mb", "mailboxes", "databases", "addon_domains", "ftp_accounts"}

// symbols of the currencies most stores use; another is written as its code.
var symbols = map[string]string{"usd": "$", "eur": "€", "gbp": "£", "inr": "₹", "aud": "A$", "cad": "C$", "nzd": "NZ$", "sgd": "S$", "brl": "R$", "try": "₺", "ils": "₪", "php": "₱", "ngn": "₦", "uah": "₴"}

func money(minor int64, cur string) string {
	n := fmt.Sprintf("%d.%02d", minor/100, minor%100)
	n = strings.TrimSuffix(n, ".00")
	if s := symbols[cur]; s != "" {
		return s + n
	}
	return strings.ToUpper(cur) + " " + n
}

func size(mb int64) string {
	if mb >= 1024 {
		return strconv.FormatFloat(math.Round(float64(mb)/1024*10)/10, 'f', -1, 64) + " GB"
	}
	return strconv.FormatInt(mb, 10) + " MB"
}

// onColor is the readable text colour on a colour: white or near black.
func onColor(hex string) string {
	n, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil {
		return "#ffffff"
	}
	lin := func(v uint64) float64 {
		c := float64(v&255) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	if 0.2126*lin(n>>16)+0.7152*lin(n>>8)+0.0722*lin(n) > 0.3 {
		return "#111827"
	}
	return "#ffffff"
}

// where says how links are written for the page being made.
type where struct {
	panel   string // put before the panel's own pages; "" on the panel itself
	origin  string // the site's own address, for the canonical link
	preview string // the editor's preview: the address of the preview, with its theme; other links go nowhere
}

// href turns an address of the content into the one to write in the page.
func (l where) href(u string) string {
	own := u == "/" || u == "/status" || strings.HasPrefix(u, "/p/") || strings.HasPrefix(u, "/#")
	switch {
	case strings.HasPrefix(u, "#") || strings.HasPrefix(u, "/site-assets/") || u == "":
		return u
	case l.preview != "" && own:
		return l.preview + "&page=" + url.QueryEscape(strings.TrimPrefix(strings.SplitN(u, "#", 2)[0], "/"))
	case l.preview != "":
		return "#"
	case own || !strings.HasPrefix(u, "/"):
		return u
	}
	return l.panel + u
}

func (t *theme) render(w io.Writer, v *view) error {
	return t.tmpl.ExecuteTemplate(w, "base.html", v)
}

var rtl = []string{"ar", "he", "fa", "ur", "dv", "ps", "ckb", "yi"}

// page builds what the templates show for path ("", "p/<slug>" or "status"); ErrNotFound for another.
func (s *Service) page(ctx context.Context, ownerID string, c *Content, t *theme, path string, l where) (*view, error) {
	br, err := s.branding.Of(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	seller := ""
	if ownerID != "" {
		lg, err := s.db.LoginByID(ctx, ownerID)
		if err != nil {
			return nil, err
		}
		if lg.Status != store.LoginActive {
			return nil, store.ErrNotFound
		}
		seller = lg.Username
	}
	words := map[string]string{}
	for k, w := range Words {
		words[k] = cmp.Or(c.Words[k], w)
	}
	shop := "/store"
	if seller != "" {
		shop += "?seller=" + url.QueryEscape(seller)
	}
	v := &view{
		Lang: c.Lang, Dir: "ltr", Name: cmp.Or(br.ProductName, "XCP"), Description: c.Description, Notice: c.Notice, Logo: br.LogoURL, Favicon: br.FaviconURL,
		BaseCSS: "/site-assets/base.css?v=" + baseVersion, ThemeCSS: "/site-assets/theme/" + t.ID + "/style.css?v=" + t.Version,
		CSS: template.CSS(c.CSS), Hero: t.Hero, //nolint:gosec // G203: checkCSS keeps it inside the style element
		Home: l.href("/"), Login: l.href("/login"), Store: l.href(shop), StatusURL: l.href("/status"), Footer: c.Footer, W: words,
	}
	if code, _, _ := strings.Cut(c.Lang, "-"); slices.Contains(rtl, code) {
		v.Dir = "rtl"
	}
	primary, accent := cmp.Or(c.Primary, t.Primary), cmp.Or(c.Accent, t.Accent)
	v.Vars = template.CSS(fmt.Sprintf(":root{--primary:%s;--on-primary:%s;--accent:%s;--on-accent:%s}", primary, onColor(primary), accent, onColor(accent))) //nolint:gosec // G203: checked colours
	v.Title = cmp.Or(c.Title, v.Name)
	if l.origin != "" {
		v.Canonical = l.origin + "/" + path
	}
	for _, p := range c.Pages {
		if p.Hidden {
			continue
		}
		k := Link{p.Title, l.href("/p/" + p.Slug)}
		if p.Menu {
			v.Menu = append(v.Menu, k)
		}
		v.FooterLinks = append(v.FooterLinks, k)
	}
	secs, err := s.sections(ctx, c, ownerID, seller, l, words)
	if err != nil {
		return nil, err
	}
	// gone: a link to a section visitors do not see, such as the prices while nothing is for sale.
	gone := func(u string) bool {
		id, ok := strings.CutPrefix(u, "#")
		return ok && l.preview == "" && slices.Contains(sectionTypes, id) && !slices.ContainsFunc(secs, func(x sectionView) bool { return x.ID == id })
	}
	for i := range secs {
		if gone(secs[i].ButtonURL) {
			secs[i].Button = ""
		}
		if gone(secs[i].Button2URL) {
			secs[i].Button2 = ""
		}
	}
	for _, k := range c.Links {
		if gone(k.URL) {
			continue
		}
		if path != "" && strings.HasPrefix(k.URL, "#") {
			k.URL = "/" + k.URL
		}
		v.Menu = append(v.Menu, Link{k.Label, l.href(k.URL)})
	}
	switch path {
	case "":
		v.Kind, v.Sections = "home", secs
	case "status":
		v.Kind, v.Heading = "status", words["status"]
		v.Title = words["status"] + " · " + v.Name
		if v.Status, err = s.status(ctx, ownerID, words, l); err != nil {
			return nil, err
		}
	default:
		slug, ok := strings.CutPrefix(path, "p/")
		i := slices.IndexFunc(c.Pages, func(p Page) bool { return p.Slug == slug && (!p.Hidden || l.preview != "") })
		if !ok || i < 0 {
			return nil, store.ErrNotFound
		}
		v.Kind, v.Heading, v.Body = "page", c.Pages[i].Title, Markup(c.Pages[i].Text, l.href)
		v.Title = c.Pages[i].Title + " · " + v.Name
	}
	return v, nil
}

func (s *Service) sections(ctx context.Context, c *Content, ownerID, seller string, l where, words map[string]string) ([]sectionView, error) {
	out := []sectionView{}
	seen := map[string]int{}
	for i := range c.Sections {
		x := &c.Sections[i]
		if x.Hidden {
			continue
		}
		seen[x.Type]++
		v := sectionView{Type: x.Type, ID: x.Type, Title: x.Title, Text: Markup(x.Text, l.href), Button: x.Button, ButtonURL: l.href(x.ButtonURL), Button2: x.Button2, Button2URL: l.href(x.Button2URL)}
		if n := seen[x.Type]; n > 1 {
			v.ID += "-" + strconv.Itoa(n)
		}
		if x.Image != "" {
			v.Image = "/site-assets/img/" + x.Image
		}
		for _, it := range x.Items {
			v.Items = append(v.Items, itemView{it.Icon, it.Title, Markup(it.Text, l.href), l.href(it.URL)})
		}
		switch x.Type {
		case Compare:
			v.table(x.Items)
		case Plans:
			sctx, err := s.billing.Seller(ctx, seller)
			if err != nil {
				return nil, err
			}
			ps, err := s.billing.Catalogue(sctx)
			if err != nil {
				return nil, err
			}
			if len(ps) == 0 && l.preview == "" {
				continue // nothing is for sale: no empty price list for visitors
			}
			v.plans(ps, x.Featured, seller, l, words)
		case Domains:
			if ownerID != "" {
				continue // only the server's own store sells domains
			}
			ds, err := s.billing.DomainsForSale(ctx)
			if err != nil {
				return nil, err
			}
			free, err := s.Offered(ctx)
			if err != nil {
				return nil, err
			}
			if len(ds)+len(free) == 0 && l.preview == "" {
				continue
			}
			for _, n := range free {
				v.Endings = append(v.Endings, endingView{"." + n, words["free"]})
			}
			for _, d := range ds[:min(len(ds), 8)] {
				v.Endings = append(v.Endings, endingView{"." + d.TLD, money(d.PriceMinor, d.Currency)})
			}
			v.Search = l.href("/store")
		case Logins:
			if len(v.Items) == 0 {
				v.Items = []itemView{{"user", words["customers"], Markup(words["your_account"], l.href), l.href("/login")}}
				if ownerID == "" {
					v.Items = append(v.Items, itemView{"mail", words["webmail"], Markup(words["your_mail"], l.href), l.href(s.Panel(ctx, "") + "/webmail/")})
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// plans fills a price list: every plan shows a price for every cycle a visitor can pick, its own default where it is not sold on that one.
func (v *sectionView) plans(ps []billing.Plan, featured, seller string, l where, words map[string]string) {
	used := map[string]bool{}
	for i := range ps {
		if len(ps[i].Cycles) == 0 {
			ps[i].Cycles = []billing.CyclePrice{{Cycle: ps[i].Cycle, PriceMinor: ps[i].PriceMinor}}
		}
		for _, c := range ps[i].Cycles {
			used[c.Cycle] = true
		}
	}
	slices.SortStableFunc(ps, func(a, b billing.Plan) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.PriceMinor, b.PriceMinor))
	})
	cycles := slices.DeleteFunc(slices.Clone(cycleOrder), func(c string) bool { return !used[c] })
	if len(cycles) > 1 {
		first := ps[0].Cycle
		for _, c := range cycles {
			v.Cycles = append(v.Cycles, cycleView{c, words[c], c == first})
		}
	}
	for _, p := range ps {
		if n := len(v.Groups); n == 0 || v.Groups[n-1].Name != p.Category {
			v.Groups = append(v.Groups, planGroup{Name: p.Category})
		}
		pv := planView{Name: p.Name, Text: p.Blurb, Featured: p.PackageID == featured, Trial: p.TrialDays}
		if p.SetupMinor > 0 {
			pv.Setup = money(p.SetupMinor, p.Currency)
		}
		for _, c := range cycles {
			at, amount := p.Cycle, p.PriceMinor
			if i := slices.IndexFunc(p.Cycles, func(x billing.CyclePrice) bool { return x.Cycle == c }); i >= 0 {
				at, amount = c, p.Cycles[i].PriceMinor
			}
			q := url.Values{"package": {p.PackageID}, "cycle": {at}}
			if seller != "" {
				q.Set("seller", seller)
			}
			pr := priceView{Cycle: c, Amount: money(amount, p.Currency), Per: words["per_"+at], URL: l.href("/store?" + q.Encode())}
			if amount == 0 {
				pr.Amount, pr.Per = words["free"], ""
			}
			pv.Prices = append(pv.Prices, pr)
		}
		for _, k := range limitOrder {
			n, ok := p.Limits[k]
			switch {
			case !ok || (n != nil && *n == 0):
			case n == nil:
				pv.Limits = append(pv.Limits, limitView{words["unlimited"], words[k]})
			case strings.HasSuffix(k, "_mb"):
				pv.Limits = append(pv.Limits, limitView{size(*n), words[k]})
			default:
				pv.Limits = append(pv.Limits, limitView{strconv.FormatInt(*n, 10), words[k]})
			}
		}
		g := &v.Groups[len(v.Groups)-1]
		g.Plans = append(g.Plans, pv)
	}
}

// publicServices are what the status page calls the server's services: a word, and the services behind it.
var publicServices = []struct {
	word string
	ids  []string
}{{"sv_web", []string{"web"}}, {"sv_mail", []string{"mta", "imap"}}, {"sv_db", []string{"db"}}, {"sv_dns", []string{"dns"}}, {"sv_ftp", []string{"ftp", "ftpauth"}}, {"sv_panel", []string{"panel-api", "agent"}}}

func (s *Service) status(ctx context.Context, ownerID string, words map[string]string, l where) (*statusView, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT key FROM alerts WHERE kind = 'service_down' AND resolved_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	down := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		down = append(down, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := &statusView{OK: true}
	for _, p := range publicServices {
		ok := !slices.ContainsFunc(p.ids, func(id string) bool { return slices.Contains(down, id) })
		out.OK = out.OK && ok
		out.Services = append(out.Services, serviceView{words[p.word], ok})
	}
	now := s.Now()
	is, err := s.incidents(ctx, ownerID, now.Add(-pastIncidents))
	if err != nil {
		return nil, err
	}
	when := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") + " UTC" }
	for _, i := range is {
		v := incidentView{Title: i.Title, Impact: i.Impact, Status: words["st_"+i.Status], Affects: i.Affects, When: when(i.StartsAt)}
		if i.EndedAt != nil {
			v.When += " – " + when(*i.EndedAt)
		}
		for _, u := range i.Updates {
			v.Updates = append(v.Updates, updateView{words["st_"+u.Status], when(u.At), Markup(u.Body, l.href)})
		}
		switch {
		case i.EndedAt != nil:
			out.Past = append(out.Past, v)
		case i.Status == "scheduled":
			out.Planned = append(out.Planned, v)
		default:
			out.Current = append(out.Current, v)
			out.OK = false
		}
	}
	return out, nil
}

// published is what visitors of an owner see, with its theme; ErrNotFound when there is no page or it is off.
func (s *Service) published(ctx context.Context, ownerID string) (*Content, *theme, error) {
	r, err := s.row(ctx, ownerID)
	if err != nil {
		return nil, nil, err
	}
	if !r.enabled || r.published == "" {
		return nil, nil, store.ErrNotFound
	}
	var c Content
	if err := json.Unmarshal([]byte(r.published), &c); err != nil {
		return nil, nil, err
	}
	t, err := s.theme(ctx, c.Theme)
	if err != nil {
		s.Log.Error("the home page's theme cannot be used: the default one is shown", "theme", c.Theme, "err", err)
		t = s.builtin["aurora"]
	}
	return &c, t, nil
}

// html renders a page to a buffer, so a mistake in a theme gives an error and not half a page. An uploaded theme that fails is replaced by the default.
func (s *Service) html(t *theme, v *view) ([]byte, error) {
	var b bytes.Buffer
	err := t.render(&b, v)
	if err != nil && t != s.builtin[t.ID] {
		s.Log.Error("a theme failed: the default one is shown", "theme", t.ID, "err", err)
		b.Reset()
		d := s.builtin["aurora"]
		v.ThemeCSS, v.Hero = "/site-assets/theme/aurora/style.css?v="+d.Version, d.Hero
		err = d.render(&b, v)
	}
	return b.Bytes(), err
}

// samplePages are pages with something in every place, to try a theme on.
func samplePages() []*view {
	words := Words
	base := func(kind string) *view {
		return &view{
			Kind: kind, Lang: "en", Dir: "ltr", Name: "Example", Title: "Example", Description: "d", Notice: "n", Logo: "/l", Favicon: "/f", Canonical: "https://example.com/", BaseCSS: "/b", ThemeCSS: "/t",
			Hero: "split", Home: "/", Login: "/login", Store: "/store", StatusURL: "/status", Menu: []Link{{"A", "/a"}}, FooterLinks: []Link{{"A", "/a"}}, Footer: "f", W: words,
		}
	}
	home := base("home")
	for _, t := range sectionTypes {
		x := sectionView{Type: t, ID: t, Title: "T", Text: "x", Button: "b", ButtonURL: "/", Button2: "c", Button2URL: "/", Items: []itemView{{"check", "T", "x", "/"}, {}}}
		switch t {
		case Plans:
			n := int64(1)
			x.plans([]billing.Plan{{
				PackageID: "a", Name: "A", Cycle: "monthly", PriceMinor: 500, Currency: "usd", SetupMinor: 100, TrialDays: 3, Limits: map[string]*int64{"disk_mb": &n, "mailboxes": nil},
				Cycles: []billing.CyclePrice{{Cycle: "monthly", PriceMinor: 500}, {Cycle: "yearly", PriceMinor: 5000}},
			}, {PackageID: "b", Name: "B", Cycle: "monthly", Category: "Z", Currency: "xxx"}}, "a", "", where{}, words)
		case Compare:
			x.table([]Item{{Title: "h", Text: "A | B"}, {Title: "r", Text: "1"}, {Title: "s", Text: "1|2|3"}})
		case Domains:
			x.Endings, x.Search = []endingView{{".com", "$10"}}, "/store"
		}
		home.Sections = append(home.Sections, x)
		x.Image = "/i"
		home.Sections = append(home.Sections, x)
	}
	page := base("page")
	page.Heading, page.Body = "T", "x"
	st := base("status")
	in := []incidentView{{"T", "major", "s", "a", "w", []updateView{{"s", "w", "x"}}}}
	st.Heading, st.Status = "S", &statusView{Services: []serviceView{{"W", true}, {"D", false}}, Planned: in, Current: in, Past: in}
	return []*view{home, page, st, base("missing")}
}

var errNoHost = errors.New("no home page for this name")
