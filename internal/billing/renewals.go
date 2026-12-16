package billing

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// JobRenewals suspends accounts whose subscription ran out, once a day.
const JobRenewals = "billing.renewals"

// graceDays is how long an account stays up after its paid time ended.
const graceDays = 3

func addCycle(t time.Time, cycle string) time.Time {
	if cycle == "yearly" {
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}

// Schedule adds the daily check.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every("23 4 * * *", JobRenewals, struct{}{})
}

// RenewInput names the subscription to pay for. The email must be the one of the order.
type RenewInput struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

// Renew opens a payment for the next period. It works for a suspended account too (its owner cannot sign in), so it is public and asks for the
// username and the order's email; a wrong pair gets the same answer as an unknown username.
func (s *Service) Renew(ctx context.Context, c auth.Client, in RenewInput) (OrderResult, error) {
	user, email := strings.ToLower(strings.TrimSpace(in.Username)), strings.ToLower(strings.TrimSpace(in.Email))
	var sub struct {
		AccountID, Name, Currency, Cycle string
		Amount                           int64
	}
	err := s.db.R.QueryRowContext(ctx, `SELECT account_id, package_name, currency, cycle, amount_minor FROM subscriptions WHERE username = ? AND email = ?`, user, email).
		Scan(&sub.AccountID, &sub.Name, &sub.Currency, &sub.Cycle, &sub.Amount)
	if errors.Is(err, sql.ErrNoRows) || user == "" {
		return OrderResult{}, apperr.NewConflict("no_subscription", "no subscription matches this username and email")
	}
	if err != nil {
		return OrderResult{}, err
	}
	key, _, site, err := s.secrets(ctx)
	if err != nil {
		return OrderResult{}, err
	}
	if sub.Amount > 0 && (key == "" || site == "") {
		return OrderResult{}, apperr.NewConflict("payments_off", "online payment is not set up yet")
	}
	var open int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = ? AND created_at > ?`, AwaitingPayment, store.FormatTime(s.now().Add(-time.Hour))).Scan(&open); err != nil {
		return OrderResult{}, err
	}
	if open >= maxOpenOrders {
		return OrderResult{}, apperr.NewConflict("busy", "too many orders are open right now; try again later")
	}
	id := ids.New()
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, account_id)
			VALUES (?, '', ?, ?, ?, '', ?, ?, ?, ?, ?, 'renewal', ?)`, id, sub.Name, email, user, sub.Amount, sub.Currency, AwaitingPayment, store.FormatTime(s.now()), sub.Cycle, sub.AccountID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, "store.renewal", id, map[string]any{"account_id": sub.AccountID, "amount_minor": sub.Amount}))
	})
	if err != nil {
		return OrderResult{}, err
	}
	if sub.Amount == 0 {
		if err := s.markPaid(ctx, c, system, id, "", "", 0, ""); err != nil {
			return OrderResult{}, err
		}
		return OrderResult{ID: id, Status: Paid}, nil
	}
	addr, err := s.openCheckout(ctx, key, site, id, email, sub.Name+" hosting, renewal", sub.Currency, sub.Amount)
	if err != nil {
		return OrderResult{}, err
	}
	return OrderResult{ID: id, Status: AwaitingPayment, CheckoutURL: addr}, nil
}

// renewed adds a period to the subscription and lets a suspended account back in, once: the order turns active in the same transaction.
func (s *Service) renewed(ctx context.Context, owner *auth.Principal, orderID, accountID string, r jobs.Reporter) error {
	var cycle, state, until string
	err := s.db.R.QueryRowContext(ctx, `SELECT cycle, state, paid_until FROM subscriptions WHERE account_id = ?`, accountID).Scan(&cycle, &state, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.Permanent(s.attentionErr(ctx, orderID, "the subscription is gone (the account was removed?)"))
	}
	if err != nil {
		return err
	}
	if state == "suspended" {
		if _, err := s.accts.Unsuspend(ctx, auth.Client{RequestID: "order-" + orderID}, owner, accountID); err != nil {
			var inv *validate.Error
			var conflict *apperr.Conflict
			if !errors.As(err, &inv) && !errors.As(err, &conflict) {
				return err // temporary
			}
			r.Logf("the account was not suspended: %v", err) // an admin already lifted it
		}
	}
	from := s.now()
	if t, err := store.ParseTime(until); err == nil && t.After(from) {
		from = t // paying early does not lose the days left
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET paid_until = ?, state = 'active' WHERE account_id = ?`, store.FormatTime(addCycle(from, cycle)), accountID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '' WHERE id = ?`, Active, orderID)
		return err
	})
}

// renewalsJob suspends the accounts that are past their paid time and the grace days.
func (s *Service) renewalsJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT account_id FROM subscriptions WHERE state = 'active' AND paid_until < ?`, store.FormatTime(s.now().AddDate(0, 0, -graceDays)))
	if err != nil {
		return nil, err
	}
	var due []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	done := 0
	for _, id := range due {
		_, err := s.accts.Suspend(ctx, auth.Client{RequestID: "renewals"}, owner, id, "Not renewed: pay the renewal at the store page to continue.")
		switch {
		case errors.Is(err, store.ErrNotFound):
			_, err = s.db.W.ExecContext(ctx, `DELETE FROM subscriptions WHERE account_id = ?`, id) // the account is gone
		case err != nil:
			var conflict *apperr.Conflict
			var inv *validate.Error
			if errors.As(err, &conflict) || errors.As(err, &inv) {
				r.Logf("account %s: %v", id, err) // suspended by an admin already, or busy: left as it is, so a payment never lifts an admin's suspension
				err = nil
			}
		default:
			_, err = s.db.W.ExecContext(ctx, `UPDATE subscriptions SET state = 'suspended' WHERE account_id = ?`, id)
			done++
		}
		if err != nil {
			return nil, err
		}
	}
	return map[string]int{"suspended": done}, nil
}
