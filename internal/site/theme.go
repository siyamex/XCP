package site

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

//go:embed themes
var embedded embed.FS

// MaxTheme bounds an uploaded theme: the zip, and what it unpacks to.
const (
	MaxTheme      = 5 << 20
	maxThemeFiles = 200
	maxThemes     = 30
)

// Manifest is a theme's theme.json.
type Manifest struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Author      string `json:"author"`
	Description string `json:"description"`
	Primary     string `json:"primary"`
	Accent      string `json:"accent"`
	Hero        string `json:"hero"` // center or split
}

// Theme is a manifest and where it comes from.
type Theme struct {
	Manifest
	Custom bool `json:"custom"` // uploaded, not part of the panel
}

type theme struct {
	Manifest
	files map[string][]byte
	tmpl  *template.Template
}

// themeTypes are the files a theme may hold. No scripts: the pages share the panel's address, so none may run there.
var themeTypes = map[string]string{
	".css": "text/css; charset=utf-8", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
	".svg": "image/svg+xml", ".woff2": "font/woff2", ".woff": "font/woff", ".ttf": "font/ttf",
	".html": "", ".json": "", ".md": "", ".txt": "", // read by the panel or by people, never served
}

var versionRe = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){0,2}$`)

var funcs = template.FuncMap{
	// args hands a block one of the page's sections (S) with the fixed words (W).
	"args": func(s any, w map[string]string) map[string]any { return map[string]any{"S": s, "W": w} },
	"icon": func(name string) template.HTML {
		p := icons[name]
		if p == "" {
			p = icons["check"]
		}
		return template.HTML(`<svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + p + `</svg>`) //nolint:gosec // G203: our own drawings
	},
}

func base() *template.Template {
	return template.Must(template.New("base.html").Funcs(funcs).ParseFS(embedded, "themes/base.html"))
}

// loadTheme reads a theme's files: a manifest, a stylesheet, and perhaps home.html, whose templates replace those of base.html.
func loadTheme(files map[string][]byte) (*theme, error) {
	t := &theme{files: files}
	if err := json.Unmarshal(files["theme.json"], &t.Manifest); err != nil {
		return nil, bad("theme", "theme.json is missing or not valid JSON")
	}
	switch {
	case !themeRe.MatchString(t.ID):
		return nil, bad("theme", `theme.json: "id" is 2 to 40 small letters, digits and hyphens`)
	case t.Name == "" || utf8.RuneCountInString(t.Name) > 60 || !versionRe.MatchString(t.Version):
		return nil, bad("theme", `theme.json: a "name" and a "version" like 1.0.0 are needed`)
	case !colorRe.MatchString(t.Primary) || !colorRe.MatchString(t.Accent):
		return nil, bad("theme", `theme.json: "primary" and "accent" are colours like #2563eb`)
	case len(files["style.css"]) == 0:
		return nil, bad("theme", "style.css is missing")
	}
	if t.Hero != "split" {
		t.Hero = "center"
	}
	b := base()
	if h := files["home.html"]; h != nil {
		if _, err := b.New("home.html").Parse(string(h)); err != nil {
			return nil, bad("theme", "home.html: "+err.Error())
		}
	}
	t.tmpl = b
	return t, nil
}

func builtins() (map[string]*theme, []string, error) {
	ds, err := fs.ReadDir(embedded, "themes")
	if err != nil {
		return nil, nil, err
	}
	out, order := map[string]*theme{}, []string{}
	for _, d := range ds {
		if !d.IsDir() {
			continue
		}
		files := map[string][]byte{}
		fsys, _ := fs.Sub(embedded, "themes/"+d.Name())
		if err := fs.WalkDir(fsys, ".", func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			files[p], err = fs.ReadFile(fsys, p)
			return err
		}); err != nil {
			return nil, nil, err
		}
		t, err := loadTheme(files)
		if err != nil {
			return nil, nil, fmt.Errorf("theme %s: %w", d.Name(), err)
		}
		out[t.ID] = t
		order = append(order, t.ID)
	}
	slices.Sort(order)
	if i := slices.Index(order, "aurora"); i > 0 { // the default first
		order = slices.Insert(slices.Delete(order, i, i+1), 0, "aurora")
	}
	return out, order, nil
}

// unzipTheme reads an uploaded theme. A single folder around everything is taken off.
func unzipTheme(data []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, bad("theme", "not a zip file")
	}
	if len(zr.File) > maxThemeFiles {
		return nil, bad("theme", fmt.Sprintf("at most %d files", maxThemeFiles))
	}
	prefix := ""
	for _, f := range zr.File {
		if path.Base(f.Name) == "theme.json" && strings.Count(f.Name, "/") == 1 {
			prefix = path.Dir(f.Name) + "/"
		}
	}
	files, left := map[string][]byte{}, int64(4*MaxTheme)
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, prefix)
		if f.FileInfo().IsDir() || strings.HasPrefix(f.Name, "__MACOSX/") || strings.HasPrefix(path.Base(name), ".") {
			continue
		}
		if !fs.ValidPath(name) || !f.Mode().IsRegular() {
			return nil, bad("theme", "not a usable file name: "+f.Name)
		}
		if _, ok := themeTypes[strings.ToLower(path.Ext(name))]; !ok {
			return nil, bad("theme", name+": a theme holds CSS, HTML, pictures and fonts only (no scripts)")
		}
		r, err := f.Open()
		if err != nil {
			return nil, bad("theme", name+": "+err.Error())
		}
		b, err := io.ReadAll(io.LimitReader(r, left+1))
		_ = r.Close()
		if err != nil {
			return nil, bad("theme", name+": "+err.Error())
		}
		if left -= int64(len(b)); left < 0 {
			return nil, bad("theme", "the theme unpacks to more than 20 MB")
		}
		files[name] = b
	}
	return files, nil
}

func (s *Service) theme(ctx context.Context, id string) (*theme, error) {
	if t := s.builtin[id]; t != nil {
		return t, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var version string
	var data []byte
	err := s.db.R.QueryRowContext(ctx, `SELECT version FROM provider_themes WHERE id = ?`, id).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if t := s.custom[id]; t != nil && t.Version == version {
		return t, nil
	}
	if err := s.db.R.QueryRowContext(ctx, `SELECT data FROM provider_themes WHERE id = ?`, id).Scan(&data); err != nil {
		return nil, err
	}
	files, err := unzipTheme(data)
	if err != nil {
		return nil, err
	}
	t, err := loadTheme(files)
	if err != nil {
		return nil, err
	}
	s.custom[id] = t
	return t, nil
}

// Themes lists the themes to choose from: the panel's, then the uploaded ones.
func (s *Service) Themes(ctx context.Context, p *auth.Principal) ([]Theme, error) {
	if _, err := owner(p); err != nil {
		return nil, err
	}
	out := []Theme{}
	for _, id := range s.order {
		out = append(out, Theme{Manifest: s.builtin[id].Manifest})
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id FROM provider_themes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		t, err := s.theme(ctx, id)
		if err != nil {
			s.Log.Warn("a theme cannot be read", "theme", id, "err", err)
			continue
		}
		out = append(out, Theme{Manifest: t.Manifest, Custom: true})
	}
	return out, nil
}

// AddTheme stores an uploaded theme, or replaces the one with its id. Only admins: every reseller may then choose it.
func (s *Service) AddTheme(ctx context.Context, c auth.Client, p *auth.Principal, body io.Reader) (Theme, error) {
	if o, err := owner(p); err != nil || o != "" {
		return Theme{}, apperr.ErrForbidden
	}
	data, err := io.ReadAll(io.LimitReader(body, MaxTheme+1))
	if err != nil {
		return Theme{}, err
	}
	if len(data) > MaxTheme {
		return Theme{}, bad("theme", "the zip is larger than 5 MB")
	}
	files, err := unzipTheme(data)
	if err != nil {
		return Theme{}, err
	}
	t, err := loadTheme(files)
	if err != nil {
		return Theme{}, err
	}
	if s.builtin[t.ID] != nil {
		return Theme{}, apperr.NewConflict("theme_taken", `"`+t.ID+`" is a theme of the panel: give yours another id in theme.json`)
	}
	// Every page is tried before the theme is taken, so a mistake shows here and not to visitors.
	for _, pg := range samplePages() {
		if err := t.render(io.Discard, pg); err != nil {
			return Theme{}, bad("theme", "home.html: "+err.Error())
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM provider_themes WHERE id <> ?`, t.ID).Scan(&n); err != nil {
			return err
		}
		if n >= maxThemes {
			return apperr.NewConflict("limit_reached", fmt.Sprintf("at most %d themes of your own", maxThemes))
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO provider_themes (id, version, data, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET version = excluded.version, data = excluded.data, created_at = excluded.created_at`, t.ID, t.Version, data, store.FormatTime(s.Now())); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "site.theme.upload", t.ID, map[string]any{"version": t.Version}))
	})
	if err != nil {
		return Theme{}, err
	}
	s.mu.Lock()
	s.custom[t.ID] = t // the same version uploaded again must show at once
	s.mu.Unlock()
	return Theme{Manifest: t.Manifest, Custom: true}, nil
}

// DeleteTheme removes an uploaded theme that no page uses.
func (s *Service) DeleteTheme(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if o, err := owner(p); err != nil || o != "" {
		return apperr.ErrForbidden
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM provider_sites WHERE json_extract(NULLIF(draft, ''), '$.theme') = ? OR json_extract(NULLIF(published, ''), '$.theme') = ?`, id, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return apperr.NewConflict("theme_in_use", "a home page uses this theme: choose another there first")
		}
		r, err := tx.ExecContext(ctx, `DELETE FROM provider_themes WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if k, _ := r.RowsAffected(); k == 0 {
			return store.ErrNotFound
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "site.theme.delete", id, nil))
	})
}

// ThemeZip is a theme to start one's own from: its files, with base.html beside them to see what can be replaced.
func (s *Service) ThemeZip(ctx context.Context, p *auth.Principal, id string) ([]byte, error) {
	if _, err := owner(p); err != nil {
		return nil, err
	}
	t, err := s.theme(ctx, id)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := []string{}
	for n := range t.files {
		names = append(names, n)
	}
	slices.Sort(names)
	add := func(name string, data []byte) error {
		w, err := zw.Create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		return err
	}
	for _, n := range names {
		if n != "base.html" {
			if err := add(n, t.files[n]); err != nil {
				return nil, err
			}
		}
	}
	b, err := embedded.ReadFile("themes/base.html")
	if err != nil {
		return nil, err
	}
	if err := add("base.html", b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// IconNames lists the drawings an item may have.
func IconNames() []string { return slices.Sorted(maps.Keys(icons)) }

// icons are the drawings an item may have, on a 24 by 24 grid.
var icons = map[string]string{
	"check":    `<path d="m5 13 4 4L19 7"/>`,
	"bolt":     `<path d="M13 2 4 14h7l-1 8 9-12h-7z"/>`,
	"lock":     `<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`,
	"shield":   `<path d="M12 3 4 6v6c0 5 3.5 8 8 9 4.500-1 8-4 8-9V6z"/><path d="m9 12 2 2 4-4"/>`,
	"mail":     `<rect x="3" y="5" width="18" height="14" rx="2"/><path d="m3 7 9 6 9-6"/>`,
	"globe":    `<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18"/>`,
	"server":   `<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.500h.01M7 16.500h.01"/>`,
	"cloud":    `<path d="M7 18a4 4 0 0 1-.5-8A6 6 0 0 1 18 9a4.500 4.500 0 0 1-.5 9z"/>`,
	"download": `<path d="M12 3v12m0 0-4-4m4 4 4-4M4 19h16"/>`,
	"archive":  `<rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v10a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9M10 13h4"/>`,
	"chat":     `<path d="M4 5h16v11H9l-5 4z"/>`,
	"phone":    `<path d="M6 3h4l2 5-3 2a11 11 0 0 0 5 5l2-3 5 2v4a2 2 0 0 1-2 2A16 16 0 0 1 4 5a2 2 0 0 1 2-2z"/>`,
	"pin":      `<path d="M12 21s7-6 7-11a7 7 0 0 0-14 0c0 5 7 11 7 11z"/><circle cx="12" cy="10" r="2.500"/>`,
	"clock":    `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`,
	"heart":    `<path d="M12 20S4 15 4 9a4 4 0 0 1 8-1 4 4 0 0 1 8 1c0 6-8 11-8 11z"/>`,
	"star":     `<path d="m12 3 2.800 5.800 6.200.900-4.500 4.400 1.100 6.300L12 17.400 6.400 20.400l1.100-6.300L3 9.700l6.200-.900z"/>`,
	"rocket":   `<path d="M5 15c-1 1-2 5-2 5s4-1 5-2M9 15l-3-3a14 14 0 0 1 13-9 14 14 0 0 1-9 13z"/><circle cx="14.500" cy="9.500" r="1.500"/>`,
	"code":     `<path d="m8 8-4 4 4 4M16 8l4 4-4 4M14 5l-4 14"/>`,
	"user":     `<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>`,
	"leaf":     `<path d="M5 19C4 9 11 4 20 4c0 9-5 16-15 15zM5 19l8-8"/>`,
	"database": `<ellipse cx="12" cy="5.500" rx="8" ry="3"/><path d="M4 5.500v13c0 1.700 3.600 3 8 3s8-1.300 8-3v-13M4 12c0 1.700 3.600 3 8 3s8-1.300 8-3"/>`,
	"tag":      `<path d="M3 12V4h8l10 10-8 8z"/><path d="M7.500 8.500h.01"/>`,
}
