package domains

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
)

// JobSiteApply re-applies all websites of an account after a domain or
// redirect change. It shares the account's lock key, so it runs in order
// with the account's own jobs.
const JobSiteApply = "site.apply"

type jobPayload struct {
	AccountID string `json:"account_id"`
}

// RegisterJobs adds the domain job handlers to a worker.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobSiteApply, 4, s.siteJob)
}

func (s *Service) enqueue(ctx context.Context, tx *sql.Tx, p *auth.Principal, accountID string) (string, error) {
	return s.EnqueueSite(ctx, tx, p.Login.ID, accountID)
}

// EnqueueSite queues, inside tx, the job that applies an account's websites
// again (after a certificate changed, for example).
func (s *Service) EnqueueSite(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error) {
	return s.jobs.EnqueueTx(ctx, tx, JobSiteApply, jobPayload{AccountID: accountID}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "account:" + accountID, MaxAttempts: 3, CreatedBy: createdBy,
	})
}

// CertSource gives the websites their certificates (package ssl).
type CertSource interface {
	// SiteTLS returns the certificate a domain's site serves (nil: none) and
	// whether HTTP redirects to HTTPS.
	SiteTLS(ctx context.Context, d store.Domain) (*agentv1.TLS, bool, error)
	// Hostname is the server's own name, which no account may add.
	Hostname(ctx context.Context) string
}

// SetCertSource connects the certificate source; without one, sites are HTTP only.
func (s *Service) SetCertSource(c CertSource) { s.certs = c }

var canonicals = map[string]agentv1.Canonical{
	store.CanonicalBoth: agentv1.Canonical_CANONICAL_UNSPECIFIED,
	store.CanonicalWWW:  agentv1.Canonical_CANONICAL_WWW,
	store.CanonicalBare: agentv1.Canonical_CANONICAL_BARE,
}

// SiteRequest builds the agent request that configures all of an account's
// websites: one virtual host per domain, aliases showing their domain's
// document root. The account job (package accounts) uses it too.
func (s *Service) SiteRequest(ctx context.Context, a *store.Account, lim plans.Limits) (*agentv1.SiteApplyRequest, error) {
	return s.siteRequest(ctx, a, lim, nil)
}

// siteRequest builds the request; patch, when set, changes the custom
// directives before they go in (to try new ones before saving them).
func (s *Service) siteRequest(ctx context.Context, a *store.Account, lim plans.Limits, patch func(acct *string, domains map[string]string)) (*agentv1.SiteApplyRequest, error) {
	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	if len(ds) == 0 {
		return nil, fmt.Errorf("account %s has no domains", a.Username)
	}
	rs, err := s.db.ListRedirects(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	webs, err := s.db.AccountDomainWeb(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	phps, err := s.db.AccountDomainPHP(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	acctInc, domInc, err := store.AccountWebIncludes(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	appPorts, err := store.AccountAppPorts(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	wafs := map[string]WAFVhost{}
	if s.waf != nil {
		if wafs, err = s.waf(ctx, a.ID); err != nil {
			return nil, err
		}
	}
	if patch != nil {
		patch(&acctInc, domInc)
	}
	// The customer's own directives come after the admin's, if the package allows them (USR-DOM-10).
	_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	if slices.Contains(features, FeatureDirectives) {
		own, err := store.AccountUserIncludes(ctx, s.db.R, a.ID)
		if err != nil {
			return nil, err
		}
		for id, c := range own {
			if domInc[id] != "" {
				c = domInc[id] + string(rune(10)) + c
			}
			domInc[id] = c
		}
	}
	byID := index(ds)
	phpVersion, uploadMB := a.PHPVersion, 0
	if s.defaults != nil {
		dv, up := s.defaults(ctx)
		if phpVersion == "" {
			phpVersion = dv
		}
		uploadMB = up
	}
	req := &agentv1.SiteApplyRequest{
		Username: a.Username, Uid: uint32(a.UID), PhpVersion: phpVersion, //nolint:gosec // G115: UID is 10000..59999 by schema
		Suspended: a.Status == store.AccountSuspended, MaxChildren: lim.PHPWorkers(), UploadMaxMb: uint32(max(uploadMB, 0)), //nolint:gosec // G115: 1..2048
		Userdir: s.userDir != nil && s.userDir(ctx), Include: acctInc,
	}
	// Extensions the account turned on or off, kept to the admin's list while the package allows them (USR-WEB-03).
	if slices.Contains(features, FeaturePHPExt) && s.phpExtAllowed != nil {
		en, dis, err := store.AccountPHPExt(ctx, s.db.R, a.ID)
		if err != nil {
			return nil, err
		}
		allowed := s.phpExtAllowed(ctx)
		keep := func(l []string) []string {
			return slices.DeleteFunc(slices.Clone(l), func(n string) bool { return !slices.Contains(allowed, n) })
		}
		req.PhpEnable, req.PhpDisable = keep(en), keep(dis)
	}
	if s.pool != nil {
		pm, children, idle, maxReq, term := s.pool(ctx)
		req.Pm, req.IdleTimeout, req.MaxRequests, req.TerminateTimeout = pm, idle, maxReq, term
		req.MaxChildren = lim.PHPWorkers(children)
	}
	for _, d := range ds {
		root := d.DocRoot
		if d.Kind == store.DomainAlias {
			root = byID[d.ParentID].DocRoot
		}
		v := &agentv1.VirtualHost{Name: d.Name, DocRoot: root, Canonical: canonicals[d.Canonical]}
		// An alias shows its parent's site, with the parent's settings.
		wid := d.ID
		if d.Kind == store.DomainAlias {
			wid = d.ParentID
		}
		if raw, ok := webs[wid]; ok {
			o := decodeWeb(raw)
			v.Web = protoWeb(o)
			if o.Preview && d.Kind != store.DomainAlias && s.previewDomain != nil {
				v.PreviewHost = previewHost(&d, s.previewDomain(ctx))
			}
		}
		if ph, ok := phps[wid]; ok {
			v.PhpVersion, v.PhpIni = ph.Version, ph.Ini
		}
		v.Include = domInc[wid]
		v.AppPort = uint32(appPorts[wid]) //nolint:gosec // G115: 20000..29999 by schema
		if w, ok := wafs[wid]; ok && w.Engine != "" {
			v.Waf = w.Engine
			for _, id := range w.Disabled {
				v.WafDisabled = append(v.WafDisabled, uint32(id)) //nolint:gosec // G115: rule IDs are checked positive
			}
		}
		if s.certs != nil {
			if v.Tls, v.ForceHttps, err = s.certs.SiteTLS(ctx, d); err != nil {
				return nil, err
			}
		}
		for _, r := range rs {
			if r.DomainID == d.ID {
				v.Redirects = append(v.Redirects, &agentv1.Redirect{
					Path: r.Path, Target: r.Target, Code: uint32(r.Code), KeepPath: r.KeepPath, //nolint:gosec // G115: 301..308 by schema
				})
			}
		}
		req.Vhosts = append(req.Vhosts, v)
	}
	ded, err := store.AccountServerIPs(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	for _, ip := range ded {
		req.Addresses = append(req.Addresses, ip.Address)
	}
	return req, nil
}

// siteJob configures the account's websites through the agent.
func (s *Service) siteJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p jobPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		// The account's own job configures the websites once it is set up.
		return map[string]string{"skipped": "account is " + a.Status}, nil
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	req, err := s.SiteRequest(ctx, a, lim)
	if err != nil {
		return nil, err
	}
	r.Logf("configuring %d domain(s) of %s", len(req.GetVhosts()), a.Username)
	res, err := s.agent.SiteApply(ctx, req)
	switch {
	case status.Code(err) == codes.NotFound:
		r.Logf("no web server installed")
		return map[string]string{"website": "skipped: no web server installed"}, nil
	case err != nil:
		return nil, permanentIfRefused(err)
	}
	return map[string]any{"website": "configured", "domains": len(req.GetVhosts()), "changed": res.GetChanged()}, nil
}

// permanentIfRefused stops retrying when the agent refused the request
// itself (bad input, a foreign Linux user): retrying cannot help.
func permanentIfRefused(err error) error {
	switch status.Code(err) {
	case codes.InvalidArgument, codes.FailedPrecondition, codes.PermissionDenied:
		return jobs.Permanent(err)
	}
	return err
}
