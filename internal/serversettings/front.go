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

// Front is the web front (ADM-WEB-01): Apache alone, or Nginx in front.
type Front struct {
	Mode           string `json:"mode"` // apache or nginx
	NginxInstalled bool   `json:"nginx_installed"`
	NginxState     string `json:"nginx_state"`
}

// GetFront returns the web front (admins).
func (s *Service) GetFront(ctx context.Context, p *auth.Principal) (Front, error) {
	if err := admin(p); err != nil {
		return Front{}, err
	}
	r, err := s.agent.WebFrontGet(ctx, &agentv1.WebFrontGetRequest{})
	if err != nil {
		return Front{}, err
	}
	return Front{Mode: r.GetMode(), NginxInstalled: r.GetNginxInstalled(), NginxState: r.GetNginxState()}, nil
}

// SetFront puts Nginx in front of Apache or takes it away; Apache restarts.
func (s *Service) SetFront(ctx context.Context, c auth.Client, p *auth.Principal, mode string) (Front, error) {
	if err := admin(p); err != nil {
		return Front{}, err
	}
	if mode != agent.FrontApache && mode != agent.FrontNginx {
		return Front{}, badField("mode", "apache or nginx")
	}
	if _, err := s.agent.WebFrontSet(ctx, &agentv1.WebFrontSetRequest{Mode: mode}); err != nil {
		if status.Code(err) == codes.NotFound {
			return Front{}, apperr.NewConflict("not_installed", "Nginx is not installed: run xcp-install again")
		}
		return Front{}, agentErr(err)
	}
	if err := s.audit.Record(ctx, event(c, p, "server.web_front", "", map[string]any{"mode": mode})); err != nil {
		return Front{}, err
	}
	return s.GetFront(ctx, p)
}
