package domains

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/agent"
	agentv1 "github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// PHPSettings is a domain's PHP: its own version ("" = the account's) and
// its php.ini values (USR-DOM-09, USR-WEB-02).
type PHPSettings struct {
	Version   string            `json:"version"`
	Ini       map[string]string `json:"ini"`
	Versions  []string          `json:"versions"`  // what the domain may choose
	Keys      []string          `json:"keys"`      // the php.ini settings it may change
	Effective string            `json:"effective"` // the version it runs: its own or the account's
	JobID     string            `json:"job_id,omitempty"`
}

// allowedPHP returns the versions an account's package allows that are installed.
func (s *Service) allowedPHP(ctx context.Context, a *store.Account) ([]string, error) {
	res, err := s.agent.PHPVersions(ctx, &agentv1.PHPVersionsRequest{})
	if err != nil {
		return nil, err
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, v := range res.GetVersions() {
		if len(lim.PHPVersions) == 0 || slices.Contains(lim.PHPVersions, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *Service) phpView(ctx context.Context, a *store.Account, p store.DomainPHP) (PHPSettings, error) {
	versions, err := s.allowedPHP(ctx, a)
	if err != nil {
		return PHPSettings{}, err
	}
	v := PHPSettings{Version: p.Version, Ini: p.Ini, Versions: versions, Keys: agent.PHPIniKeys(), Effective: p.Version}
	if v.Ini == nil {
		v.Ini = map[string]string{}
	}
	if v.Effective == "" {
		v.Effective = a.PHPVersion
		if v.Effective == "" && s.defaults != nil {
			v.Effective, _ = s.defaults(ctx)
		}
	}
	return v, nil
}

// PHPSettings returns a domain's PHP settings.
func (s *Service) PHPSettings(ctx context.Context, p *auth.Principal, domainID string) (PHPSettings, error) {
	d, err := s.db.DomainByID(ctx, domainID)
	if err != nil {
		return PHPSettings{}, err
	}
	a, err := s.access(ctx, p, d.AccountID, FeatureDomains)
	if err != nil {
		return PHPSettings{}, err
	}
	cur, err := s.db.DomainPHPOf(ctx, d.ID)
	if err != nil {
		return PHPSettings{}, err
	}
	return s.phpView(ctx, a, cur)
}

// SetPHPSettings gives a domain its own PHP version (one the package allows
// and the server has; "" = the account's) and php.ini values (an empty
// value removes a setting). The domain gets a PHP-FPM pool of its own
// when either differs from the account's.
func (s *Service) SetPHPSettings(ctx context.Context, c auth.Client, p *auth.Principal, domainID, version string, ini map[string]string) (PHPSettings, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDomains)
	if err != nil {
		return PHPSettings{}, err
	}
	if d.Kind == store.DomainAlias {
		return PHPSettings{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	version = strings.TrimSpace(version)
	if version != "" {
		allowed, err := s.allowedPHP(ctx, a)
		if err != nil {
			return PHPSettings{}, err
		}
		if !slices.Contains(allowed, version) {
			return PHPSettings{}, badField("version", validate.CodeFormat, "PHP "+version+" is not available for this account")
		}
	}
	clean := map[string]string{}
	for k, v := range ini {
		if v = strings.TrimSpace(v); v != "" {
			clean[strings.TrimSpace(k)] = v
		}
	}
	if err := agent.CheckPHPIni(clean); err != nil {
		return PHPSettings{}, badField("ini", validate.CodeFormat, strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": "))
	}
	want := store.DomainPHP{Version: version, Ini: clean}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetDomainPHP(ctx, tx, d.ID, want); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "domain.php", a.ID, "domain", d.ID, map[string]any{
			"domain": d.Name, "version": version, "ini": slices.Sorted(maps.Keys(clean)),
		}))
	})
	if err != nil {
		return PHPSettings{}, err
	}
	v, err := s.phpView(ctx, a, want)
	v.JobID = jobID
	return v, err
}
