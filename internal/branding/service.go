// Package branding is the panel's white-label (ADM-UI-01, ADR-0046): a
// product name, colour, logo, favicon, footer and custom CSS. The admin's
// apply to everyone; a reseller's override them, field by field, for the
// reseller and its customers. The login page shows the admin's.
package branding

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // logos and favicons may be JPEG
	_ "image/png"  // or PNG
	neturl "net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bounds.
const (
	MaxName         = 40
	MaxFooter       = 200
	MaxLoginMessage = 500
	MaxCSS          = 20000
	MaxImage        = 256 << 10
	MaxImageSide    = 2048
	// AdminOwner names the admin's branding in asset paths.
	AdminOwner = "admin"
)

// Images.
const (
	ImageLogo    = "logo"
	ImageFavicon = "favicon"
)

// Service keeps the branding.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	Now   func() time.Time
	// hostOK refuses a panel host name that is the server's own or a website's; hostChanged
	// asks for the certificate (both set by main).
	hostOK      func(ctx context.Context, host string) error
	hostChanged func(ctx context.Context)
}

// NewService returns the branding service.
func NewService(db *store.DB, rec *audit.Recorder) *Service {
	return &Service{db: db, audit: rec, Now: time.Now}
}

// SetPanelHostPolicy connects the check of a panel host name and the request for its certificate (RSL-UI-01).
func (s *Service) SetPanelHostPolicy(ok func(ctx context.Context, host string) error, changed func(ctx context.Context)) {
	s.hostOK, s.hostChanged = ok, changed
}

// Settings are an owner's own values, as it edits them ("" = not set:
// the admin's, or XCP's, apply).
type Settings struct {
	ProductName  string  `json:"product_name"`
	Color        string  `json:"color"`
	Footer       string  `json:"footer"`
	LoginMessage string  `json:"login_message"` // the admin's only
	CustomCSS    string  `json:"custom_css"`
	Links        []Link  `json:"links"`    // in the menu of their pages (ADM-UI-04, RSL-UI-01); nil in a request: unchanged
	HelpURL      *string `json:"help_url"` // where the help links of the pages point (<address>/<page>); "" for none; nil in a request: unchanged
	HasLogo      bool    `json:"has_logo"`
	HasFavicon   bool    `json:"has_favicon"`
	// PanelHost is a reseller's own host name for the panel (customers sign in there and see its branding); nil in a request: unchanged.
	PanelHost       *string `json:"panel_host"`
	PanelHostStatus string  `json:"panel_host_status"`
	PanelHostDetail string  `json:"panel_host_detail"`
}

// View is the branding a page applies: values with the fallbacks done and
// where its images and styles are.
type View struct {
	ProductName  string   `json:"product_name"`
	Color        string   `json:"color"`
	Footer       string   `json:"footer"`
	LoginMessage string   `json:"login_message"`
	LogoURL      string   `json:"logo_url"`
	FaviconURL   string   `json:"favicon_url"`
	CSSURLs      []string `json:"css_urls"` // the admin's first, then the reseller's
	Links        []Link   `json:"links"`    // the reseller's if they have any, else the admin's
	HelpURL      string   `json:"help_url"` // the reseller's if they set one, else the admin's
}

// Link is an entry the menu of the pages gets (ADR-0083).
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Bounds of the links.
const (
	MaxLinks     = 8
	MaxLinkLabel = 40
	MaxLinkURL   = 300
)

func parseLinks(raw string) []Link {
	out := []Link{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// checkHelpURL validates the address the help links point at: a web address without a query or fragment (the page's name is
// added to it), kept without a final slash. Empty is allowed: no help links.
func checkHelpURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	u, err := neturl.Parse(raw)
	if err != nil || len(raw) > MaxLinkURL || strings.ContainsFunc(raw, unicode.IsSpace) ||
		(u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", badField("help_url", validate.CodeFormat, "an https:// or http:// address, without ? or #")
	}
	return raw, nil
}

// checkLinks validates links: a label, and a web address or a mail link, so a
// link cannot run script (no javascript: or data: addresses).
func checkLinks(in []Link) ([]Link, error) {
	if len(in) > MaxLinks {
		return nil, badField("links", validate.CodeTooLong, fmt.Sprintf("at most %d links", MaxLinks))
	}
	out := make([]Link, 0, len(in))
	for _, l := range in {
		label, err := oneLine("links", l.Label, MaxLinkLabel)
		if err != nil {
			return nil, err
		}
		if label == "" {
			return nil, badField("links", validate.CodeRequired, "every link needs a name")
		}
		raw := strings.TrimSpace(l.URL)
		u, err := neturl.Parse(raw)
		switch {
		case err != nil || len(raw) > MaxLinkURL || strings.ContainsFunc(raw, unicode.IsSpace):
			return nil, badField("links", validate.CodeFormat, "not a usable address: "+label)
		case (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil:
		case u.Scheme == "mailto" && u.Opaque != "" && strings.Contains(u.Opaque, "@"):
		default:
			return nil, badField("links", validate.CodeFormat, "use an https:// or http:// address, or mailto: ("+label+")")
		}
		out = append(out, Link{Label: label, URL: raw})
	}
	return out, nil
}

func owner(p *auth.Principal) (string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return "", nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return p.Login.ID, nil
	}
	return "", apperr.ErrForbidden
}

func badField(field, code, msg string) error {
	return &validate.Error{Field: field, Code: code, Message: msg}
}

func (s *Service) get(ctx context.Context, ownerID string) (*store.Branding, error) {
	b, err := store.BrandingOf(ctx, s.db.R, ownerID)
	if errors.Is(err, store.ErrNotFound) {
		return &store.Branding{OwnerID: ownerID}, nil
	}
	return b, err
}

// Get returns the caller's own settings.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (Settings, error) {
	o, err := owner(p)
	if err != nil {
		return Settings{}, err
	}
	b, err := s.get(ctx, o)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		ProductName: b.ProductName, Color: b.Color, Footer: b.Footer, LoginMessage: b.LoginMessage, CustomCSS: b.CustomCSS, Links: parseLinks(b.Links), HelpURL: &b.HelpURL,
		HasLogo: len(b.Logo) > 0, HasFavicon: len(b.Favicon) > 0,
		PanelHost: &b.PanelHost, PanelHostStatus: b.PanelStatus, PanelHostDetail: b.PanelDetail,
	}, nil
}

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func oneLine(field, v string, most int) (string, error) {
	v = strings.TrimSpace(v)
	if utf8.RuneCountInString(v) > most || strings.ContainsAny(v, "\r\n") {
		return "", badField(field, validate.CodeTooLong, fmt.Sprintf("at most %d characters on one line", most))
	}
	return v, nil
}

// Save stores the caller's text settings (not the images).
func (s *Service) Save(ctx context.Context, c auth.Client, p *auth.Principal, in Settings) (Settings, error) {
	o, err := owner(p)
	if err != nil {
		return Settings{}, err
	}
	b, err := s.get(ctx, o)
	if err != nil {
		return Settings{}, err
	}
	if b.ProductName, err = oneLine("product_name", in.ProductName, MaxName); err != nil {
		return Settings{}, err
	}
	if b.Footer, err = oneLine("footer", in.Footer, MaxFooter); err != nil {
		return Settings{}, err
	}
	b.Color = strings.ToLower(strings.TrimSpace(in.Color))
	if b.Color != "" && !colorRe.MatchString(b.Color) {
		return Settings{}, badField("color", validate.CodeFormat, "a colour like #2563eb")
	}
	msg := strings.TrimSpace(strings.ReplaceAll(in.LoginMessage, "\r\n", "\n"))
	if o != "" && msg != "" {
		return Settings{}, badField("login_message", validate.CodeFormat, "only the admin's login page has a message")
	}
	if utf8.RuneCountInString(msg) > MaxLoginMessage {
		return Settings{}, badField("login_message", validate.CodeTooLong, fmt.Sprintf("at most %d characters", MaxLoginMessage))
	}
	b.LoginMessage = msg
	css := strings.ReplaceAll(in.CustomCSS, "\r\n", "\n")
	switch {
	case len(css) > MaxCSS:
		return Settings{}, badField("custom_css", validate.CodeTooLong, fmt.Sprintf("at most %d bytes", MaxCSS))
	case strings.Contains(strings.ToLower(css), "@import"):
		return Settings{}, badField("custom_css", validate.CodeFormat, "@import is not allowed; put the rules here")
	case strings.ContainsRune(css, 0):
		return Settings{}, badField("custom_css", validate.CodeFormat, "not text")
	}
	b.CustomCSS = css
	if in.Links != nil {
		links, err := checkLinks(in.Links)
		if err != nil {
			return Settings{}, err
		}
		raw, err := json.Marshal(links)
		if err != nil {
			return Settings{}, err
		}
		b.Links = string(raw)
	}
	if in.HelpURL != nil {
		h, err := checkHelpURL(*in.HelpURL)
		if err != nil {
			return Settings{}, err
		}
		b.HelpURL = h
	}
	prevHost := b.PanelHost
	hostChanged := false
	if in.PanelHost != nil {
		host, err := s.checkPanelHost(ctx, o, *in.PanelHost)
		if err != nil {
			return Settings{}, err
		}
		hostChanged = host != prevHost
		b.PanelHost = host
	}
	b.UpdatedAt = s.Now().UTC()
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutBranding(ctx, tx, b); err != nil {
			return err
		}
		if hostChanged {
			// A new name has no certificate yet, and the old name's is of no use.
			if err := store.DeletePanelHostCert(ctx, tx, o); err != nil {
				return err
			}
			status := ""
			if b.PanelHost != "" {
				status = "pending"
			}
			if err := store.SetPanelHostStatus(ctx, tx, o, status, ""); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "branding.update", map[string]any{
			"product_name": b.ProductName, "color": b.Color, "footer": b.Footer, "css_bytes": len(b.CustomCSS), "links": len(parseLinks(b.Links)), "help_url": b.HelpURL, "panel_host": b.PanelHost,
		}))
	})
	if err != nil {
		return Settings{}, err
	}
	if hostChanged && b.PanelHost != "" && s.hostChanged != nil {
		s.hostChanged(ctx)
	}
	return s.Get(ctx, p)
}

func event(c auth.Client, p *auth.Principal, action string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "branding", TargetID: p.Login.ID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// SetImage stores (data not empty) or removes the caller's logo or
// favicon: a PNG or JPEG of at most 256 KiB and 2048 pixels a side. SVG
// is not taken: it can carry script.
func (s *Service) SetImage(ctx context.Context, c auth.Client, p *auth.Principal, which string, data []byte) (Settings, error) {
	o, err := owner(p)
	if err != nil {
		return Settings{}, err
	}
	if which != ImageLogo && which != ImageFavicon {
		return Settings{}, store.ErrNotFound
	}
	typ := ""
	if len(data) > 0 {
		if len(data) > MaxImage {
			return Settings{}, badField("data", validate.CodeTooLong, "at most 256 KiB")
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (format != "png" && format != "jpeg") {
			return Settings{}, badField("data", validate.CodeFormat, "a PNG or JPEG image")
		}
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxImageSide || cfg.Height > MaxImageSide {
			return Settings{}, badField("data", validate.CodeOutOfRange, fmt.Sprintf("at most %d pixels a side", MaxImageSide))
		}
		typ = "image/" + format
	}
	b, err := s.get(ctx, o)
	if err != nil {
		return Settings{}, err
	}
	if which == ImageLogo {
		b.Logo, b.LogoType = data, typ
	} else {
		b.Favicon, b.FaviconType = data, typ
	}
	b.UpdatedAt = s.Now().UTC()
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutBranding(ctx, tx, b); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "branding."+which, map[string]any{"bytes": len(data), "type": typ}))
	})
	if err != nil {
		return Settings{}, err
	}
	return s.Get(ctx, p)
}

// version is a short hash of what a branding serves, for cache-busting URLs.
func version(b *store.Branding) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%d|%d|%s", b.Color, b.CustomCSS, len(b.Logo), len(b.Favicon), b.UpdatedAt.Format(time.RFC3339Nano))
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func assetOwner(ownerID string) string {
	if ownerID == "" {
		return AdminOwner
	}
	return ownerID
}

func url(b *store.Branding, name string) string {
	return "/api/v1/branding/assets/" + assetOwner(b.OwnerID) + "/" + name + "?v=" + version(b)
}

// view merges brandings, the most specific last.
func view(chain ...*store.Branding) View {
	v := View{CSSURLs: []string{}, Links: []Link{}}
	for _, b := range chain {
		if b == nil {
			continue
		}
		if l := parseLinks(b.Links); len(l) > 0 {
			v.Links = l
		}
		if b.HelpURL != "" {
			v.HelpURL = b.HelpURL
		}
		if b.ProductName != "" {
			v.ProductName = b.ProductName
		}
		if b.Color != "" {
			v.Color = b.Color
		}
		if b.Footer != "" {
			v.Footer = b.Footer
		}
		if len(b.Logo) > 0 {
			v.LogoURL = url(b, ImageLogo)
		}
		if len(b.Favicon) > 0 {
			v.FaviconURL = url(b, ImageFavicon)
		}
		if b.Color != "" || b.CustomCSS != "" {
			v.CSSURLs = append(v.CSSURLs, url(b, "style.css"))
		}
	}
	return v
}

// Public is the branding of the login page: the admin's.
func (s *Service) Public(ctx context.Context) (View, error) {
	b, err := s.get(ctx, "")
	if err != nil {
		return View{}, err
	}
	v := view(b)
	v.LoginMessage = b.LoginMessage
	return v, nil
}

// Effective is what the caller's pages show: the admin's, with its
// reseller's (a customer of a reseller) or its own (a reseller) over it.
func (s *Service) Effective(ctx context.Context, p *auth.Principal) (View, error) {
	if p == nil {
		return View{}, apperr.ErrForbidden
	}
	admin, err := s.get(ctx, "")
	if err != nil {
		return View{}, err
	}
	resellerID := ""
	switch p.Login.Role {
	case store.RoleReseller:
		resellerID = p.Login.ID
	case store.RoleUser:
		if p.Login.AccountID != "" {
			a, err := s.db.AccountByID(ctx, p.Login.AccountID)
			if err != nil {
				return View{}, err
			}
			resellerID = a.OwnerID
		}
	}
	return s.over(ctx, admin, resellerID)
}

// Of is the branding of an owner's own pages: the admin's (""), or a reseller's over it.
func (s *Service) Of(ctx context.Context, ownerID string) (View, error) {
	admin, err := s.get(ctx, "")
	if err != nil {
		return View{}, err
	}
	return s.over(ctx, admin, ownerID)
}

func (s *Service) over(ctx context.Context, admin *store.Branding, resellerID string) (View, error) {
	if resellerID == "" {
		return view(admin), nil
	}
	r, err := s.get(ctx, resellerID)
	if err != nil {
		return View{}, err
	}
	return view(admin, r), nil
}

// Mail returns the product name and footer of an owner's messages to its
// customers ("" = the admin's): the reseller's over the admin's.
func (s *Service) Mail(ctx context.Context, ownerID string) (name, footer string) {
	admin, err := s.get(ctx, "")
	if err != nil {
		return "", ""
	}
	v := view(admin)
	if ownerID != "" {
		if r, err := s.get(ctx, ownerID); err == nil {
			v = view(admin, r)
		}
	}
	return v.ProductName, v.Footer
}

// Asset is a served image or stylesheet.
type Asset struct {
	Type string
	Data []byte
}

// lightness and chroma of Tailwind's blue scale, which the panel's
// accents use; a brand colour keeps these lightnesses (so text on it stays
// readable) with its own hue, chroma scaled from the 600 shade.
var scale = []struct {
	shade string
	l, c  float64
}{
	{"50", 97, .014},
	{"100", 93.2, .032},
	{"200", 88.2, .059},
	{"300", 80.9, .105},
	{"400", 70.7, .165},
	{"500", 62.3, .214},
	{"600", 54.6, .245},
	{"700", 48.8, .243},
	{"800", 42.4, .199},
	{"900", 37.9, .146},
	{"950", 28.2, .091},
}

// Stylesheet renders an owner's colour as CSS variables, then its CSS.
func Stylesheet(color, css string) string {
	var b strings.Builder
	b.WriteString("/* Branding (ADR-0046). */\n")
	if color != "" {
		b.WriteString(":root {\n")
		fmt.Fprintf(&b, "  --color-brand: oklch(from %s 54.6%% c h);\n", color)
		for _, s := range scale {
			fmt.Fprintf(&b, "  --color-blue-%s: oklch(from %s %.1f%% calc(c * %.3f) h);\n", s.shade, color, s.l, s.c/.245)
		}
		b.WriteString("}\n")
	}
	if css != "" {
		b.WriteString(css + "\n")
	}
	return b.String()
}

// AssetOf returns an owner's logo, favicon or stylesheet ("admin" names
// the admin). Anyone may fetch them: the login page needs the admin's,
// and they are no secret.
func (s *Service) AssetOf(ctx context.Context, ownerName, name string) (Asset, error) {
	o := ownerName
	switch o {
	case AdminOwner:
		o = ""
	case "":
		return Asset{}, store.ErrNotFound
	}
	b, err := store.BrandingOf(ctx, s.db.R, o)
	if err != nil {
		return Asset{}, err
	}
	switch name {
	case ImageLogo:
		if len(b.Logo) > 0 {
			return Asset{b.LogoType, b.Logo}, nil
		}
	case ImageFavicon:
		if len(b.Favicon) > 0 {
			return Asset{b.FaviconType, b.Favicon}, nil
		}
	case "style.css":
		return Asset{"text/css; charset=utf-8", []byte(Stylesheet(b.Color, b.CustomCSS))}, nil
	}
	return Asset{}, store.ErrNotFound
}

// checkPanelHost validates a panel host name: only a reseller has one, it is a
// plain host name that is not the server's own or a website's, and no one else has it.
func (s *Service) checkPanelHost(ctx context.Context, ownerID, host string) (string, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return "", nil
	}
	if ownerID == "" {
		return "", badField("panel_host", validate.CodeFormat, "only a reseller has a panel host name of its own; the server's is in the SSL settings")
	}
	host, err := validate.Domain(host)
	if err != nil || strings.HasPrefix(host, "*.") {
		return "", badField("panel_host", validate.CodeFormat, "a host name like panel.example.com")
	}
	if s.hostOK != nil {
		if err := s.hostOK(ctx, host); err != nil {
			return "", badField("panel_host", validate.CodeReserved, err.Error())
		}
	}
	if b, err := store.BrandingByPanelHost(ctx, s.db.R, host); err == nil && b.OwnerID != ownerID {
		return "", apperr.NewConflict("host_taken", host+" is already used as a panel host name")
	}
	return host, nil
}

// PublicFor is the branding of the login page: the admin's, or, for a reseller's
// own panel host name (host, as the client asked for it), the reseller's over
// the admin's, without the admin's login message.
func (s *Service) PublicFor(ctx context.Context, host string) (View, error) {
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	if r, err := store.BrandingByPanelHost(ctx, s.db.R, strings.ToLower(host)); err == nil {
		admin, err := s.get(ctx, "")
		if err != nil {
			return View{}, err
		}
		return view(admin, r), nil
	}
	return s.Public(ctx)
}
