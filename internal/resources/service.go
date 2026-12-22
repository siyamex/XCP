// Package resources is what each account uses of the server over time
// (ADM-SVC-06, USR-DASH-09, ADR-0073): CPU, memory, processes and disk I/O,
// and when its limits held it back. The agent reads the counters of every
// account's slice; the panel samples them every few minutes, stores what was
// used in between, and draws it.
package resources

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// JobSample takes a sample of every account's counters.
const JobSample = "resources.sample"

// Timing of the samples.
const (
	Every    = 5 * time.Minute
	Keep     = 14 * 24 * time.Hour
	weekStep = 30 * time.Minute // a week is shown in steps of this
	maxGap   = 4 * Every        // a longer time between samples is a gap, not an interval
)

// FeatureStats lets a customer see their own use.
const FeatureStats = "stats"

type counters struct{ cpu, throttled, memHits, oom, pidHits, read, write int64 }

// Service is the resource use of accounts.
type Service struct {
	db    *store.DB
	plans *plans.Service
	agent agentrpc.Client
	Now   func() time.Time

	mu     sync.Mutex
	last   map[string]counters // by user name, as of lastAt
	lastAt time.Time
}

// NewService returns the service.
func NewService(db *store.DB, pl *plans.Service, ag agentrpc.Client) *Service {
	return &Service{db: db, plans: pl, agent: ag, Now: time.Now, last: map[string]counters{}}
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobSample, 1, s.sampleJob) }

// Schedule samples every five minutes.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every("*/5 * * * *", JobSample, struct{}{})
}

func (s *Service) sampleJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	n, err := s.Sample(ctx)
	if err != nil {
		return nil, err
	}
	r.Logf("sampled %d accounts", n)
	return map[string]int{"accounts": n}, nil
}

// delta is what a counter gained since the sample before. A counter that
// fell was reset (its slice was made anew), so what it shows now is the gain.
func delta(now, before int64, have bool) int64 {
	switch {
	case now < 0:
		return 0
	case !have:
		return 0
	case now < before:
		return now
	}
	return now - before
}

// Sample reads every account's counters and stores what each used since the
// last sample. It returns how many accounts were stored.
func (s *Service) Sample(ctx context.Context) (int, error) {
	res, err := s.agent.ResourceSample(ctx, &agentv1.ResourceSampleRequest{})
	if err != nil {
		return 0, err
	}
	if !res.GetAvailable() {
		return 0, nil // a host with no cgroups to read
	}
	accounts, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return 0, err
	}
	byUser := map[string]string{}
	for _, a := range accounts {
		byUser[a.Username] = a.ID
	}
	now := s.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	seconds := int64(0)
	if !s.lastAt.IsZero() && now.Sub(s.lastAt) <= maxGap && now.After(s.lastAt) {
		seconds = int64(now.Sub(s.lastAt).Seconds())
	}
	next := map[string]counters{}
	var out []store.UsageSample
	for _, r := range res.GetAccounts() {
		id, ok := byUser[r.GetUsername()]
		if !ok {
			continue
		}
		cur := counters{r.GetCpuUsec(), r.GetThrottledUsec(), r.GetMemHits(), r.GetOomKills(), r.GetPidHits(), r.GetReadBytes(), r.GetWriteBytes()}
		next[r.GetUsername()] = cur
		// A slice that was not there at the last sample was made since: its counters
		// started at zero, so what they show is what it used.
		prev := s.last[r.GetUsername()]
		have := seconds > 0
		sm := store.UsageSample{
			AccountID: id, At: now.Unix(), Seconds: seconds,
			CPUMs:       delta(cur.cpu, prev.cpu, have) / 1000,
			ThrottledMs: delta(cur.throttled, prev.throttled, have) / 1000,
			MemBytes:    r.GetMemBytes(), Pids: r.GetPids(),
			MemHits: delta(cur.memHits, prev.memHits, have), OOMKills: delta(cur.oom, prev.oom, have), PidHits: delta(cur.pidHits, prev.pidHits, have),
			ReadBytes: -1, WriteBytes: -1,
		}
		if cur.read >= 0 {
			sm.ReadBytes = delta(cur.read, prev.read, have)
		}
		if cur.write >= 0 {
			sm.WriteBytes = delta(cur.write, prev.write, have)
		}
		out = append(out, sm)
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertUsageSamples(ctx, tx, out); err != nil {
			return err
		}
		_, err := store.PruneUsageSamples(ctx, tx, now.Add(-Keep).Unix())
		return err
	})
	if err != nil {
		return 0, err
	}
	s.last, s.lastAt = next, now
	return len(out), nil
}

// Point is one step of a chart.
type Point struct {
	At               int64   `json:"at"`
	CPUPercent       float64 `json:"cpu_percent"` // 100 is one core all the time; -1: no interval
	ThrottledPercent float64 `json:"throttled_percent"`
	MemBytes         int64   `json:"mem_bytes"` // the most in the step; -1 not measured
	Pids             int64   `json:"pids"`
	ReadBPS          float64 `json:"read_bps"` // -1 not measured
	WriteBPS         float64 `json:"write_bps"`
	Hits             int64   `json:"hits"`      // memory and process limits reached, and processes killed for memory
	OOMKills         int64   `json:"oom_kills"` // of those, processes killed
}

// Limits are the package's limits on the account, for the charts to draw.
type Limits struct {
	CPUPercent *int64 `json:"cpu_percent"`
	MemoryMB   *int64 `json:"memory_mb"`
	Processes  *int64 `json:"processes"`
	IOMBps     *int64 `json:"io_mbps"`
}

// Series is an account's use over a range.
type Series struct {
	Range           string  `json:"range"`
	From            int64   `json:"from"`
	To              int64   `json:"to"`
	IntervalSeconds int     `json:"interval_seconds"`
	Limits          Limits  `json:"limits"`
	Measured        Measure `json:"measured"`
	Points          []Point `json:"points"`
	Totals          Totals  `json:"totals"`
}

// Measure says which counters this server keeps.
type Measure struct {
	CPU      bool `json:"cpu"`
	Memory   bool `json:"memory"`
	Pids     bool `json:"pids"`
	IO       bool `json:"io"`
	Throttle bool `json:"throttle"`
}

// Totals sum a series up.
type Totals struct {
	CPUSeconds   float64 `json:"cpu_seconds"`
	MemPeakBytes int64   `json:"mem_peak_bytes"`
	PidsPeak     int64   `json:"pids_peak"`
	ReadBytes    int64   `json:"read_bytes"`
	WriteBytes   int64   `json:"write_bytes"`
	Hits         int64   `json:"hits"`
}

var ranges = map[string]time.Duration{"hour": time.Hour, "day": 24 * time.Hour, "week": 7 * 24 * time.Hour}

func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		return a, nil
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(features, FeatureStats) {
			return nil, apperr.ErrForbidden
		}
		return a, nil
	}
	return nil, apperr.ErrForbidden
}

// Account returns an account's use over the last hour, day or week.
func (s *Service) Account(ctx context.Context, p *auth.Principal, accountID, rng string) (Series, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Series{}, err
	}
	d, ok := ranges[rng]
	if !ok {
		return Series{}, &validate.Error{Field: "range", Code: validate.CodeFormat, Message: "hour, day or week"}
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return Series{}, err
	}
	now := s.Now()
	samples, err := store.UsageSamples(ctx, s.db.R, a.ID, now.Add(-d).Unix())
	if err != nil {
		return Series{}, err
	}
	step := time.Duration(0)
	if rng == "week" {
		step = weekStep
	}
	sr := Series{
		Range: rng, From: now.Add(-d).Unix(), To: now.Unix(), IntervalSeconds: int(Every.Seconds()),
		Limits: Limits{CPUPercent: lim.CPUPercent, MemoryMB: lim.MemoryMB, Processes: lim.Processes, IOMBps: lim.IOMBps},
		Points: []Point{},
	}
	if step > 0 {
		sr.IntervalSeconds = int(step.Seconds())
	}
	sr.Points, sr.Measured, sr.Totals = points(samples, step)
	return sr, nil
}

// points turns samples into chart points, merging those that fall in one step
// (step 0: one point per sample).
func points(samples []store.UsageSample, step time.Duration) ([]Point, Measure, Totals) {
	out := []Point{}
	var m Measure
	var tot Totals
	flush := func(g []store.UsageSample) {
		if len(g) == 0 {
			return
		}
		var secs, cpuMs, thrMs, rd, wr int64
		p := Point{At: g[len(g)-1].At, MemBytes: -1, Pids: -1, ReadBPS: -1, WriteBPS: -1}
		var rdKnown, wrKnown bool
		for _, s := range g {
			secs += s.Seconds
			cpuMs += s.CPUMs
			thrMs += s.ThrottledMs
			p.Hits += s.MemHits + s.OOMKills + s.PidHits
			p.OOMKills += s.OOMKills
			p.MemBytes = max(p.MemBytes, s.MemBytes)
			p.Pids = max(p.Pids, s.Pids)
			if s.ReadBytes >= 0 {
				rd, rdKnown = rd+s.ReadBytes, true
			}
			if s.WriteBytes >= 0 {
				wr, wrKnown = wr+s.WriteBytes, true
			}
		}
		p.CPUPercent, p.ThrottledPercent = -1, -1
		if secs > 0 {
			p.CPUPercent = float64(cpuMs) / 10 / float64(secs)
			p.ThrottledPercent = float64(thrMs) / 10 / float64(secs)
			if rdKnown {
				p.ReadBPS = float64(rd) / float64(secs)
			}
			if wrKnown {
				p.WriteBPS = float64(wr) / float64(secs)
			}
		}
		out = append(out, p)
		tot.CPUSeconds += float64(cpuMs) / 1000
		tot.Hits += p.Hits
		tot.MemPeakBytes = max(tot.MemPeakBytes, p.MemBytes)
		tot.PidsPeak = max(tot.PidsPeak, p.Pids)
		tot.ReadBytes += rd
		tot.WriteBytes += wr
		m.CPU = m.CPU || secs > 0
		m.Memory = m.Memory || p.MemBytes >= 0
		m.Pids = m.Pids || p.Pids >= 0
		m.IO = m.IO || rdKnown || wrKnown
		m.Throttle = m.Throttle || thrMs > 0
	}
	var group []store.UsageSample
	var bucket int64 = -1
	for _, s := range samples {
		if step > 0 {
			b := s.At / int64(step.Seconds())
			if b != bucket {
				flush(group)
				group, bucket = nil, b
			}
		} else {
			flush(group)
			group = nil
		}
		group = append(group, s)
	}
	flush(group)
	return out, m, tot
}

// Row is one account in the admin's overview.
type Row struct {
	AccountID        string  `json:"account_id"`
	Username         string  `json:"username"`
	CPUPercent       float64 `json:"cpu_percent"` // averaged over the period; 100 is one core all the time
	ThrottledPercent float64 `json:"throttled_percent"`
	MemPeakBytes     int64   `json:"mem_peak_bytes"`
	PidsPeak         int64   `json:"pids_peak"`
	Hits             int64   `json:"hits"`
	ReadBytes        int64   `json:"read_bytes"`
	WriteBytes       int64   `json:"write_bytes"`
	CPUPercentLimit  *int64  `json:"cpu_percent_limit"`
	MemoryMBLimit    *int64  `json:"memory_mb_limit"`
}

// Overview is every account's use over a period, the busiest first.
type Overview struct {
	Minutes   int   `json:"minutes"`
	Available bool  `json:"available"` // samples have been taken
	Cores     int   `json:"cores"`     // not known to the panel: 0
	Rows      []Row `json:"rows"`
	SampledAt int64 `json:"sampled_at"`
}

// Server returns what every account used over the last period (admins).
func (s *Service) Server(ctx context.Context, p *auth.Principal, minutes int) (Overview, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return Overview{}, apperr.ErrForbidden
	}
	if minutes == 0 {
		minutes = 60
	}
	if minutes < 5 || minutes > 7*24*60 {
		return Overview{}, &validate.Error{Field: "minutes", Code: validate.CodeOutOfRange, Message: "5 to 10080"}
	}
	now := s.Now()
	totals, err := store.UsageTotals(ctx, s.db.R, now.Add(-time.Duration(minutes)*time.Minute).Unix())
	if err != nil {
		return Overview{}, err
	}
	ov := Overview{Minutes: minutes, Available: len(totals) > 0, Rows: []Row{}}
	s.mu.Lock()
	if !s.lastAt.IsZero() {
		ov.SampledAt = s.lastAt.Unix()
	}
	s.mu.Unlock()
	for _, t := range totals {
		r := Row{AccountID: t.AccountID, Username: t.Username, MemPeakBytes: t.MemPeak, PidsPeak: t.PidsPeak, Hits: t.Hits, ReadBytes: t.ReadBytes, WriteBytes: t.WriteBytes}
		if t.Seconds > 0 {
			r.CPUPercent = float64(t.CPUMs) / 10 / float64(t.Seconds)
			r.ThrottledPercent = float64(t.ThrottledMs) / 10 / float64(t.Seconds)
		}
		if a, err := s.db.AccountByID(ctx, t.AccountID); err == nil {
			if lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID); err == nil {
				r.CPUPercentLimit, r.MemoryMBLimit = lim.CPUPercent, lim.MemoryMB
			}
		}
		ov.Rows = append(ov.Rows, r)
	}
	sort.SliceStable(ov.Rows, func(i, j int) bool {
		if ov.Rows[i].CPUPercent != ov.Rows[j].CPUPercent {
			return ov.Rows[i].CPUPercent > ov.Rows[j].CPUPercent
		}
		return ov.Rows[i].Username < ov.Rows[j].Username
	})
	return ov, nil
}

// SampleNow takes a sample now (admins), for a look at the figures at once.
func (s *Service) SampleNow(ctx context.Context, p *auth.Principal) (int, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return 0, apperr.ErrForbidden
	}
	n, err := s.Sample(ctx)
	if err == nil {
		_, _ = s.RecordDisk(ctx) // the day's disk figure as well, if the agent has measured it
	}
	return n, err
}
