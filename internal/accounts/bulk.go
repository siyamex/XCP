package accounts

import (
	"context"
	"errors"
	"fmt"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bulk actions on many accounts at once (RSL-ACC-07, ADR-0078).

// Bulk actions.
const (
	BulkSuspend       = "suspend"
	BulkUnsuspend     = "unsuspend"
	BulkChangePackage = "change_package"
)

// MaxBulk is the most accounts one request may name.
const MaxBulk = 100

// BulkInput names the accounts and what to do with each.
type BulkInput struct {
	Action     string   `json:"action"`
	AccountIDs []string `json:"account_ids"`
	Reason     string   `json:"reason"`     // suspend
	PackageID  string   `json:"package_id"` // change_package
}

// BulkResult is what happened to one account.
type BulkResult struct {
	AccountID string `json:"account_id"`
	Username  string `json:"username"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	JobID     string `json:"job_id,omitempty"`
}

// bulkError is what is safe to show for a failure of one account.
func bulkError(err error) string {
	var c *apperr.Conflict
	var v *validate.Error
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "no such account"
	case errors.Is(err, apperr.ErrForbidden):
		return "not allowed"
	case errors.As(err, &c), errors.As(err, &v):
		return err.Error()
	}
	return "failed"
}

// Bulk does one action on up to MaxBulk accounts, each as its own change
// with its own checks, audit entry and job, so one that cannot be changed (a
// customer of someone else, an account in the wrong state, a package over
// the quota) does not stop the others. Results are in the order asked.
func (s *Service) Bulk(ctx context.Context, c auth.Client, p *auth.Principal, in BulkInput) ([]BulkResult, error) {
	var priv string
	switch in.Action {
	case BulkSuspend, BulkUnsuspend:
		priv = store.PrivSuspend
	case BulkChangePackage:
		priv = store.PrivModify
	default:
		return nil, &validate.Error{Field: "action", Code: validate.CodeFormat, Message: "suspend, unsuspend or change_package"}
	}
	if err := s.allowed(ctx, p, priv); err != nil {
		return nil, err
	}
	if len(in.AccountIDs) == 0 {
		return nil, &validate.Error{Field: "account_ids", Code: validate.CodeRequired, Message: "choose at least one account"}
	}
	if len(in.AccountIDs) > MaxBulk {
		return nil, &validate.Error{Field: "account_ids", Code: validate.CodeTooLong, Message: fmt.Sprintf("at most %d accounts at once", MaxBulk)}
	}
	if in.Action == BulkChangePackage {
		if _, err := s.plans.GetPackage(ctx, p, in.PackageID); errors.Is(err, store.ErrNotFound) {
			return nil, &validate.Error{Field: "package_id", Code: validate.CodeFormat, Message: "no such package"}
		} else if err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	out := make([]BulkResult, 0, len(in.AccountIDs))
	for _, id := range in.AccountIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		r := BulkResult{AccountID: id}
		cur, err := s.account(ctx, p, id) // the same scope as a single change: another's customer is "no such account"
		if err != nil {
			r.Error = bulkError(err)
			out = append(out, r)
			continue
		}
		r.Username = cur.Username
		var acc Account
		switch in.Action {
		case BulkSuspend:
			acc, err = s.Suspend(ctx, c, p, id, in.Reason)
		case BulkUnsuspend:
			acc, err = s.Unsuspend(ctx, c, p, id)
		case BulkChangePackage:
			if cur.PackageID == in.PackageID {
				r.OK = true // already there
				out = append(out, r)
				continue
			}
			acc, err = s.Update(ctx, c, p, id, UpdateInput{PackageID: in.PackageID, Email: cur.Email, PHPVersion: cur.PHPVersion})
		}
		if err != nil {
			r.Error = bulkError(err)
		} else {
			r.OK, r.JobID = true, acc.JobID
		}
		out = append(out, r)
	}
	return out, nil
}
