package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

// Scheduler enqueues jobs on cron schedules (backups, AutoSSL renewals,
// bandwidth roll-ups, ...). Only one process (xcp-worker) runs it.
// Scheduled jobs are Unique, so a slow run is never stacked with another.
type Scheduler struct {
	q    *Queue
	log  *slog.Logger
	cron *cron.Cron

	mu      sync.Mutex
	entries map[string]*entry // by kind (ADR-0232)
}

type entry struct {
	def, spec string // spec "off": not run
	id        cron.EntryID
	payload   any
}

// Schedule is one scheduled job: its built-in run times and the ones in force.
type Schedule struct {
	Kind    string `json:"kind"`
	Default string `json:"default"`
	Spec    string `json:"spec"`
}

// ScheduleOff stops a scheduled job from running.
const ScheduleOff = "off"

// NewScheduler returns a scheduler using UTC times.
func NewScheduler(q *Queue, log *slog.Logger) *Scheduler {
	return &Scheduler{
		q:       q,
		log:     log,
		cron:    cron.New(cron.WithLocation(time.UTC)),
		entries: map[string]*entry{},
	}
}

// Every enqueues a job of kind with payload on the 5-field cron spec, its default run times.
func (s *Scheduler) Every(spec, kind string, payload any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := &entry{def: spec, spec: spec, payload: payload}
	if err := s.add(kind, e); err != nil {
		return err
	}
	s.entries[kind] = e
	return nil
}

// List returns the scheduled jobs by kind.
func (s *Scheduler) List() []Schedule {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Schedule, 0, len(s.entries))
	for k, e := range s.entries {
		out = append(out, Schedule{Kind: k, Default: e.def, Spec: e.spec})
	}
	slices.SortFunc(out, func(a, b Schedule) int { return strings.Compare(a.Kind, b.Kind) })
	return out
}

// CheckSpec reports whether spec is a 5-field cron spec, or "off".
func CheckSpec(spec string) error {
	if spec == ScheduleOff {
		return nil
	}
	_, err := cron.ParseStandard(spec)
	return err
}

// Set changes the run times of kind while the scheduler runs: "" is its default, "off" stops it.
func (s *Scheduler) Set(kind, spec string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[kind]
	if !ok {
		return fmt.Errorf("jobs: no scheduled job %q", kind)
	}
	if spec == "" {
		spec = e.def
	}
	if err := CheckSpec(spec); err != nil {
		return err
	}
	if e.id != 0 {
		s.cron.Remove(e.id)
		e.id = 0
	}
	e.spec = spec
	return s.add(kind, e)
}

func (s *Scheduler) add(kind string, e *entry) error {
	if e.spec == ScheduleOff {
		return nil
	}
	spec, payload := e.spec, e.payload
	id, err := s.cron.AddFunc(spec, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		id, err := s.q.Enqueue(ctx, kind, payload, EnqueueOptions{
			LockKey:   "schedule:" + kind,
			Unique:    true,
			CreatedBy: "scheduler",
		})
		switch {
		case errors.Is(err, ErrDuplicate):
			s.log.Info("scheduled job skipped: previous run still queued or running", "kind", kind)
		case err != nil:
			s.log.Error("enqueue scheduled job", "kind", kind, "err", err)
		default:
			s.log.Info("scheduled job enqueued", "kind", kind, "job", id)
		}
	})
	if err != nil {
		return fmt.Errorf("jobs: schedule %q for %s: %w", spec, kind, err)
	}
	e.id = id
	return nil
}

// Run starts the scheduler and blocks until ctx is canceled.
func (s *Scheduler) Run(ctx context.Context) {
	s.cron.Start()
	<-ctx.Done()
	<-s.cron.Stop().Done()
}
