// Package waf is the web application firewall's panel side (ADM-SEC-04,
// USR-WEB-10, ADR-0064): a domain's mode (the server's default, on, detect
// or off) and the CRS rules switched off for it, and the audit log.
package waf

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureWAF lets a customer change their domains' firewall.
const FeatureWAF = "waf"

// Modes of a domain.
const (
	ModeDefault = ""
	ModeOn      = "on"
	ModeDetect  = "detect"
	ModeOff     = "off"
)

// Sites queues the job that renders an account's virtual hosts.
type Sites interface {
	EnqueueSite(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error)
}

// Service is the firewall's panel side.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	agent agentrpc.Client
	sites Sites
	deflt func(ctx context.Context) string // the server's default mode
}

// NewService returns the service; deflt gives the server's default mode.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, ag agentrpc.Client, sites Sites, deflt func(ctx context.Context) string) *Service {
	return &Service{db: db, audit: rec, plans: pl, agent: ag, sites: sites, deflt: deflt}
}

func engine(mode string) string {
	switch mode {
	case ModeOn:
		return agent.WAFOn
	case ModeDetect:
		return agent.WAFDetect
	}
	return ""
}

// Vhosts gives the domains package each domain's effective firewall.
func (s *Service) Vhosts(ctx context.Context, accountID string) (map[string]domains.WAFVhost, error) {
	set, err := store.AccountDomainWAF(ctx, s.db.R, accountID)
	if err != nil {
		return nil, err
	}
	ds, err := s.db.ListDomains(ctx, accountID)
	if err != nil {
		return nil, err
	}
	def := s.deflt(ctx)
	out := map[string]domains.WAFVhost{}
	for _, d := range ds {
		w := set[d.ID]
		mode := w.Mode
		if mode == ModeDefault {
			mode = def
		}
		out[d.ID] = domains.WAFVhost{Engine: engine(mode), Disabled: w.Disabled}
	}
	return out, nil
}

// Domain is a domain's firewall as the panel shows it.
type Domain struct {
	DomainID  string `json:"domain_id"`
	Name      string `json:"name"`
	Mode      string `json:"mode"`      // its own: "", on, detect or off
	Effective string `json:"effective"` // on, detect or off
	Disabled  []int  `json:"disabled"`
}

// Overview is an account's domains with their firewall.
type Overview struct {
	Installed  bool     `json:"installed"`
	CRSVersion string   `json:"crs_version"`
	Default    string   `json:"default"` // the server's
	CanChange  bool     `json:"can_change"`
	Domains    []Domain `json:"domains"`
}

func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string, change bool) (*store.Account, bool, error) {
	if p == nil {
		return nil, false, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, false, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, false, store.ErrNotFound
		}
		return a, true, nil
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, false, store.ErrNotFound
		}
		_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return nil, false, err
		}
		can := slices.Contains(features, FeatureWAF)
		if change && !can {
			return nil, false, apperr.ErrForbidden
		}
		return a, can, nil
	}
	return nil, false, apperr.ErrForbidden
}

// Get returns an account's domains with their firewall.
func (s *Service) Get(ctx context.Context, p *auth.Principal, accountID string) (Overview, error) {
	a, can, err := s.access(ctx, p, accountID, false)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Default: s.deflt(ctx), CanChange: can, Domains: []Domain{}}
	if st, err := s.agent.WAFStatus(ctx, &agentv1.WAFStatusRequest{}); err == nil {
		o.Installed, o.CRSVersion = st.GetInstalled(), st.GetCrsVersion()
	}
	set, err := store.AccountDomainWAF(ctx, s.db.R, a.ID)
	if err != nil {
		return o, err
	}
	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return o, err
	}
	for _, d := range ds {
		if d.Kind == store.DomainAlias {
			continue // shows its domain's site, with that domain's firewall
		}
		w := set[d.ID]
		eff := w.Mode
		if eff == ModeDefault {
			eff = o.Default
		}
		if w.Disabled == nil {
			w.Disabled = []int{}
		}
		o.Domains = append(o.Domains, Domain{DomainID: d.ID, Name: d.Name, Mode: w.Mode, Effective: eff, Disabled: w.Disabled})
	}
	return o, nil
}

// SetInput changes a domain's firewall.
type SetInput struct {
	Mode     string `json:"mode"`
	Disabled []int  `json:"disabled"`
}

// Set changes a domain's firewall; the site job applies it.
func (s *Service) Set(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, in SetInput) (string, error) {
	d, err := s.db.DomainByID(ctx, domainID)
	if err != nil {
		return "", err
	}
	a, _, err := s.access(ctx, p, d.AccountID, true)
	if err != nil {
		return "", err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return "", apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	if d.Kind == store.DomainAlias {
		return "", &validate.Error{Field: "domain", Code: validate.CodeFormat, Message: "an alias shows another domain's site: set it there"}
	}
	switch in.Mode {
	case ModeDefault, ModeOn, ModeDetect, ModeOff:
	default:
		return "", &validate.Error{Field: "mode", Code: validate.CodeFormat, Message: "mode: empty (the server's), on, detect or off"}
	}
	seen := map[int]bool{}
	var ids []int
	for _, id := range in.Disabled {
		if id < 1 || id > 99999999 {
			return "", &validate.Error{Field: "disabled", Code: validate.CodeFormat, Message: "rule IDs are numbers like 942100"}
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > agent.MaxWAFDisabled {
		return "", &validate.Error{Field: "disabled", Code: validate.CodeFormat, Message: "at most 100 rules"}
	}
	slices.Sort(ids)
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainWAF(ctx, tx, d.ID, store.DomainWAF{Mode: in.Mode, Disabled: ids}); err != nil {
			return err
		}
		if jobID, err = s.sites.EnqueueSite(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "waf.set", Result: audit.ResultOK,
			TargetType: "domain", TargetID: d.ID, AccountID: a.ID, Details: map[string]any{"domain": d.Name, "mode": in.Mode, "disabled": ids},
			ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
		})
	})
	return jobID, err
}

// Entry is a logged request.
type Entry struct {
	Time   string `json:"time"`
	Client string `json:"client"`
	Host   string `json:"host"`
	Method string `json:"method"`
	URI    string `json:"uri"`
	Status int    `json:"status"`
	Rules  []Rule `json:"rules"`
}

// Rule is a rule that fired.
type Rule struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// Log returns what the firewall logged for an account's domains; with no
// account (admins only), for every site.
func (s *Service) Log(ctx context.Context, p *auth.Principal, accountID string, limit int) ([]Entry, error) {
	req := &agentv1.WAFLogRequest{Limit: uint32(min(max(limit, 1), agent.WAFLogMax))} //nolint:gosec // G115: bounded
	if accountID == "" {
		if p == nil || p.Login.Role != store.RoleAdmin {
			return nil, apperr.ErrForbidden
		}
		req.All = true
	} else {
		a, _, err := s.access(ctx, p, accountID, false)
		if err != nil {
			return nil, err
		}
		ds, err := s.db.ListDomains(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			n := strings.TrimPrefix(d.Name, "*.")
			req.Hosts = append(req.Hosts, n, "www."+n)
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := s.agent.WAFLog(sctx, req)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, e := range r.GetEntries() {
		v := Entry{Time: e.GetTime(), Client: e.GetClient(), Host: e.GetHost(), Method: e.GetMethod(), URI: e.GetUri(), Status: int(e.GetStatus()), Rules: []Rule{}}
		for _, x := range e.GetRules() {
			v.Rules = append(v.Rules, Rule{ID: x.GetId(), Message: x.GetMessage()})
		}
		out = append(out, v)
	}
	return out, nil
}
