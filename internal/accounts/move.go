package accounts

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// MaxMove is how many accounts one move takes.
const MaxMove = 500

// MoveResult is what happened to one account of a move.
type MoveResult struct {
	ID       string `json:"id"`
	Username string `json:"username,omitempty"`
	JobID    string `json:"job_id,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Move gives accounts to another owner (ADM-ACC-08): a reseller, or the
// admins with ownerID "". Packages belong to one owner, so each account gets
// packageID, one of the new owner's. The reseller's limits are checked
// account by account, in order; an account that does not fit stays where it
// is and the others still move. Admins only.
func (s *Service) Move(ctx context.Context, c auth.Client, p *auth.Principal, ids []string, ownerID, packageID string) ([]MoveResult, error) {
	if err := adminOnly(p); err != nil {
		return nil, err
	}
	if len(ids) == 0 || len(ids) > MaxMove {
		return nil, &validate.Error{Field: "account_ids", Code: validate.CodeFormat, Message: "give 1 to 500 accounts"}
	}
	loginOwner := p.Login.ID
	if ownerID != "" {
		r, err := s.db.LoginByID(ctx, ownerID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && r.Role != store.RoleReseller) {
			return nil, &validate.Error{Field: "owner_id", Code: validate.CodeFormat, Message: "no such reseller"}
		} else if err != nil {
			return nil, err
		}
		loginOwner = r.ID
	}
	pk, err := s.db.PackageByID(ctx, packageID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && pk.OwnerID != ownerID) {
		return nil, &validate.Error{Field: "package_id", Code: validate.CodeFormat, Message: "the package must be one of the new owner's"}
	} else if err != nil {
		return nil, err
	}
	out := make([]MoveResult, 0, len(ids))
	for _, id := range ids {
		r := MoveResult{ID: id}
		r.Username, r.JobID, err = s.moveOne(ctx, c, p, id, ownerID, pk, loginOwner)
		if err != nil {
			var ae *apperr.Conflict
			var ve *validate.Error
			switch {
			case errors.Is(err, store.ErrNotFound):
				r.Error = "no such account"
			case errors.As(err, &ae):
				r.Error = ae.Message
			case errors.As(err, &ve):
				r.Error = ve.Message
			default:
				return out, err
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) moveOne(ctx context.Context, c auth.Client, p *auth.Principal, id, ownerID string, pk *store.Package, loginOwner string) (string, string, error) {
	a, err := s.db.AccountByID(ctx, id)
	if err != nil {
		return "", "", err
	}
	if a.OwnerID == ownerID && a.PackageID == pk.ID {
		return a.Username, "", nil
	}
	if !slices.Contains(editable, a.Status) {
		return a.Username, "", apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	lim, _, err := s.plans.Entitlements(ctx, pk.ID)
	if err != nil {
		return a.Username, "", err
	}
	if err := s.checkPHP(ctx, a.PHPVersion, lim); err != nil {
		return a.Username, "", err
	}
	except := ""
	if a.OwnerID == ownerID {
		except = a.ID
	}
	if err := s.checkQuota(ctx, ownerID, pk.ID, except); err != nil {
		return a.Username, "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.MoveAccount(ctx, tx, a.ID, ownerID, pk.ID, loginOwner); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, p, JobApply, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.move", a.ID, map[string]any{
			"owner_from": a.OwnerID, "owner_to": ownerID, "package_from": a.PackageID, "package_to": pk.ID,
		}))
	})
	return a.Username, jobID, err
}
