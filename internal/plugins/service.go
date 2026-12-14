package plugins

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// UIPrefix is where the pages of plugins are served: /plugin-ui/<token>/<file>. The token, not a cookie, says who may
// look: the frame the page is in has no cookies.
const UIPrefix = "/plugin-ui/"

const tokenTTL = time.Hour

// Service installs and serves plugins.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	dir   string
	key   []byte
	Now   func() time.Time
	mu    sync.Mutex
}

// NewService returns the service; dir holds the plugins' files (made when needed).
func NewService(db *store.DB, rec *audit.Recorder, dir string) *Service {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails (crypto/rand); tokens end with the process
	return &Service{db: db, audit: rec, dir: dir, key: key, Now: time.Now}
}

// Info is a plugin as the admin sees it.
type Info struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	Author      string    `json:"author"`
	Enabled     bool      `json:"enabled"`
	Entries     []Entry   `json:"entries"`
	SHA256      string    `json:"sha256"`
	InstalledAt time.Time `json:"installed_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// InstallResult says what an install did.
type InstallResult struct {
	Plugin   Info   `json:"plugin"`
	Action   string `json:"action"` // installed or updated
	Previous string `json:"previous,omitempty"`
}

// MenuItem is a page of an enabled plugin that the caller may open.
type MenuItem struct {
	PluginID string `json:"plugin_id"`
	Plugin   string `json:"plugin"`
	Index    int    `json:"index"`
	Label    string `json:"label"`
}

// refused makes a bundle's fault a validation error (a 400 with the reason).
func refused(err error) error {
	if errors.Is(err, ErrInvalid) {
		return &validate.Error{Field: "file", Code: validate.CodeFormat, Message: strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")}
	}
	return err
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "plugin", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func toInfo(p store.Plugin) Info {
	var m Manifest
	_ = json.Unmarshal([]byte(p.Manifest), &m)
	if m.Entries == nil {
		m.Entries = []Entry{}
	}
	return Info{ID: p.ID, Name: p.Name, Version: p.Version, Description: p.Description, Author: p.Author, Enabled: p.Enabled, Entries: m.Entries, SHA256: p.SHA256, InstalledAt: p.InstalledAt, UpdatedAt: p.UpdatedAt}
}

// List returns the installed plugins.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Info, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ps, err := s.db.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Info, len(ps))
	for i, x := range ps {
		out[i] = toInfo(x)
	}
	return out, nil
}

// Install adds a plugin from a .tar.gz bundle, or updates the one of the same id to a newer version. A new plugin is off until the admin
// switches it on; an update keeps it as it was.
func (s *Service) Install(ctx context.Context, c auth.Client, p *auth.Principal, r io.Reader) (*InstallResult, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxArchive+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxArchive {
		return nil, refused(invalid("the bundle is larger than %d MB", MaxArchive>>20))
	}
	sum := sha256.Sum256(data)
	if err := os.MkdirAll(s.dir, 0o750); err != nil { //nolint:forbidigo // the plugins folder, the panel's own
		return nil, err
	}
	tmp, err := os.MkdirTemp(s.dir, ".unpack-") //nolint:forbidigo // inside the plugins folder
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // a leftover folder is removed next time
	m, err := Unpack(bytesReader(data), tmp)
	if err != nil {
		return nil, refused(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.db.PluginByID(ctx, m.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	now := s.Now().UTC()
	rec := &store.Plugin{ID: m.ID, Name: m.Name, Version: m.Version, Description: m.Description, Author: m.Author, SHA256: hex.EncodeToString(sum[:]), InstalledAt: now, UpdatedAt: now}
	raw, _ := json.Marshal(m)
	rec.Manifest = string(raw)
	res := &InstallResult{Action: "installed"}
	if old != nil {
		if CompareVersions(m.Version, old.Version) <= 0 {
			return nil, apperr.NewConflict("not_newer", fmt.Sprintf("%s %s is installed; this is %s, which is not newer", old.Name, old.Version, m.Version))
		}
		rec.Enabled, rec.InstalledAt = old.Enabled, old.InstalledAt
		res.Action, res.Previous = "updated", old.Version
	}
	final := filepath.Join(s.dir, m.ID)
	backup := final + ".old"
	_ = os.RemoveAll(backup)
	if old != nil {
		if err := os.Rename(final, backup); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	} else {
		_ = os.RemoveAll(final) // files of a plugin whose record is gone
	}
	if err := os.Rename(tmp, final); err != nil {
		if old != nil {
			_ = os.Rename(backup, final)
		}
		return nil, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutPlugin(ctx, tx, rec); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "plugin."+res.Action, m.ID, map[string]any{"version": m.Version, "previous": res.Previous, "sha256": rec.SHA256, "entries": len(m.Entries)}))
	})
	if err != nil {
		_ = os.RemoveAll(final)
		if old != nil {
			_ = os.Rename(backup, final)
		}
		return nil, err
	}
	_ = os.RemoveAll(backup)
	res.Plugin = toInfo(*rec)
	return res, nil
}

// SetEnabled switches a plugin on or off.
func (s *Service) SetEnabled(ctx context.Context, c auth.Client, p *auth.Principal, id string, on bool) (*Info, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetPluginEnabled(ctx, tx, id, on, s.Now().UTC()); err != nil {
			return err
		}
		action := "plugin.disable"
		if on {
			action = "plugin.enable"
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, id, nil))
	})
	if err != nil {
		return nil, err
	}
	x, err := s.db.PluginByID(ctx, id)
	if err != nil {
		return nil, err
	}
	i := toInfo(*x)
	return &i, nil
}

// Uninstall removes a plugin and its files.
func (s *Service) Uninstall(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	if !idRe.MatchString(id) {
		return store.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.db.PluginByID(ctx, id)
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeletePlugin(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "plugin.uninstall", id, map[string]any{"version": old.Version}))
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(s.dir, id))
}

// Menu lists the pages of the enabled plugins that the caller's role may open.
func (s *Service) Menu(ctx context.Context, p *auth.Principal) ([]MenuItem, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	ps, err := s.db.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	out := []MenuItem{}
	for _, x := range ps {
		if !x.Enabled {
			continue
		}
		var m Manifest
		if json.Unmarshal([]byte(x.Manifest), &m) != nil {
			continue
		}
		for i, e := range m.Entries {
			if contains(e.Roles, p.Login.Role) {
				out = append(out, MenuItem{PluginID: x.ID, Plugin: x.Name, Index: i, Label: e.Label})
			}
		}
	}
	return out, nil
}

// Open returns the address of a page of a plugin for the caller: it carries a token that lasts an hour.
func (s *Service) Open(ctx context.Context, p *auth.Principal, id string, index int) (string, error) {
	if p == nil {
		return "", apperr.ErrForbidden
	}
	x, err := s.db.PluginByID(ctx, id)
	if err != nil || !x.Enabled {
		return "", store.ErrNotFound
	}
	var m Manifest
	if err := json.Unmarshal([]byte(x.Manifest), &m); err != nil || index < 0 || index >= len(m.Entries) {
		return "", store.ErrNotFound
	}
	e := m.Entries[index]
	if !contains(e.Roles, p.Login.Role) {
		return "", store.ErrNotFound
	}
	return UIPrefix + s.token(id, s.Now().Add(tokenTTL)) + "/" + e.Path, nil
}

func (s *Service) mac(id string, exp int64) string {
	h := hmac.New(sha256.New, s.key)
	fmt.Fprintf(h, "%s|%d", id, exp)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) token(id string, exp time.Time) string {
	return id + "." + strconv.FormatInt(exp.Unix(), 36) + "." + s.mac(id, exp.Unix())
}

// checkToken returns the plugin a token is for.
func (s *Service) checkToken(tok string) (string, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[1], 36, 64)
	if err != nil || s.Now().Unix() > exp || !idRe.MatchString(parts[0]) {
		return "", false
	}
	if !hmac.Equal([]byte(parts[2]), []byte(s.mac(parts[0], exp))) {
		return "", false
	}
	return parts[0], true
}

// ServeHTTP serves a file of a plugin: /plugin-ui/<token>/<file>. The file is sent so that nothing in it can reach the panel.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, UIPrefix)
	tok, file, _ := strings.Cut(rest, "/")
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "SAMEORIGIN") // the panel's own pages frame it; everyone else is refused (the panel sets DENY elsewhere)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, ok := s.checkToken(tok)
	if !ok {
		http.Error(w, "this link has expired: open the page again from the panel", http.StatusForbidden)
		return
	}
	x, err := s.db.PluginByID(r.Context(), id)
	if err != nil || !x.Enabled {
		http.NotFound(w, r)
		return
	}
	// A sandbox without allow-same-origin: the page has no origin, so no cookies, no storage of the panel's, no access to its pages.
	h.Set("Content-Security-Policy", "sandbox allow-scripts allow-forms; default-src 'self'; img-src 'self' data:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
	if file == SDKName {
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, sdk)
		return
	}
	name, err := cleanName(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct, ok := ContentType(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(filepath.Join(s.dir, id))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(path.Clean(name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, f)
	}
}

// sdk is what a plugin page loads to talk to the panel around it: window.xcp has the theme, the caller's role and locale,
// and toast(text). It is the only way out of the frame.
const sdk = `(function () {
  var xcp = { ready: false, theme: "light", role: "", locale: "en", onready: null };
  xcp.toast = function (text) { parent.postMessage({ type: "xcp:toast", text: String(text).slice(0, 200) }, "*"); };
  window.addEventListener("message", function (e) {
    if (e.source !== parent || !e.data || e.data.type !== "xcp:init") return;
    xcp.theme = e.data.theme; xcp.role = e.data.role; xcp.locale = e.data.locale; xcp.ready = true;
    document.documentElement.setAttribute("data-theme", xcp.theme);
    if (typeof xcp.onready === "function") xcp.onready(xcp);
  });
  window.xcp = xcp;
  parent.postMessage({ type: "xcp:hello" }, "*");
})();
`
