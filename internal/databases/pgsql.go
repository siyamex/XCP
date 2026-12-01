package databases

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
)

// PGStatus is PostgreSQL as the admin sees it (ADM-DB-07, ADR-0058).
type PGStatus struct {
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	Version   string `json:"version,omitempty"`
}

func pgView(r *agentv1.PGStatusResponse) PGStatus {
	return PGStatus{Installed: r.GetInstalled(), Enabled: r.GetEnabled(), Running: r.GetRunning(), Version: r.GetVersion()}
}

// PostgreSQL reports the PostgreSQL server (admins only).
func (s *Service) PostgreSQL(ctx context.Context, p *auth.Principal) (PGStatus, error) {
	if err := admin(p); err != nil {
		return PGStatus{}, err
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := s.agent.PGStatus(sctx, &agentv1.PGStatusRequest{})
	if err != nil {
		return PGStatus{}, err
	}
	return pgView(r), nil
}

// SetPostgreSQL turns PostgreSQL on or off. Off keeps the data; the
// accounts' PostgreSQL databases cannot be reached meanwhile.
func (s *Service) SetPostgreSQL(ctx context.Context, c auth.Client, p *auth.Principal, on bool) (PGStatus, error) {
	if err := admin(p); err != nil {
		return PGStatus{}, err
	}
	r, err := s.agent.PGSetEnabled(ctx, &agentv1.PGSetEnabledRequest{Enabled: on})
	if status.Code(err) == codes.NotFound {
		return PGStatus{}, apperr.NewConflict("not_installed", status.Convert(err).Message())
	}
	if err != nil {
		return PGStatus{}, err
	}
	_ = s.audit.Record(ctx, event(c, p, "postgresql.set", "", "server", "postgresql", map[string]any{"enabled": on}))
	return pgView(r), nil
}
