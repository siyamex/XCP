package site

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// baseVersion changes with base.css, so browsers may keep it for long.
var baseVersion = func() string {
	b, _ := embedded.ReadFile("themes/base.css")
	h := fnv.New64a()
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}()

func hostOnly(h string) string {
	if n, _, err := net.SplitHostPort(h); err == nil {
		h = n
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

// ownerAt is whose page a host name shows. On the panel's own address any name that is not a reseller's is the admins'; behind Apache
// only the server's name and the chosen domains are answered.
func (s *Service) ownerAt(ctx context.Context, host string, onPanel bool) (string, error) {
	if onPanel {
		if b, err := store.BrandingByPanelHost(ctx, s.db.R, host); err == nil {
			return b.OwnerID, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
		return "", nil
	}
	if host == strings.ToLower(s.Hostname(ctx)) {
		return "", nil
	}
	var o string
	err := s.db.R.QueryRowContext(ctx, `SELECT s.owner_id FROM provider_sites s JOIN domains d ON d.id = s.domain_id OR (d.parent_id = s.domain_id AND d.kind = 'alias')
		WHERE d.name IN (?, ?) LIMIT 1`, host, strings.TrimPrefix(host, "www.")).Scan(&o)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNoHost
	}
	return o, err
}

func (s *Service) panelFor(ctx context.Context, ownerID string) string {
	if ownerID != "" {
		if b, err := store.BrandingOf(ctx, s.db.R, ownerID); err == nil && b.PanelHost != "" && b.PanelStatus == "ok" {
			return s.Panel(ctx, b.PanelHost)
		}
	}
	return s.Panel(ctx, "")
}

func nonce() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return base64.StdEncoding.EncodeToString(b)
}

// headers sets the rules of a page: no script at all, pictures and styles from here only.
func headers(h http.Header, n, form, ancestors string) {
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; font-src 'self'; style-src 'self' 'nonce-"+n+"'; form-action 'self'"+form+"; base-uri 'none'; frame-ancestors "+ancestors)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	if ancestors == "'self'" {
		h.Set("X-Frame-Options", "SAMEORIGIN")
	} else {
		h.Set("X-Frame-Options", "DENY")
	}
}

// Serve answers r when it is for the home page, and says whether it did. The panel asks it before its own pages.
func (s *Service) Serve(w http.ResponseWriter, r *http.Request) bool { return s.serve(w, r, true) }

func (s *Service) serve(w http.ResponseWriter, r *http.Request, onPanel bool) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	ctx, p := r.Context(), strings.Trim(path.Clean("/"+r.URL.Path), "/")
	if a, ok := strings.CutPrefix(p, "site-assets/"); ok {
		s.asset(w, r, a)
		return true
	}
	host := hostOnly(r.Host)
	o, err := s.ownerAt(ctx, host, onPanel)
	if errors.Is(err, errNoHost) {
		return false
	}
	if err != nil {
		s.fail(w, err)
		return true
	}
	c, t, err := s.published(ctx, o)
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	if err != nil {
		s.fail(w, err)
		return true
	}
	l := where{origin: "https://" + r.Host}
	form := ""
	if !onPanel {
		l.panel = s.panelFor(ctx, o)
		form = " " + l.panel
	}
	switch p {
	case "robots.txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nAllow: /\nDisallow: /login\nDisallow: /api/\nSitemap: https://" + url.PathEscape(r.Host) + "/sitemap.xml\n")) //nolint:gosec // G705: plain text
		return true
	case "sitemap.xml":
		s.sitemap(w, "https://"+url.PathEscape(r.Host), c)
		return true
	case "home":
		p = ""
	}
	status := http.StatusOK
	v, err := s.page(ctx, o, c, t, p, l)
	if errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
		if v, err = s.page(ctx, o, c, t, "status", l); err == nil {
			v.Kind, v.Status, v.Heading, v.Title = "missing", nil, v.W["not_found"], v.Name
			v.Canonical = ""
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return false // a reseller who is suspended
	}
	if err == nil {
		v.Nonce = nonce()
		var b []byte
		if b, err = s.html(t, v); err == nil {
			headers(w.Header(), v.Nonce, form, "'none'")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(status)
			_, _ = w.Write(b) //nolint:gosec // G705: html/template's output
			return true
		}
	}
	s.fail(w, err)
	return true
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	s.Log.Error("the home page cannot be shown", "err", err)
	http.Error(w, "The page cannot be shown right now.", http.StatusInternalServerError)
}

func (s *Service) sitemap(w http.ResponseWriter, origin string, c *Content) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>` + origin + `/</loc></url>`)
	for _, p := range c.Pages { // slugs are small letters, digits and hyphens
		if !p.Hidden {
			b.WriteString("<url><loc>" + origin + "/p/" + p.Slug + "</loc></url>")
		}
	}
	b.WriteString("</urlset>\n")
	_, _ = w.Write([]byte(b.String()))
}

// asset serves base.css, theme/<id>/<file> and img/<id>.
func (s *Service) asset(w http.ResponseWriter, r *http.Request, name string) {
	var data []byte
	typ := ""
	if name == "base.css" {
		data, _ = embedded.ReadFile("themes/base.css")
		typ = themeTypes[".css"]
	} else if id, ok := strings.CutPrefix(name, "img/"); ok {
		_ = s.db.R.QueryRowContext(r.Context(), `SELECT type, data FROM provider_site_images WHERE id = ?`, id).Scan(&typ, &data)
	} else if rest, ok := strings.CutPrefix(name, "theme/"); ok {
		id, file, _ := strings.Cut(rest, "/")
		if t, err := s.theme(r.Context(), id); err == nil {
			data, typ = t.files[file], themeTypes[strings.ToLower(path.Ext(file))]
		}
	}
	if len(data) == 0 || typ == "" {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", typ)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox") // an SVG opened by itself runs nothing
	if r.URL.Query().Get("v") != "" || strings.HasPrefix(name, "img/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=300")
	}
	if r.Method != http.MethodHead {
		_, _ = w.Write(data) //nolint:gosec // G705: checked types, with nosniff and a sandbox
	}
}

// Preview shows the caller's draft, in the theme asked for, inside the editor.
func (s *Service) Preview(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	o, err := owner(p)
	if err != nil {
		return err
	}
	ctx, q := r.Context(), r.URL.Query()
	rw, err := s.row(ctx, o)
	if err != nil {
		return err
	}
	c, err := s.draft(ctx, o, rw)
	if err != nil {
		return err
	}
	l := where{preview: r.URL.Path + "?"}
	id := c.Theme
	if v := q.Get("theme"); v != "" {
		id = v
		if v != c.Theme { // another theme is shown in its own colours
			c.Primary, c.Accent = "", ""
		}
		l.preview += "theme=" + url.QueryEscape(v)
	}
	t, err := s.theme(ctx, id)
	if err != nil {
		return err
	}
	v, err := s.page(ctx, o, &c, t, strings.Trim(q.Get("page"), "/"), l)
	if err != nil {
		return err
	}
	v.Nonce = nonce()
	b, err := s.html(t, v)
	if err != nil {
		return err
	}
	headers(w.Header(), v.Nonce, "", "'self'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b) //nolint:gosec // G705: html/template's output
	return nil
}

// Public answers for Apache: the home page of the host name, or the way to the panel when it has none.
func (s *Service) Public() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/branding/assets/"); ok { // the logo and icon have the same address as on the panel
			o, name, _ := strings.Cut(rest, "/")
			a, err := s.branding.AssetOf(r.Context(), o, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", a.Type)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(a.Data)
			return
		}
		if s.serve(w, r, false) {
			return
		}
		if hostOnly(r.Host) == strings.ToLower(s.Hostname(r.Context())) {
			http.Redirect(w, r, s.Panel(r.Context(), "")+"/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
}

// ListenAndServe answers on Addr until ctx ends.
func (s *Service) ListenAndServe(ctx context.Context) error {
	srv := &http.Server{Addr: Addr, Handler: s.Public(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
