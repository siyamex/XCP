package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Ways an add-on is delivered (ADR-0230): its limits only, by a person, or by a module.
const (
	FulfilLimits = ""
	FulfilManual = "manual"
	FulfilModule = "module"

	// JobFulfil calls a product's module: create, renew or terminate.
	JobFulfil = "billing.fulfil"

	moduleAD      = "billing.module_secret"
	maxDetail     = 2000
	minModuleSecr = 16
)

// checkFulfil validates how an add-on is delivered; secret is the new module secret ("" keeps the saved one).
func checkFulfil(a *Addon, hadSecret bool) error {
	a.ModuleURL = strings.TrimSpace(a.ModuleURL)
	switch a.Fulfil {
	case FulfilLimits, FulfilManual:
		a.ModuleURL = ""
	case FulfilModule:
		if !gatewayURLOK(a.ModuleURL) {
			return bad("module_url", "an https address of the module")
		}
		if (a.ModuleSecret == "" && !hadSecret) || (a.ModuleSecret != "" && len(a.ModuleSecret) < minModuleSecr) {
			return bad("module_secret", "a shared secret of at least 16 characters")
		}
	default:
		return bad("fulfil", "empty (limits only), manual or module")
	}
	return nil
}

// startFulfil records how a new or renewed add-on row is delivered and queues the module, in the purchase's transaction.
func (s *Service) startFulfil(ctx context.Context, tx *sql.Tx, rowID, action string) error {
	var fulfil string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(sa.fulfil, '') FROM account_addons aa LEFT JOIN store_addons sa ON sa.id = aa.addon_id WHERE aa.id = ?`, rowID).Scan(&fulfil); err != nil {
		return err
	}
	if action == "create" {
		state := ""
		if fulfil != FulfilLimits {
			state = "pending"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE account_addons SET fulfil = ?, fulfil_state = ? WHERE id = ?`, fulfil, state, rowID); err != nil {
			return err
		}
	}
	switch {
	case fulfil == FulfilModule:
		_, err := s.jobs.EnqueueTx(ctx, tx, JobFulfil, map[string]string{"row": rowID, "action": action},
			jobs.EnqueueOptions{LockKey: "fulfil:" + rowID, MaxAttempts: 3, CreatedBy: "system"})
		return err
	case fulfil == FulfilManual && action == "create":
		s.emit(ctx, "service.pending", map[string]any{"id": rowID})
	}
	return nil
}

// fulfilJob calls the module of an add-on row. A failed create is left for staff to retry; renew and terminate keep the last error.
func (s *Service) fulfilJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var in struct{ Row, Action string }
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return nil, jobs.Permanent(err)
	}
	var account, addonID, name, url, email, username string
	var sealed []byte
	err := s.db.R.QueryRowContext(ctx, `SELECT aa.account_id, aa.addon_id, aa.name, COALESCE(sa.module_url, ''), sa.module_secret, COALESCE(sb.email, ''), COALESCE(sb.username, '')
		FROM account_addons aa LEFT JOIN store_addons sa ON sa.id = aa.addon_id LEFT JOIN subscriptions sb ON sb.account_id = aa.account_id WHERE aa.id = ?`, in.Row).
		Scan(&account, &addonID, &name, &url, &sealed, &email, &username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // gone
	}
	if err != nil {
		return nil, err
	}
	var out struct {
		Detail string `json:"detail"`
	}
	if url == "" || len(sealed) == 0 {
		err = errors.New("the product has no module now")
	} else {
		var secret []byte
		if secret, err = s.box.Open(sealed, []byte(moduleAD)); err == nil {
			err = s.postSigned(ctx, s.hc, name, url, string(secret), map[string]any{
				"action": in.Action, "id": in.Row, "product": addonID, "name": name, "account_id": account, "username": username, "email": email,
			}, &out)
		}
	}
	if err != nil {
		r.Logf("%s %s: %v", in.Action, in.Row, err)
		q := `UPDATE account_addons SET fulfil_error = ? WHERE id = ?`
		if in.Action == "create" {
			q = `UPDATE account_addons SET fulfil_error = ?, fulfil_state = 'failed' WHERE id = ?`
		}
		_, _ = s.db.W.ExecContext(ctx, q, truncate(err.Error(), 300), in.Row)
		return nil, jobs.Permanent(err)
	}
	detail := truncate(strings.TrimSpace(out.Detail), maxDetail)
	_, err = s.db.W.ExecContext(ctx, `UPDATE account_addons SET fulfil_error = '', fulfil_state = CASE WHEN ? = 'create' THEN 'done' ELSE fulfil_state END,
		detail = CASE WHEN ? <> '' THEN ? ELSE detail END WHERE id = ?`, in.Action, detail, detail, in.Row)
	return "ok", err
}

// Delivery is an add-on waiting for a person or a failed module, for staff.
type Delivery struct {
	ID       string `json:"id"`
	Account  string `json:"account_id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Product  string `json:"product"`
	Fulfil   string `json:"fulfil"`
	State    string `json:"state"`
	Error    string `json:"error"`
}

// Deliveries lists the add-ons to deliver by hand and the failed module calls.
func (s *Service) Deliveries(ctx context.Context, p *auth.Principal) ([]Delivery, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT aa.id, aa.account_id, COALESCE(sb.username, ''), COALESCE(sb.email, ''), aa.name, aa.fulfil, aa.fulfil_state, aa.fulfil_error
		FROM account_addons aa LEFT JOIN subscriptions sb ON sb.account_id = aa.account_id WHERE aa.fulfil_state IN ('pending', 'failed') AND aa.state = 'active' ORDER BY aa.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.Account, &d.Username, &d.Email, &d.Product, &d.Fulfil, &d.State, &d.Error); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DeliverInput is staff delivering a product by hand (with what the customer is given), or retrying its module.
type DeliverInput struct {
	Detail string `json:"detail"`
}

// Deliver marks a manual product delivered, or calls a failed module again.
func (s *Service) Deliver(ctx context.Context, c auth.Client, p *auth.Principal, id string, in DeliverInput) error {
	if err := admin(p); err != nil {
		return err
	}
	detail := strings.TrimSpace(in.Detail)
	if len(detail) > maxDetail {
		return bad("detail", "at most 2000 characters")
	}
	var fulfil, state string
	if err := s.db.R.QueryRowContext(ctx, `SELECT fulfil, fulfil_state FROM account_addons WHERE id = ?`, id).Scan(&fulfil, &state); errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	} else if err != nil {
		return err
	}
	if state != "pending" && state != "failed" {
		return apperr.NewConflict("delivered", "this product is delivered already")
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if fulfil == FulfilModule {
			if _, err := tx.ExecContext(ctx, `UPDATE account_addons SET fulfil_state = 'pending', fulfil_error = '' WHERE id = ?`, id); err != nil {
				return err
			}
			if _, err := s.jobs.EnqueueTx(ctx, tx, JobFulfil, map[string]string{"row": id, "action": "create"}, jobs.EnqueueOptions{LockKey: "fulfil:" + id, MaxAttempts: 3, CreatedBy: p.Login.ID}); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE account_addons SET fulfil_state = 'done', detail = ?, fulfil_error = '' WHERE id = ?`, detail, id); err != nil {
			return err
		}
		e := event(c, p, "store.deliver", id, map[string]any{"fulfil": fulfil})
		e.TargetType = "addon"
		return s.audit.RecordTx(ctx, tx, e)
	})
}
