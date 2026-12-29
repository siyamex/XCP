package serversettings

import (
	"context"
	"errors"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// schedulesKey holds the run times the admin changed, by job kind (ADR-0232).
const schedulesKey = "server.schedules"

// UseScheduler connects the job scheduler and applies the saved run times to it; a saved spec
// that no longer applies (a job gone) is reported and skipped.
func (s *Service) UseScheduler(ctx context.Context, sched *jobs.Scheduler) error {
	s.sched = sched
	saved := map[string]string{}
	if err := s.db.GetSetting(ctx, schedulesKey, &saved); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var errs []error
	for kind, spec := range saved {
		errs = append(errs, sched.Set(kind, spec))
	}
	return errors.Join(errs...)
}

// Schedules lists the scheduled jobs and their run times (admins).
func (s *Service) Schedules(_ context.Context, p *auth.Principal) ([]jobs.Schedule, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if s.sched == nil {
		return []jobs.Schedule{}, nil
	}
	return s.sched.List(), nil
}

// SetSchedule changes when a job runs: a 5-field cron spec in UTC, "off", or "" for its default.
func (s *Service) SetSchedule(ctx context.Context, c auth.Client, p *auth.Principal, kind, spec string) ([]jobs.Schedule, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if s.sched == nil {
		return nil, apperr.NewConflict("no_scheduler", "this process runs no scheduler")
	}
	if len(spec) > 100 || jobs.CheckSpec(spec) != nil && spec != "" {
		return nil, badField("spec", `five fields in UTC, such as "30 2 * * *", or "off"`)
	}
	known := false
	for _, x := range s.sched.List() {
		known = known || x.Kind == kind
	}
	if !known {
		return nil, store.ErrNotFound
	}
	saved := map[string]string{}
	if err := s.db.GetSetting(ctx, schedulesKey, &saved); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if spec == "" {
		delete(saved, kind)
	} else {
		saved[kind] = spec
	}
	if err := s.db.SetSetting(ctx, schedulesKey, saved); err != nil {
		return nil, err
	}
	if err := s.sched.Set(kind, spec); err != nil {
		return nil, err
	}
	if err := s.audit.Record(ctx, event(c, p, "server.schedule", kind, map[string]any{"spec": spec})); err != nil {
		return nil, err
	}
	return s.sched.List(), nil
}
