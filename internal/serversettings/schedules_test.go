package serversettings

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

func TestSchedules(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db), agentrpc.NewFake(), nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	user := &auth.Principal{Login: &store.Login{ID: "u1", Role: store.RoleUser}, Session: &store.Session{}}
	c := auth.Client{}
	newSched := func() *jobs.Scheduler {
		sc := jobs.NewScheduler(jobs.NewQueue(db), slog.Default())
		if err := sc.Every("23 4 * * *", "billing.renewals", struct{}{}); err != nil {
			t.Fatal(err)
		}
		if err := sc.Every("*/10 * * * *", "billing.sweep", struct{}{}); err != nil {
			t.Fatal(err)
		}
		return sc
	}
	if err := s.UseScheduler(ctx, newSched()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Schedules(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("user: %v", err)
	}
	for _, bad := range []string{"every day", "61 * * * *", "* * *"} {
		if _, err := s.SetSchedule(ctx, c, admin, "billing.renewals", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := s.SetSchedule(ctx, c, admin, "no.such", "0 1 * * *"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := s.SetSchedule(ctx, c, admin, "billing.renewals", "30 2 * * 1"); err != nil {
		t.Fatal(err)
	}
	list, err := s.SetSchedule(ctx, c, admin, "billing.sweep", jobs.ScheduleOff)
	if err != nil || list[0].Spec != "30 2 * * 1" || list[0].Default != "23 4 * * *" || list[1].Spec != "off" {
		t.Fatalf("%+v %v", list, err)
	}
	// A restart keeps the admin's run times.
	if err := s.UseScheduler(ctx, newSched()); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.Schedules(ctx, admin); list[0].Spec != "30 2 * * 1" || list[1].Spec != "off" {
		t.Fatalf("after restart: %+v", list)
	}
	if list, _ = s.SetSchedule(ctx, c, admin, "billing.renewals", ""); list[0].Spec != "23 4 * * *" {
		t.Fatalf("reset: %+v", list)
	}
}
