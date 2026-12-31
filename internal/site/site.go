package site

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/billing"
	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Addr is where xcp-api serves the public pages alone, for Apache to show on the server's name and on a website's domain. A port
// below 1024: no hosting account can take it and answer in the panel's place.
const Addr = "127.0.0.1:880"

// Service keeps and shows the home pages.
type Service struct {
	db       *store.DB
	audit    *audit.Recorder
	billing  *billing.Service
	branding *branding.Service
	builtin  map[string]*theme
	order    []string

	mu     sync.Mutex
	custom map[string]*theme // uploaded themes already parsed

	Log *slog.Logger
	Now func() time.Time
	// Panel is the panel's address for a host name ("" = the server's own), without a slash at the end.
	Panel func(ctx context.Context, host string) string
	// Hostname is the server's name.
	Hostname func(ctx context.Context) string
	// Offered lists the domains with free subdomains (ADR-0261).
	Offered func(ctx context.Context) ([]string, error)
	// Apply writes an account's websites again: one of its domains started or stopped showing a home page.
	Apply func(ctx context.Context, tx *sql.Tx, createdBy, accountID string) error
}

// NewService returns the service, with the panel's own themes read.
func NewService(db *store.DB, rec *audit.Recorder, b *billing.Service, br *branding.Service, log *slog.Logger) (*Service, error) {
	th, order, err := builtins()
	if err != nil {
		return nil, err
	}
	return &Service{
		db: db, audit: rec, billing: b, branding: br, builtin: th, order: order, custom: map[string]*theme{}, Log: log, Now: time.Now,
		Panel:    func(context.Context, string) string { return "" },
		Hostname: func(context.Context) string { return "" },
		Offered:  func(context.Context) ([]string, error) { return nil, nil },
		Apply:    func(context.Context, *sql.Tx, string, string) error { return nil },
	}, nil
}

// owner is whose home page the caller manages: the admins' (""), or a reseller's own.
func owner(p *auth.Principal) (string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return "", nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return p.Login.ID, nil
	}
	return "", apperr.ErrForbidden
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK, TargetType: "site", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// Site is what the editor works on.
type Site struct {
	Enabled     bool    `json:"enabled"`
	DomainID    string  `json:"domain_id"` // a website of this server that shows it too; "" = none
	Domain      string  `json:"domain"`
	Draft       Content `json:"draft"`
	Changed     bool    `json:"changed"` // the draft differs from what visitors see
	PublishedAt string  `json:"published_at"`
	URL         string  `json:"url"` // where visitors find it
	Images      []Image `json:"images"`
}

// Image is an uploaded picture, at /site-assets/img/<id>.
type Image struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type row struct {
	enabled                            bool
	draft, published, domainID, domain string
	publishedAt                        string
}

func (s *Service) row(ctx context.Context, ownerID string) (row, error) {
	var r row
	err := s.db.R.QueryRowContext(ctx, `SELECT s.enabled, s.draft, s.published, COALESCE(d.id, ''), COALESCE(d.name, ''), COALESCE(s.published_at, '')
		FROM provider_sites s LEFT JOIN domains d ON d.id = s.domain_id WHERE s.owner_id = ?`, ownerID).Scan(&r.enabled, &r.draft, &r.published, &r.domainID, &r.domain, &r.publishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	return r, err
}

// Get returns the caller's home page; before anything is saved, the page to start from.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (Site, error) {
	o, err := owner(p)
	if err != nil {
		return Site{}, err
	}
	r, err := s.row(ctx, o)
	if err != nil {
		return Site{}, err
	}
	out := Site{Enabled: r.enabled, DomainID: r.domainID, Domain: r.domain, Changed: r.draft != r.published, PublishedAt: r.publishedAt, Images: []Image{}}
	if out.Draft, err = s.draft(ctx, o, r); err != nil {
		return Site{}, err
	}
	if out.URL, err = s.publicURL(ctx, o, r.domain); err != nil {
		return Site{}, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, name, length(data) FROM provider_site_images WHERE owner_id = ? ORDER BY created_at, id`, o)
	if err != nil {
		return Site{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var i Image
		if err := rows.Scan(&i.ID, &i.Name, &i.Size); err != nil {
			return Site{}, err
		}
		out.Images = append(out.Images, i)
	}
	return out, rows.Err()
}

func (s *Service) draft(ctx context.Context, ownerID string, r row) (Content, error) {
	if r.draft == "" {
		v, err := s.branding.Of(ctx, ownerID)
		c := Default(v.ProductName)
		return c, err
	}
	var c Content
	return c, json.Unmarshal([]byte(r.draft), &c)
}

func (s *Service) publicURL(ctx context.Context, ownerID, domain string) (string, error) {
	if domain != "" {
		return "https://" + domain + "/", nil
	}
	if ownerID == "" {
		return "https://" + s.Hostname(ctx) + "/", nil
	}
	b, err := store.BrandingOf(ctx, s.db.R, ownerID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && b.PanelHost == "") {
		return "", nil // a reseller without a domain or a panel name has nowhere to show it yet
	}
	if err != nil {
		return "", err
	}
	return s.Panel(ctx, b.PanelHost) + "/", nil
}

// Save stores the draft. Visitors see it after Publish.
func (s *Service) Save(ctx context.Context, p *auth.Principal, c Content) (Site, error) {
	o, err := owner(p)
	if err != nil {
		return Site{}, err
	}
	if err := c.Check(); err != nil {
		return Site{}, err
	}
	if _, err := s.theme(ctx, c.Theme); errors.Is(err, store.ErrNotFound) {
		return Site{}, bad("theme", "no such theme")
	} else if err != nil {
		return Site{}, err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return Site{}, err
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO provider_sites (owner_id, draft, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (owner_id) DO UPDATE SET draft = excluded.draft, updated_at = excluded.updated_at`, o, string(b), store.FormatTime(s.Now()))
		return err
	}); err != nil {
		return Site{}, err
	}
	return s.Get(ctx, p)
}

// Publish shows the draft to visitors and turns the page on.
func (s *Service) Publish(ctx context.Context, c auth.Client, p *auth.Principal) (Site, error) {
	o, err := owner(p)
	if err != nil {
		return Site{}, err
	}
	r, err := s.row(ctx, o)
	if err != nil {
		return Site{}, err
	}
	if r.draft == "" { // published as it came
		d, err := s.draft(ctx, o, r)
		if err != nil {
			return Site{}, err
		}
		if _, err := s.Save(ctx, p, d); err != nil {
			return Site{}, err
		}
	}
	now := store.FormatTime(s.Now())
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE provider_sites SET published = draft, published_at = ?, enabled = 1 WHERE owner_id = ?`, now, o); err != nil {
			return err
		}
		if !r.enabled {
			if err := s.applyDomain(ctx, tx, p, r.domainID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "site.publish", o, nil))
	}); err != nil {
		return Site{}, err
	}
	return s.Get(ctx, p)
}

// Revert makes the draft what visitors see again.
func (s *Service) Revert(ctx context.Context, p *auth.Principal) (Site, error) {
	o, err := owner(p)
	if err != nil {
		return Site{}, err
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE provider_sites SET draft = published, updated_at = ? WHERE owner_id = ?`, store.FormatTime(s.Now()), o)
		return err
	}); err != nil {
		return Site{}, err
	}
	return s.Get(ctx, p)
}

// Options are where the page is shown.
type Options struct {
	Enabled  bool   `json:"enabled"`
	DomainID string `json:"domain_id"`
}

// SetOptions turns the page on or off, and chooses a website of this server that shows it.
func (s *Service) SetOptions(ctx context.Context, c auth.Client, p *auth.Principal, in Options) (Site, error) {
	o, err := owner(p)
	if err != nil {
		return Site{}, err
	}
	r, err := s.row(ctx, o)
	if err != nil {
		return Site{}, err
	}
	if r.published == "" {
		return Site{}, apperr.NewConflict("not_published", "publish the page first")
	}
	name := ""
	if in.DomainID != "" {
		d, err := s.db.DomainByID(ctx, in.DomainID)
		if err != nil {
			return Site{}, err
		}
		a, err := s.db.AccountByID(ctx, d.AccountID)
		if err != nil {
			return Site{}, err
		}
		if o != "" && a.OwnerID != o {
			return Site{}, store.ErrNotFound
		}
		if d.Kind == store.DomainAlias || strings.HasPrefix(d.Name, "*.") {
			return Site{}, bad("domain_id", "choose a website of its own, not an alias or a wildcard")
		}
		name = d.Name
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM web_apps WHERE domain_id = ?1) + (SELECT COUNT(*) FROM provider_sites WHERE domain_id = ?1 AND owner_id <> ?2)`, in.DomainID, o).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return apperr.NewConflict("domain_taken", name+" already shows an app or another home page")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE provider_sites SET enabled = ?, domain_id = NULLIF(?, '') WHERE owner_id = ?`, in.Enabled, in.DomainID, o); err != nil {
			return err
		}
		if err := s.applyDomain(ctx, tx, p, r.domainID); err != nil {
			return err
		}
		if in.DomainID != r.domainID {
			if err := s.applyDomain(ctx, tx, p, in.DomainID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "site.options", o, map[string]any{"enabled": in.Enabled, "domain": name}))
	})
	if err != nil {
		return Site{}, err
	}
	return s.Get(ctx, p)
}

func (s *Service) applyDomain(ctx context.Context, tx *sql.Tx, p *auth.Principal, domainID string) error {
	if domainID == "" {
		return nil
	}
	var account string
	if err := tx.QueryRowContext(ctx, `SELECT account_id FROM domains WHERE id = ?`, domainID).Scan(&account); err != nil {
		return err
	}
	return s.Apply(ctx, tx, p.Login.ID, account)
}

// AddImage stores a picture for the page: PNG, JPEG, WebP or GIF (SVG can carry script).
func (s *Service) AddImage(ctx context.Context, p *auth.Principal, name string, body io.Reader) (Image, error) {
	o, err := owner(p)
	if err != nil {
		return Image{}, err
	}
	data, err := io.ReadAll(io.LimitReader(body, MaxImage+1))
	if err != nil {
		return Image{}, err
	}
	typ := http.DetectContentType(data)
	switch {
	case len(data) > MaxImage:
		return Image{}, bad("image", "the picture is larger than 1 MB")
	case typ != "image/png" && typ != "image/jpeg" && typ != "image/webp" && typ != "image/gif":
		return Image{}, bad("image", "a PNG, JPEG, WebP or GIF picture")
	}
	if err := text("name", &name, 100, false); err != nil {
		return Image{}, err
	}
	i := Image{ID: ids.New(), Name: name, Size: int64(len(data))}
	return i, s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM provider_site_images WHERE owner_id = ?`, o).Scan(&n); err != nil {
			return err
		}
		if n >= MaxImages {
			return apperr.NewConflict("limit_reached", fmt.Sprintf("at most %d pictures: delete one first", MaxImages))
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO provider_site_images (id, owner_id, name, type, data, created_at) VALUES (?, ?, ?, ?, ?, ?)`, i.ID, o, i.Name, typ, data, store.FormatTime(s.Now()))
		return err
	})
}

// DeleteImage removes a picture. Where it was used, nothing is shown.
func (s *Service) DeleteImage(ctx context.Context, p *auth.Principal, id string) error {
	o, err := owner(p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM provider_site_images WHERE id = ? AND owner_id = ?`, id, o)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}
