package plans

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureList is the API view of a feature list.
type FeatureList struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Own       bool      `json:"own"` // the caller's to change; a reseller also sees the admins' lists
	Features  []string  `json:"features"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Package is the API view of a package.
type Package struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	FeatureListID string    `json:"feature_list_id"`
	Limits        Limits    `json:"limits"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// FeatureListInput creates or replaces a feature list.
type FeatureListInput struct {
	Name     string   `json:"name"`
	Features []string `json:"features"`
}

// PackageInput creates or replaces a package.
type PackageInput struct {
	Name          string `json:"name"`
	FeatureListID string `json:"feature_list_id"`
	Limits        Limits `json:"limits"`
}

// Service manages packages and feature lists.
type Service struct {
	db       *store.DB
	audit    *audit.Recorder
	autoApps func(id string) bool
}

// UseAutoApps sets which apps a package may install on new accounts (ADR-0189); without it none may.
func (s *Service) UseAutoApps(f func(id string) bool) { s.autoApps = f }

// NewService returns a plans service.
func NewService(db *store.DB, rec *audit.Recorder) *Service { return &Service{db: db, audit: rec} }

// owner returns the package owner scope for p. Only admins manage packages
// until resellers arrive (P2), and admin packages are global ("").
func owner(p *auth.Principal) (string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return "", nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return p.Login.ID, nil // resellers have their own packages (ADR-0023)
	}
	return "", apperr.ErrForbidden
}

// flVisible are the owners of the feature lists p sees: the admins' ("") and,
// for a reseller, their own (RSL-PKG-02, ADR-0082).
func flVisible(p *auth.Principal) ([]string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return []string{""}, nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return []string{"", p.Login.ID}, nil
	}
	return nil, apperr.ErrForbidden
}

var nameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,63}$`)

func checkName(s string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "", &validate.Error{Field: "name", Code: validate.CodeRequired, Message: "name is required"}
	}
	if !nameRe.MatchString(s) {
		return "", &validate.Error{Field: "name", Code: validate.CodeFormat, Message: "use up to 64 letters, digits, spaces, dots, dashes or underscores"}
	}
	return s, nil
}

func checkFeatures(keys []string) ([]string, error) {
	for _, k := range keys {
		if !IsFeature(k) {
			return nil, &validate.Error{Field: "features", Code: validate.CodeFormat, Message: fmt.Sprintf("unknown feature %q", k)}
		}
	}
	// Keep catalog order and drop duplicates, so equal lists compare equal.
	out := []string{}
	for _, f := range Catalog {
		if slices.Contains(keys, f.Key) {
			out = append(out, f.Key)
		}
	}
	return out, nil
}

func event(c auth.Client, p *auth.Principal, action, typ, id string, details map[string]any) audit.Event {
	e := audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: typ, TargetID: id, Details: details,
	}
	if p != nil {
		e.ActorID, e.ImpersonatorID, e.Role = p.Login.ID, p.Session.ImpersonatorID, p.Login.Role
	} else {
		e.Role = "system"
	}
	return e
}

func toFeatureList(f *store.FeatureList) FeatureList {
	return FeatureList{ID: f.ID, Name: f.Name, Features: f.Features, CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt}
}

func toPackage(p *store.Package) (Package, error) {
	out := Package{ID: p.ID, Name: p.Name, FeatureListID: p.FeatureListID, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	if err := json.Unmarshal(p.Limits, &out.Limits); err != nil {
		return out, fmt.Errorf("package %s: stored limits: %w", p.ID, err)
	}
	return out, out.Limits.Normalize()
}

// ListFeatureLists returns the caller's feature lists.
func (s *Service) ListFeatureLists(ctx context.Context, p *auth.Principal) ([]FeatureList, error) {
	owners, err := flVisible(p)
	if err != nil {
		return nil, err
	}
	own, _ := owner(p)
	out := []FeatureList{}
	for _, o := range owners {
		list, err := s.db.FeatureLists(ctx, o)
		if err != nil {
			return nil, err
		}
		for i := range list {
			v := toFeatureList(&list[i])
			v.Own = o == own
			out = append(out, v)
		}
	}
	return out, nil
}

// featureList loads a list the caller may see; others look like "not found".
func (s *Service) featureList(ctx context.Context, p *auth.Principal, id string) (*store.FeatureList, error) {
	owners, err := flVisible(p)
	if err != nil {
		return nil, err
	}
	f, err := s.db.FeatureListByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(owners, f.OwnerID) {
		return nil, store.ErrNotFound
	}
	return f, nil
}

// ownList loads a list the caller may change: their own (an admin the admins').
func (s *Service) ownList(ctx context.Context, p *auth.Principal, id string) (*store.FeatureList, error) {
	own, err := owner(p)
	if err != nil {
		return nil, err
	}
	f, err := s.featureList(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if f.OwnerID != own {
		return nil, apperr.ErrForbidden // the admins' list, seen by a reseller
	}
	return f, nil
}

// resellerFeatures are the features a reseller may put in a list of their
// own: those the admins' lists offer.
func (s *Service) resellerFeatures(ctx context.Context) ([]string, error) {
	lists, err := s.db.FeatureLists(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range lists {
		for _, f := range l.Features {
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// GetFeatureList returns one of the caller's feature lists.
func (s *Service) GetFeatureList(ctx context.Context, p *auth.Principal, id string) (FeatureList, error) {
	f, err := s.featureList(ctx, p, id)
	if err != nil {
		return FeatureList{}, err
	}
	v := toFeatureList(f)
	own, _ := owner(p)
	v.Own = f.OwnerID == own
	return v, nil
}

// SaveFeatureList creates a list (id == "") or replaces one.
func (s *Service) SaveFeatureList(ctx context.Context, c auth.Client, p *auth.Principal, id string, in FeatureListInput) (FeatureList, error) {
	own, err := owner(p)
	if err != nil {
		return FeatureList{}, err
	}
	name, err := checkName(in.Name)
	if err != nil {
		return FeatureList{}, err
	}
	feats, err := checkFeatures(in.Features)
	if err != nil {
		return FeatureList{}, err
	}
	if p.Login.Role == store.RoleReseller {
		allowed, err := s.resellerFeatures(ctx)
		if err != nil {
			return FeatureList{}, err
		}
		for _, f := range feats {
			if !slices.Contains(allowed, f) {
				return FeatureList{}, &validate.Error{Field: "features", Code: validate.CodeFormat, Message: fmt.Sprintf("%q is not one of the features the server offers resellers", f)}
			}
		}
	}
	f := &store.FeatureList{ID: id, OwnerID: own, Name: name, Features: feats}
	action := "feature_list.update"
	if id == "" {
		f.ID, action = ids.New(), "feature_list.create"
	} else if _, err := s.ownList(ctx, p, id); err != nil {
		return FeatureList{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, f, id == ""); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, "feature_list", f.ID, map[string]any{"name": name, "features": feats}))
	})
	if errors.Is(err, store.ErrConflict) {
		return FeatureList{}, apperr.NewConflict("name_taken", "a feature list with this name already exists")
	}
	if err != nil {
		return FeatureList{}, err
	}
	saved, err := s.db.FeatureListByID(ctx, f.ID)
	if err != nil {
		return FeatureList{}, err
	}
	v := toFeatureList(saved)
	v.Own = true
	return v, nil
}

// DeleteFeatureList removes a list that no package uses.
func (s *Service) DeleteFeatureList(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	f, err := s.ownList(ctx, p, id)
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteFeatureList(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "feature_list.delete", "feature_list", id, map[string]any{"name": f.Name}))
	})
	if errors.Is(err, store.ErrInUse) {
		return apperr.NewConflict("in_use", "packages still use this feature list; move them to another list first")
	}
	return err
}

// ListPackages returns the caller's packages.
func (s *Service) ListPackages(ctx context.Context, p *auth.Principal) ([]Package, error) {
	own, err := owner(p)
	if err != nil {
		return nil, err
	}
	list, err := s.db.Packages(ctx, own)
	if err != nil {
		return nil, err
	}
	out := make([]Package, 0, len(list))
	for i := range list {
		v, err := toPackage(&list[i])
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// ListPackagesOf lists another owner's packages; admins only, for moving
// accounts to a reseller (ADM-ACC-08).
func (s *Service) ListPackagesOf(ctx context.Context, p *auth.Principal, ownerID string) ([]Package, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return nil, apperr.ErrForbidden
	}
	list, err := s.db.Packages(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]Package, 0, len(list))
	for i := range list {
		v, err := toPackage(&list[i])
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) pkg(ctx context.Context, p *auth.Principal, id string) (*store.Package, error) {
	own, err := owner(p)
	if err != nil {
		return nil, err
	}
	pk, err := s.db.PackageByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if pk.OwnerID != own {
		return nil, store.ErrNotFound
	}
	return pk, nil
}

// Entitlements returns a package's limits and the features of its feature
// list, to enforce them on an account. It does no access check: callers
// have authorised access to the account already.
func (s *Service) Entitlements(ctx context.Context, packageID string) (Limits, []string, error) {
	pk, err := s.db.PackageByID(ctx, packageID)
	if err != nil {
		return Limits{}, nil, err
	}
	p, err := toPackage(pk)
	if err != nil {
		return Limits{}, nil, err
	}
	fl, err := s.db.FeatureListByID(ctx, pk.FeatureListID)
	if err != nil {
		return Limits{}, nil, err
	}
	return p.Limits, fl.Features, nil
}

// GetPackage returns one of the caller's packages.
func (s *Service) GetPackage(ctx context.Context, p *auth.Principal, id string) (Package, error) {
	pk, err := s.pkg(ctx, p, id)
	if err != nil {
		return Package{}, err
	}
	return toPackage(pk)
}

// SavePackage creates a package (id == "") or replaces one.
func (s *Service) SavePackage(ctx context.Context, c auth.Client, p *auth.Principal, id string, in PackageInput) (Package, error) {
	own, err := owner(p)
	if err != nil {
		return Package{}, err
	}
	name, err := checkName(in.Name)
	if err != nil {
		return Package{}, err
	}
	if err := in.Limits.Normalize(); err != nil {
		return Package{}, err
	}
	if in.Limits.AutoApp != "" && (s.autoApps == nil || !s.autoApps(in.Limits.AutoApp)) {
		return Package{}, field("limits.auto_app", validate.CodeFormat, "not an app the installer can set up on its own")
	}
	if in.Limits.ServerGroup != "" && p.Login.Role != store.RoleAdmin {
		return Package{}, field("limits.server_group", validate.CodeFormat, "only an admin places accounts on server groups")
	}
	if _, err := s.featureList(ctx, p, in.FeatureListID); errors.Is(err, store.ErrNotFound) {
		return Package{}, &validate.Error{Field: "feature_list_id", Code: validate.CodeFormat, Message: "no such feature list"}
	} else if err != nil {
		return Package{}, err
	}
	limits, err := json.Marshal(in.Limits)
	if err != nil {
		return Package{}, err
	}
	pk := &store.Package{ID: id, OwnerID: own, Name: name, FeatureListID: in.FeatureListID, Limits: limits}
	action := "package.update"
	if id == "" {
		pk.ID, action = ids.New(), "package.create"
	} else if _, err := s.pkg(ctx, p, id); err != nil {
		return Package{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SavePackage(ctx, tx, pk, id == ""); err != nil {
			return err
		}
		var lim map[string]any
		_ = json.NewDecoder(bytes.NewReader(limits)).Decode(&lim)
		return s.audit.RecordTx(ctx, tx, event(c, p, action, "package", pk.ID,
			map[string]any{"name": name, "feature_list_id": in.FeatureListID, "limits": lim}))
	})
	if errors.Is(err, store.ErrConflict) {
		return Package{}, apperr.NewConflict("name_taken", "a package with this name already exists")
	}
	if err != nil {
		return Package{}, err
	}
	saved, err := s.db.PackageByID(ctx, pk.ID)
	if err != nil {
		return Package{}, err
	}
	return toPackage(saved)
}

// DeletePackage removes a package.
func (s *Service) DeletePackage(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	pk, err := s.pkg(ctx, p, id)
	if err != nil {
		return err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeletePackage(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "package.delete", "package", id, map[string]any{"name": pk.Name}))
	})
	if errors.Is(err, store.ErrInUse) {
		return apperr.NewConflict("in_use", "accounts still use this package; move them to another package first")
	}
	return err
}

// EnsureDefaults creates the "Default" feature list and package on a new
// installation (no admin-owned feature lists yet), so the panel is usable at once.
func (s *Service) EnsureDefaults(ctx context.Context) error {
	lists, err := s.db.FeatureLists(ctx, "")
	if err != nil || len(lists) > 0 {
		return err
	}
	// Shell access, the customer's own web server directives, its own remote backups and container apps are opt-in: the default list leaves them out.
	feats := slices.DeleteFunc(AllFeatures(), func(k string) bool {
		return k == "ssh" || k == "terminal" || k == "web_directives" || k == "backup_remote" || k == "php_extensions" || k == "containers"
	})
	f := &store.FeatureList{ID: ids.New(), Name: "Default", Features: feats}
	lim := DefaultLimits()
	limits, _ := json.Marshal(lim)
	pk := &store.Package{ID: ids.New(), Name: "Default", FeatureListID: f.ID, Limits: limits}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, f, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, pk, true); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(auth.Client{}, nil, "package.defaults", "package", pk.ID, map[string]any{"name": "Default"}))
	})
}

// addonLimits are the limits an add-on may raise (ADR-0172).
var addonLimits = map[string]bool{
	"disk_mb": true, "inodes": true, "bandwidth_mb": true, "addon_domains": true, "subdomains": true, "aliases": true, "mailboxes": true,
	"forwarders": true, "mail_per_hour": true, "databases": true, "db_users": true, "ftp_accounts": true, "cron_jobs": true, "cpu_percent": true,
	"memory_mb": true, "processes": true, "io_mbps": true, "php_workers": true,
}

// AddonLimitKeys reports whether an add-on may raise this limit.
func AddonLimitKeys(k string) bool { return addonLimits[k] }

// AccountFeatures is the feature list of an account's package, for the customer's menu.
func (s *Service) AccountFeatures(ctx context.Context, accountID string) ([]string, error) {
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	_, f, err := s.Entitlements(ctx, a.PackageID)
	return f, err
}

// EntitlementsOf is Entitlements for one account: the package's limits with the account's active add-ons added on top. A limit the package
// leaves unlimited stays unlimited; one it leaves at the server's default (php_workers) gets no add-on.
func (s *Service) EntitlementsOf(ctx context.Context, packageID, accountID string) (Limits, []string, error) {
	l, f, err := s.Entitlements(ctx, packageID)
	if err != nil || accountID == "" {
		return l, f, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT limits FROM account_addons WHERE account_id = ? AND state = 'active'`, accountID)
	if err != nil {
		return l, f, err
	}
	defer rows.Close()
	extra := map[string]int64{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return l, f, err
		}
		var m map[string]int64
		if json.Unmarshal([]byte(raw), &m) == nil {
			for k, v := range m {
				if addonLimits[k] && v > 0 {
					extra[k] += v
				}
			}
		}
	}
	if err := rows.Err(); err != nil || len(extra) == 0 {
		return l, f, err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return l, f, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return l, f, err
	}
	for k, v := range extra {
		if cur, ok := m[k].(float64); ok {
			m[k] = int64(cur) + v
		}
	}
	b, _ = json.Marshal(m)
	var out Limits
	if err := json.Unmarshal(b, &out); err != nil {
		return l, f, err
	}
	return out, f, nil
}
