package domains

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/siyamex/XCP/internal/agent"
	agentv1 "github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// WebSettings is the API view of a domain's web settings.
type WebSettings struct {
	agent.WebOptions
	JobID string `json:"job_id,omitempty"`
	// PreviewHost is the temporary name of the site while its preview is on and the
	// server has a preview domain (USR-DOM-08); PreviewAvailable says the server has one.
	PreviewHost      string `json:"preview_host,omitempty"`
	PreviewAvailable bool   `json:"preview_available"`
}

func decodeWeb(raw string) agent.WebOptions {
	var o agent.WebOptions
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &o)
	}
	o, _ = o.Clean()
	return o
}

// WebSettings returns the web settings of a domain.
func (s *Service) WebSettings(ctx context.Context, p *auth.Principal, domainID string) (WebSettings, error) {
	d, err := s.db.DomainByID(ctx, domainID)
	if err != nil {
		return WebSettings{}, err
	}
	if _, err := s.access(ctx, p, d.AccountID, FeatureDomains); err != nil {
		return WebSettings{}, err
	}
	raw, err := s.db.DomainWeb(ctx, d.ID)
	if err != nil {
		return WebSettings{}, err
	}
	return s.withPreview(ctx, d, WebSettings{WebOptions: stripHashes(decodeWeb(raw))}), nil
}

// previewHost is the temporary name of a domain under the server's preview
// domain: its name with dashes for dots, and the tail of its ID so that two
// domains never share a name.
func previewHost(d *store.Domain, previewDomain string) string {
	if previewDomain == "" || d.Kind == store.DomainAlias || strings.HasPrefix(d.Name, "*.") {
		return ""
	}
	tail := strings.ToLower(d.ID)
	if len(tail) > 6 {
		tail = tail[len(tail)-6:]
	}
	label := strings.ReplaceAll(d.Name, ".", "-")
	if len(label) > 63-len(tail)-1 {
		label = strings.Trim(label[:63-len(tail)-1], "-")
	}
	return label + "-" + tail + "." + previewDomain
}

func (s *Service) withPreview(ctx context.Context, d *store.Domain, w WebSettings) WebSettings {
	if s.previewDomain == nil {
		return w
	}
	if pd := s.previewDomain(ctx); pd != "" {
		w.PreviewAvailable = d.Kind != store.DomainAlias && !strings.HasPrefix(d.Name, "*.")
		if w.Preview {
			w.PreviewHost = previewHost(d, pd)
		}
	}
	return w
}

// SetPreview turns a domain's temporary preview name on or off and applies
// it (USR-DOM-08, ADR-0088). The server must have a preview domain.
func (s *Service) SetPreview(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, on bool) (WebSettings, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDomains)
	if err != nil {
		return WebSettings{}, err
	}
	if d.Kind == store.DomainAlias || strings.HasPrefix(d.Name, "*.") {
		return WebSettings{}, badField("domain", validate.CodeFormat, "a preview is for a domain with a site of its own, not an alias or a wildcard")
	}
	if on && (s.previewDomain == nil || s.previewDomain(ctx) == "") {
		return WebSettings{}, apperr.NewConflict("no_preview_domain", "this server has no preview domain: ask your host to set one")
	}
	raw0, err := s.db.DomainWeb(ctx, d.ID)
	if err != nil {
		return WebSettings{}, err
	}
	cur := decodeWeb(raw0)
	cur.Preview = on
	clean, err := cur.Clean()
	if err != nil {
		return WebSettings{}, badField("options", validate.CodeFormat, err.Error())
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return WebSettings{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainWeb(ctx, tx, d.ID, string(raw), time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "domain.preview", a.ID, "domain", d.ID, map[string]any{"domain": d.Name, "enabled": on}))
	})
	if err != nil {
		return WebSettings{}, err
	}
	w := s.withPreview(ctx, d, WebSettings{WebOptions: stripHashes(clean), JobID: jobID})
	return w, nil
}

// stripHashes removes the password hashes: the API never shows them.
func stripHashes(o agent.WebOptions) agent.WebOptions {
	dirs := make([]agent.ProtectedDir, len(o.ProtectedDirs))
	for i, d := range o.ProtectedDirs {
		d.Users = slices.Clone(d.Users)
		for j := range d.Users {
			d.Users[j].Hash = ""
		}
		dirs[i] = d
	}
	o.ProtectedDirs = dirs
	return o
}

// SetWebSettings saves the web settings of a domain and applies them.
func (s *Service) SetWebSettings(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, in agent.WebOptions) (WebSettings, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDomains)
	if err != nil {
		return WebSettings{}, err
	}
	if d.Kind == store.DomainAlias {
		return WebSettings{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	// This form does not carry the protected folders: they keep what they have.
	raw0, err := s.db.DomainWeb(ctx, d.ID)
	if err != nil {
		return WebSettings{}, err
	}
	in.ProtectedDirs = decodeWeb(raw0).ProtectedDirs
	in.Env = decodeWeb(raw0).Env                 // its own form: saving other settings does not change them
	in.Preview = decodeWeb(raw0).Preview         // its own switch
	in.Maintenance = decodeWeb(raw0).Maintenance // its own switch: saving other settings does not change it
	clean, err := in.Clean()
	if err != nil {
		return WebSettings{}, badField("options", validate.CodeFormat, err.Error())
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return WebSettings{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainWeb(ctx, tx, d.ID, string(raw), time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "domain.web", a.ID, "domain", d.ID, map[string]any{
			"domain": d.Name, "blocked": len(clean.Blocked), "hotlink": clean.Hotlink.Enabled, "compress": clean.Compress,
			"error_pages": len(clean.ErrorPages), "cache_rules": len(clean.CacheRules), "mime_types": len(clean.MimeTypes), "handlers": len(clean.Handlers),
		}))
	})
	if err != nil {
		return WebSettings{}, err
	}
	return WebSettings{WebOptions: stripHashes(clean), JobID: jobID}, nil
}

// SetMaintenance turns a domain's maintenance page on or off, or changes its
// text, and applies it (USR-WEB-12, ADR-0071).
func (s *Service) SetMaintenance(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, in agent.Maintenance) (WebSettings, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDomains)
	if err != nil {
		return WebSettings{}, err
	}
	if d.Kind == store.DomainAlias {
		return WebSettings{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	m, err := in.Clean()
	if err != nil {
		return WebSettings{}, badField("maintenance", validate.CodeFormat, err.Error())
	}
	raw0, err := s.db.DomainWeb(ctx, d.ID)
	if err != nil {
		return WebSettings{}, err
	}
	cur := decodeWeb(raw0)
	cur.Maintenance = m
	clean, err := cur.Clean()
	if err != nil {
		return WebSettings{}, badField("options", validate.CodeFormat, err.Error())
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return WebSettings{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainWeb(ctx, tx, d.ID, string(raw), time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "domain.maintenance", a.ID, "domain", d.ID, map[string]any{
			"domain": d.Name, "enabled": m.Enabled, "allow": len(m.Allow), "own_page": m.HTML != "", "from": m.From, "until": m.Until,
		}))
	})
	if err != nil {
		return WebSettings{}, err
	}
	return WebSettings{WebOptions: stripHashes(clean), JobID: jobID}, nil
}

// SetEnv saves the environment variables of a domain's scripts and apps and
// applies them (USR-ADV-05, ADR-0076). The values never go to the audit log.
func (s *Service) SetEnv(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, vars []agent.EnvVar) (WebSettings, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDomains)
	if err != nil {
		return WebSettings{}, err
	}
	if d.Kind == store.DomainAlias {
		return WebSettings{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	raw0, err := s.db.DomainWeb(ctx, d.ID)
	if err != nil {
		return WebSettings{}, err
	}
	cur := decodeWeb(raw0)
	cur.Env = vars
	clean, err := cur.Clean()
	if err != nil {
		return WebSettings{}, badField("env", validate.CodeFormat, err.Error())
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return WebSettings{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainWeb(ctx, tx, d.ID, string(raw), time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		names := make([]string, len(clean.Env))
		for i, v := range clean.Env {
			names[i] = v.Name
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "domain.env", a.ID, "domain", d.ID, map[string]any{"domain": d.Name, "names": names}))
	})
	if err != nil {
		return WebSettings{}, err
	}
	return WebSettings{WebOptions: stripHashes(clean), JobID: jobID}, nil
}

// protoWeb converts saved web settings for the agent request.
func protoWeb(o agent.WebOptions) *agentv1.WebOptions {
	w := &agentv1.WebOptions{
		ErrorPages: o.ErrorPages, Hotlink: o.Hotlink.Enabled, HotlinkHosts: o.Hotlink.Hosts, HotlinkExts: o.Hotlink.Extensions,
		HotlinkAllowEmpty: o.Hotlink.AllowEmpty, Blocked: o.Blocked, Compress: o.Compress, Microcache: o.Microcache,
	}
	for _, d := range o.ProtectedDirs {
		pd := &agentv1.ProtectedDir{Path: d.Path, Realm: d.Realm}
		for _, u := range d.Users {
			if !u.Locked { // locked by leech protection: cannot sign in
				pd.Users = append(pd.Users, &agentv1.HtUser{Name: u.Name, Hash: u.Hash})
			}
		}
		w.ProtectedDirs = append(w.ProtectedDirs, pd)
	}
	for _, r := range o.CacheRules {
		w.CacheRules = append(w.CacheRules, &agentv1.CacheRule{Exts: r.Extensions, Days: uint32(r.Days)}) //nolint:gosec // G115: 1..365 by Clean
	}
	w.Indexes = o.Indexes
	for _, e := range o.Env {
		w.Env = append(w.Env, &agentv1.EnvVar{Name: e.Name, Value: e.Value})
	}
	for _, r := range o.MimeTypes {
		w.MimeTypes = append(w.MimeTypes, &agentv1.MimeRule{Exts: r.Extensions, Type: r.Type})
	}
	for _, r := range o.Handlers {
		w.Handlers = append(w.Handlers, &agentv1.HandlerRule{Exts: r.Extensions, Handler: r.Handler})
	}
	if m := o.Maintenance; m.Enabled {
		w.Maintenance = &agentv1.Maintenance{
			Enabled: true, Title: m.Title, Message: m.Message, RetryMinutes: uint32(m.RetryMinutes), Allow: m.Allow, //nolint:gosec // G115: 1..1440 by Clean
			Html: m.HTML, From: m.From, Until: m.Until,
		}
	}
	if o.HSTS.Enabled {
		w.Hsts = &agentv1.HSTS{Enabled: true, MaxAgeDays: uint32(o.HSTS.MaxAgeDays), Subdomains: o.HSTS.Subdomains, Preload: o.HSTS.Preload} //nolint:gosec // G115: 1..730 by Clean
	}
	return w
}

// ProtectedInput is a protected folder as sent by the user: users with a
// password get a new hash, users without keep the one they have.
type ProtectedInput struct {
	Path   string          `json:"path"`
	Realm  string          `json:"realm"`
	Users  []ProtectedUser `json:"users"`
	MaxIPs int             `json:"max_ips"`
}

// ProtectedUser is a user of a protected folder as sent by the user.
type ProtectedUser struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	Unlock   bool   `json:"unlock"` // a user locked by leech protection may sign in again (so does a new password)
}

// SetProtectedDirs replaces the domain's password-protected folders (ADR-0025).
func (s *Service) SetProtectedDirs(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, in []ProtectedInput) (WebSettings, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDomains)
	if err != nil {
		return WebSettings{}, err
	}
	if d.Kind == store.DomainAlias {
		return WebSettings{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	raw, err := s.db.DomainWeb(ctx, d.ID)
	if err != nil {
		return WebSettings{}, err
	}
	cur := decodeWeb(raw)
	known := map[string]agent.HtUser{} // folder + "|" + user
	for _, pd := range cur.ProtectedDirs {
		for _, u := range pd.Users {
			known[pd.Path+"|"+u.Name] = u
		}
	}
	var dirs []agent.ProtectedDir
	for _, x := range in {
		pd := agent.ProtectedDir{Path: strings.TrimSuffix(x.Path, "/"), Realm: x.Realm, MaxIPs: x.MaxIPs}
		for _, u := range x.Users {
			k := known[pd.Path+"|"+u.Name]
			hash, locked := k.Hash, k.Locked && !u.Unlock
			if u.Password != "" {
				locked = false
				if err := validate.Password(u.Password); err != nil {
					return WebSettings{}, validate.WithField(err, "password")
				}
				b, err := bcrypt.GenerateFromPassword([]byte(u.Password), 10)
				if err != nil {
					return WebSettings{}, badField("password", validate.CodeTooLong, "bcrypt takes at most 72 bytes")
				}
				hash = string(b)
			}
			if hash == "" {
				return WebSettings{}, badField("password", validate.CodeRequired, "a new user needs a password: "+u.Name)
			}
			pd.Users = append(pd.Users, agent.HtUser{Name: u.Name, Hash: hash, Locked: locked})
		}
		dirs = append(dirs, pd)
	}
	cur.ProtectedDirs = dirs
	clean, err := cur.Clean()
	if err != nil {
		return WebSettings{}, badField("protected_dirs", validate.CodeFormat, err.Error())
	}
	enc, err := json.Marshal(clean)
	if err != nil {
		return WebSettings{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainWeb(ctx, tx, d.ID, string(enc), time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		users := 0
		for _, pd := range clean.ProtectedDirs {
			users += len(pd.Users)
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "domain.protected_dirs", a.ID, "domain", d.ID, map[string]any{
			"domain": d.Name, "folders": len(clean.ProtectedDirs), "users": users,
		}))
	})
	if err != nil {
		return WebSettings{}, err
	}
	return WebSettings{WebOptions: stripHashes(clean), JobID: jobID}, nil
}
