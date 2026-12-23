package cronjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// ForApp adds the cron job an installed app needs (ADR-0187). It is the account's like any other: it needs the cron feature and counts
// against the package's cron jobs; when there is none left it adds nothing and says why. actorID is the login that started the install.
func (s *Service) ForApp(ctx context.Context, actorID, accountID, schedule, command string) (string, error) {
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return "", err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return "", apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	lim, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return "", err
	}
	if !slices.Contains(features, FeatureCron) {
		return "", apperr.NewConflict("feature_off", "the package has no cron jobs")
	}
	j := &store.CronJob{ID: ids.New(), AccountID: a.ID}
	if err := check(Input{Schedule: schedule, Command: command}, j); err != nil {
		return "", err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		n, err := store.CountCronJobs(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if lim.CronJobs != nil && int64(n) >= *lim.CronJobs {
			return apperr.NewConflict("limit_reached", "the package allows no more cron jobs")
		}
		if err := store.InsertCronJob(ctx, tx, j); err != nil {
			return err
		}
		if _, err := s.EnqueueApply(ctx, tx, actorID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, appEvent(actorID, "cron.create", a.ID, j.ID, map[string]any{"schedule": j.Schedule, "command": j.Command}))
	})
	if err != nil {
		return "", err
	}
	return j.ID, nil
}

// RemoveForApp deletes the cron job of an app that is being removed; one the customer deleted already is no error.
func (s *Service) RemoveForApp(ctx context.Context, actorID, id string) error {
	j, err := s.db.CronJobByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteCronJob(ctx, tx, j.ID); err != nil {
			return err
		}
		if _, err := s.EnqueueApply(ctx, tx, actorID, j.AccountID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, appEvent(actorID, "cron.delete", j.AccountID, j.ID, map[string]any{"command": j.Command}))
	})
}

func appEvent(actorID, action, accountID, id string, details map[string]any) audit.Event {
	details["by"] = "app installer"
	return audit.Event{Action: action, Result: audit.ResultOK, TargetType: "cron_job", TargetID: id, AccountID: accountID, ActorID: actorID, Details: details}
}
