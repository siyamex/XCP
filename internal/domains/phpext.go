package domains

import (
	"context"
	"database/sql"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// PHP extensions an account turns on or off (USR-WEB-03, ADR-0100).

// PHPExtension is one extension the admin allows, as the account sees it.
type PHPExtension struct {
	Name      string   `json:"name"`
	Versions  []string `json:"versions"`   // PHP versions that have it installed
	DefaultOn bool     `json:"default_on"` // loaded by default
	On        bool     `json:"on"`         // loaded for this account
}

// PHPExtensions is the account's page.
type PHPExtensions struct {
	Extensions []PHPExtension `json:"extensions"`
	Enable     []string       `json:"enable"`
	Disable    []string       `json:"disable"`
	JobID      string         `json:"job_id,omitempty"`
}

func (s *Service) phpExtAccount(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	return s.access(ctx, p, accountID, FeaturePHPExt)
}

func (s *Service) phpExtView(ctx context.Context, enable, disable []string) (PHPExtensions, error) {
	out := PHPExtensions{Extensions: []PHPExtension{}, Enable: append([]string{}, enable...), Disable: append([]string{}, disable...)}
	var allowed []string
	if s.phpExtAllowed != nil {
		allowed = s.phpExtAllowed(ctx)
	}
	res, err := s.agent.PHPExtensionList(ctx, &agentv1.PHPExtensionListRequest{})
	if err != nil {
		return out, err
	}
	for _, name := range allowed {
		e := PHPExtension{Name: name, Versions: []string{}}
		for _, v := range res.GetVersions() {
			switch {
			case slices.Contains(v.GetEnabled(), name):
				e.Versions, e.DefaultOn = append(e.Versions, v.GetVersion()), true
			case slices.Contains(v.GetAvailable(), name):
				e.Versions = append(e.Versions, v.GetVersion())
			}
		}
		if len(e.Versions) == 0 {
			continue // not installed for any version
		}
		e.On = (e.DefaultOn && !slices.Contains(disable, name)) || slices.Contains(enable, name)
		out.Extensions = append(out.Extensions, e)
	}
	return out, nil
}

// PHPExtensions returns the extensions the admin allows with the account's choices.
func (s *Service) PHPExtensions(ctx context.Context, p *auth.Principal, accountID string) (PHPExtensions, error) {
	a, err := s.phpExtAccount(ctx, p, accountID)
	if err != nil {
		return PHPExtensions{}, err
	}
	en, dis, err := store.AccountPHPExt(ctx, s.db.R, a.ID)
	if err != nil {
		return PHPExtensions{}, err
	}
	return s.phpExtView(ctx, en, dis)
}

// SetPHPExtensions saves which extensions the account turns on and off. They are
// tried on the account's websites first (PHP-FPM's own check), so a choice that does
// not load never stops later changes. Names must be on the admin's list.
func (s *Service) SetPHPExtensions(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, enable, disable []string) (PHPExtensions, error) {
	a, err := s.phpExtAccount(ctx, p, accountID)
	if err != nil {
		return PHPExtensions{}, err
	}
	if err := changeable(a); err != nil {
		return PHPExtensions{}, err
	}
	norm := func(l []string) []string {
		out := slices.Clone(l)
		slices.Sort(out)
		return slices.Compact(out)
	}
	enable, disable = norm(enable), norm(disable)
	if err := agent.CheckPHPExtensions(enable, disable); err != nil {
		return PHPExtensions{}, badField("extensions", validate.CodeFormat, "PHP extension names, none both on and off")
	}
	var allowed []string
	if s.phpExtAllowed != nil {
		allowed = s.phpExtAllowed(ctx)
	}
	for _, n := range slices.Concat(enable, disable) {
		if !slices.Contains(allowed, n) {
			return PHPExtensions{}, badField("extensions", validate.CodeFormat, n+" is not one the server lets you turn on or off")
		}
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return PHPExtensions{}, err
	}
	req, err := s.siteRequest(ctx, a, lim, nil)
	if err != nil {
		return PHPExtensions{}, err
	}
	req.PhpEnable, req.PhpDisable = enable, disable
	if _, err := s.agent.SiteApply(ctx, req); err != nil {
		switch status.Code(err) {
		case codes.InvalidArgument:
			return PHPExtensions{}, badField("extensions", validate.CodeFormat, status.Convert(err).Message())
		case codes.FailedPrecondition:
			return PHPExtensions{}, apperr.NewConflict("check_failed", "PHP did not accept these extensions: "+status.Convert(err).Message())
		case codes.NotFound: // no web server: saved for when there is one
		default:
			return PHPExtensions{}, err
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAccountPHPExt(ctx, tx, a.ID, enable, disable); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "web.php_extensions", a.ID, "account", a.ID, map[string]any{"enable": enable, "disable": disable}))
	})
	if err != nil {
		return PHPExtensions{}, err
	}
	v, err := s.phpExtView(ctx, enable, disable)
	v.JobID = jobID
	return v, err
}
