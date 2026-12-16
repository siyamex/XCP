package serversettings

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
)

// PHPIni is one PHP version's server-wide php.ini settings (ADM-WEB-05).
type PHPIni struct {
	Version string            `json:"version"`
	Values  map[string]string `json:"values"`
	Keys    []string          `json:"keys"` // what may be set
}

func agentErr(err error) error {
	switch status.Code(err) {
	case codes.InvalidArgument:
		return badField("values", status.Convert(err).Message())
	case codes.FailedPrecondition, codes.Aborted:
		return apperr.NewConflict("check_failed", status.Convert(err).Message())
	case codes.NotFound:
		return apperr.NewConflict("not_installed", status.Convert(err).Message())
	}
	return err
}

// PHPIni returns a PHP version's settings.
func (s *Service) PHPIni(ctx context.Context, p *auth.Principal, version string) (PHPIni, error) {
	if err := admin(p); err != nil {
		return PHPIni{}, err
	}
	if !phpVersionRe.MatchString(version) {
		return PHPIni{}, badField("version", "a PHP version is like 8.3")
	}
	res, err := s.agent.PHPGlobalIniGet(ctx, &agentv1.PHPGlobalIniGetRequest{Version: version})
	if err != nil {
		return PHPIni{}, agentErr(err)
	}
	out := PHPIni{Version: version, Values: res.GetValues(), Keys: res.GetKeys()}
	if out.Values == nil {
		out.Values = map[string]string{}
	}
	return out, nil
}

// SetPHPIni replaces a PHP version's settings; that PHP-FPM reloads.
// Domains' own values still win over these.
func (s *Service) SetPHPIni(ctx context.Context, c auth.Client, p *auth.Principal, version string, values map[string]string) (PHPIni, error) {
	if err := admin(p); err != nil {
		return PHPIni{}, err
	}
	if !phpVersionRe.MatchString(version) {
		return PHPIni{}, badField("version", "a PHP version is like 8.3")
	}
	for k, v := range values {
		if v == "" {
			delete(values, k)
		}
	}
	if err := agent.CheckGlobalPHPIni(values); err != nil {
		return PHPIni{}, badField("values", err.Error())
	}
	res, err := s.agent.PHPGlobalIniSet(ctx, &agentv1.PHPGlobalIniSetRequest{Version: version, Values: values})
	if err != nil {
		return PHPIni{}, agentErr(err)
	}
	if res.GetChanged() {
		_ = s.audit.Record(ctx, event(c, p, "server.php_ini", "php"+version, map[string]any{"version": version, "values": values}))
		s.syncAfterChange(ctx, "php "+version)
	}
	return s.PHPIni(ctx, p, version)
}
