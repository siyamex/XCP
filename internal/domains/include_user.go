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

// A customer's own Apache directives for a domain (USR-DOM-10, ADR-0087).

// UserInclude is a customer's directives of a domain.
type UserInclude struct {
	Content string `json:"content"`
	JobID   string `json:"job_id,omitempty"`
}

// UserDirectives returns a domain's customer directives. The package must have the feature.
func (s *Service) UserDirectives(ctx context.Context, p *auth.Principal, domainID string) (UserInclude, error) {
	d, err := s.db.DomainByID(ctx, domainID)
	if err != nil {
		return UserInclude{}, err
	}
	if _, err := s.access(ctx, p, d.AccountID, FeatureDirectives); err != nil {
		return UserInclude{}, err
	}
	c, err := store.UserInclude(ctx, s.db.R, d.ID)
	return UserInclude{Content: c}, err
}

// SetUserDirectives checks the directives against the allowed list, tries
// them on the account's websites and saves them only when Apache accepts
// them, so that a mistake never stops later changes; "" removes them.
func (s *Service) SetUserDirectives(ctx context.Context, c auth.Client, p *auth.Principal, domainID, content string) (UserInclude, error) {
	d, a, err := s.domainForChange(ctx, p, domainID, FeatureDirectives)
	if err != nil {
		return UserInclude{}, err
	}
	if d.Kind == store.DomainAlias {
		return UserInclude{}, badField("domain", validate.CodeFormat, "an alias shows another domain's site: set it there")
	}
	content = strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
	if err := agent.CheckUserInclude(content); err != nil {
		return UserInclude{}, badField("content", validate.CodeFormat, err.Error())
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return UserInclude{}, err
	}
	// Apply it as it would be, merged after the admin's.
	admin, err := store.WebInclude(ctx, s.db.R, store.IncludeDomain, d.ID)
	if err != nil {
		return UserInclude{}, err
	}
	req, err := s.siteRequest(ctx, a, lim, func(_ *string, doms map[string]string) {
		doms[d.ID] = admin
	})
	if err != nil {
		return UserInclude{}, err
	}
	for _, v := range req.GetVhosts() {
		if v.GetName() == d.Name {
			v.Include = strings.TrimSpace(admin + "\n" + content)
		}
	}
	if _, err := s.agent.SiteApply(ctx, req); err != nil {
		switch status.Code(err) {
		case codes.InvalidArgument:
			return UserInclude{}, badField("content", validate.CodeFormat, status.Convert(err).Message())
		case codes.FailedPrecondition:
			return UserInclude{}, apperr.NewConflict("check_failed", "the web server did not accept these directives: "+status.Convert(err).Message())
		case codes.NotFound: // no web server: saved for when there is one
		default:
			return UserInclude{}, err
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetUserInclude(ctx, tx, d.ID, content, time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "web.user_include", a.ID, "domain", d.ID, map[string]any{"name": d.Name, "bytes": len(content)}))
	})
	if err != nil {
		return UserInclude{}, err
	}
	return UserInclude{Content: content, JobID: jobID}, nil
}
