package domains

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// WebInclude are the admin's custom Apache directives of an account or a
// domain (ADM-WEB-03).
type WebInclude struct {
	Content string `json:"content"`
	JobID   string `json:"job_id,omitempty"`
}

// includeTarget loads the account (and domain) of an include; admins only.
func (s *Service) includeTarget(ctx context.Context, p *auth.Principal, scope, id string) (*store.Account, *store.Domain, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return nil, nil, apperr.ErrForbidden
	}
	if scope == store.IncludeAccount {
		a, err := s.db.AccountByID(ctx, id)
		return a, nil, err
	}
	d, err := s.db.DomainByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	a, err := s.db.AccountByID(ctx, d.AccountID)
	return a, d, err
}

// GetWebInclude returns the custom directives of an account or a domain.
func (s *Service) GetWebInclude(ctx context.Context, p *auth.Principal, scope, id string) (WebInclude, error) {
	if _, _, err := s.includeTarget(ctx, p, scope, id); err != nil {
		return WebInclude{}, err
	}
	c, err := store.WebInclude(ctx, s.db.R, scope, id)
	return WebInclude{Content: c}, err
}

// SetWebInclude tries the custom directives on the account's websites and
// saves them only when Apache accepts them, so that a mistake never stops
// the account's later changes; "" removes them.
func (s *Service) SetWebInclude(ctx context.Context, c auth.Client, p *auth.Principal, scope, id, content string) (WebInclude, error) {
	a, d, err := s.includeTarget(ctx, p, scope, id)
	if err != nil {
		return WebInclude{}, err
	}
	if err := changeable(a); err != nil {
		return WebInclude{}, err
	}
	if d != nil && d.Kind == store.DomainAlias {
		return WebInclude{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	content = strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	if err := agent.CheckWebInclude(content); err != nil {
		return WebInclude{}, badField("content", validate.CodeFormat, err.Error())
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return WebInclude{}, err
	}
	req, err := s.siteRequest(ctx, a, lim, func(acct *string, doms map[string]string) {
		if scope == store.IncludeAccount {
			*acct = content
		} else {
			doms[id] = content
		}
	})
	if err != nil {
		return WebInclude{}, err
	}
	if _, err := s.agent.SiteApply(ctx, req); err != nil {
		switch status.Code(err) {
		case codes.InvalidArgument:
			return WebInclude{}, badField("content", validate.CodeFormat, status.Convert(err).Message())
		case codes.FailedPrecondition:
			return WebInclude{}, apperr.NewConflict("check_failed", status.Convert(err).Message())
		case codes.NotFound: // no web server: saved for when there is one
		default:
			return WebInclude{}, err
		}
	}
	targetID, name := a.ID, a.Username
	if d != nil {
		targetID, name = d.ID, d.Name
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetWebInclude(ctx, tx, scope, id, content, time.Now().UTC()); err != nil {
			return err
		}
		// Apply again from what is saved, in case a job ran meanwhile.
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "web.include", a.ID, scope, targetID, map[string]any{"name": name, "bytes": len(content)}))
	})
	if err != nil {
		return WebInclude{}, err
	}
	return WebInclude{Content: content, JobID: jobID}, nil
}
