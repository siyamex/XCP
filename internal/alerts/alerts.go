// Package alerts tells the admin when something on the server is wrong
// (ADM-NOT-01, ADM-NOT-02, ADR-0044). A job looks every five minutes;
// what it finds in two looks in a row opens an alert, and what is gone
// resolves it. Contacts are told of both by email, a webhook, Slack,
// Discord or Telegram.
package alerts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Alert kinds (ADM-NOT-02).
const (
	KindService   = "service_down"
	KindDisk      = "disk_full"
	KindLoad      = "high_load"
	KindMailQueue = "mail_queue"
	KindSSL       = "ssl_expiry"
	KindBackup    = "backup_failure"
	KindBans      = "brute_force"
	KindQuota     = "quota"
	KindBandwidth = "bandwidth"
	KindUpdate    = "update_available"
	KindStore     = "store"      // orders that need a person, disputed payments, domains to register (ADR-0145)
	KindJobs      = "job_failed" // background jobs that failed for good in the last day (ADR-0214)
)

// Kinds are all alert kinds, in the order the panel shows them.
var Kinds = []string{KindService, KindDisk, KindLoad, KindMailQueue, KindSSL, KindBackup, KindBans, KindQuota, KindBandwidth, KindUpdate, KindStore, KindJobs}

// Severities.
const (
	Warning  = "warning"
	Critical = "critical"
)

// Jobs.
const (
	JobCheck      = "alerts.check"
	JobNotify     = "alerts.notify"
	CheckSchedule = "*/5 * * * *"
	// Keep is how long resolved alerts are kept.
	Keep = 30 * 24 * time.Hour
)

const settingsKey = "alerts"

// Settings are the thresholds and the kinds switched off.
type Settings struct {
	DiskPercent int      `json:"disk_percent"`  // a file system this full (space or inodes): warning; 98 %: critical
	LoadPerCore float64  `json:"load_per_core"` // 5-minute load per CPU core
	MailQueue   int      `json:"mail_queue"`    // messages waiting
	SSLDays     int      `json:"ssl_days"`      // an automatic certificate this close to expiry has not been renewed
	BansPerHour int      `json:"bans_per_hour"` // addresses banned automatically in the last hour
	Off         []string `json:"off"`           // kinds not checked
	// AutoRestart restarts services found stopped (ADM-SVC-02), at most
	// MaxRestartsPerHour times an hour each, except those in NoRestart.
	AutoRestart bool     `json:"auto_restart"`
	NoRestart   []string `json:"no_restart"`
}

// MaxRestartsPerHour bounds the automatic restarts of one service.
const MaxRestartsPerHour = 3

// DefaultSettings are the thresholds of a new server.
func DefaultSettings() Settings {
	return Settings{DiskPercent: 90, LoadPerCore: 2, MailQueue: 200, SSLDays: 14, BansPerHour: 20, Off: []string{}, AutoRestart: true, NoRestart: []string{}}
}

// Finding is one thing a check found wrong.
type Finding struct {
	Kind, Key, Severity, Subject, Detail string
}

// Info is what messages say about the server.
type Info struct {
	Hostname func(ctx context.Context) string
	PanelURL func(ctx context.Context) string // like https://panel.example.com:2443
	From     func(ctx context.Context) string // sender of alert emails
}

// Mailer sends one email.
type Mailer interface {
	Send(ctx context.Context, from, to, subject, body string) error
}

// Service checks the server and tells the contacts.
type Service struct {
	db     *store.DB
	audit  *audit.Recorder
	jobs   *jobs.Queue
	agent  agentrpc.Client
	plans  *plans.Service
	box    *secretbox.Box
	mailer Mailer
	info   Info
	log    *slog.Logger
	// Updates tells whether a newer XCP release is out (nil: not checked).
	Updates func(ctx context.Context) (latest string, available bool, err error)
	// Store counts what the store needs a person for (nil: no store).
	Store func(ctx context.Context) (attention, disputes, domains, unsuspended int, err error)
	// HTTP sends webhooks; TelegramAPI is Telegram's Bot API base.
	HTTP        *http.Client
	TelegramAPI string
	Now         func() time.Time

	mu        sync.Mutex
	seen      map[string]int // kind/key: in how many looks in a row it was found
	checkedAt time.Time
}

// NewService returns the alerts service.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, ag agentrpc.Client, pl *plans.Service, box *secretbox.Box, m Mailer, info Info, log *slog.Logger) *Service {
	return &Service{
		db: db, audit: rec, jobs: q, agent: ag, plans: pl, box: box, mailer: m, info: info, log: log,
		HTTP: &http.Client{Timeout: 15 * time.Second}, TelegramAPI: "https://api.telegram.org", Now: time.Now,
		seen: map[string]int{},
	}
}

// RegisterJobs registers the check and the notifications.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobCheck, 1, s.checkJob)
	w.Register(JobNotify, 4, s.notifyJob)
}

// Schedule adds the look every five minutes.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every(CheckSchedule, JobCheck, struct{}{})
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, targetType, targetID string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: targetType, TargetID: targetID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func badField(field, code, msg string) error {
	return &validate.Error{Field: field, Code: code, Message: msg}
}

// Settings returns the thresholds.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	set := DefaultSettings()
	err := s.db.GetSetting(ctx, settingsKey, &set)
	if errors.Is(err, store.ErrNotFound) {
		return DefaultSettings(), nil
	}
	if set.Off == nil {
		set.Off = []string{}
	}
	if set.NoRestart == nil {
		set.NoRestart = []string{}
	}
	return set, err
}

// GetSettings returns the thresholds to an admin.
func (s *Service) GetSettings(ctx context.Context, p *auth.Principal) (Settings, error) {
	if err := admin(p); err != nil {
		return Settings{}, err
	}
	return s.Settings(ctx)
}

// SaveSettings checks and stores the thresholds.
func (s *Service) SaveSettings(ctx context.Context, c auth.Client, p *auth.Principal, in Settings) (Settings, error) {
	if err := admin(p); err != nil {
		return Settings{}, err
	}
	switch {
	case in.DiskPercent < 50 || in.DiskPercent > 97:
		return Settings{}, badField("disk_percent", validate.CodeOutOfRange, "50 to 97")
	case in.LoadPerCore < 0.5 || in.LoadPerCore > 20:
		return Settings{}, badField("load_per_core", validate.CodeOutOfRange, "0.5 to 20")
	case in.MailQueue < 10 || in.MailQueue > 500:
		return Settings{}, badField("mail_queue", validate.CodeOutOfRange, "10 to 500")
	case in.SSLDays < 1 || in.SSLDays > 29:
		return Settings{}, badField("ssl_days", validate.CodeOutOfRange, "1 to 29 (certificates are renewed 30 days before they expire)")
	case in.BansPerHour < 1 || in.BansPerHour > 1000:
		return Settings{}, badField("bans_per_hour", validate.CodeOutOfRange, "1 to 1000")
	}
	off := []string{}
	for _, k := range in.Off {
		if !slices.Contains(Kinds, k) {
			return Settings{}, badField("off", validate.CodeFormat, "unknown alert kind "+k)
		}
		if !slices.Contains(off, k) {
			off = append(off, k)
		}
	}
	in.Off = off
	noRestart := []string{}
	for _, id := range in.NoRestart {
		if !slices.Contains(Services, id) {
			return Settings{}, badField("no_restart", validate.CodeFormat, "unknown service "+id)
		}
		if !slices.Contains(noRestart, id) {
			noRestart = append(noRestart, id)
		}
	}
	in.NoRestart = noRestart
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, settingsKey, in); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "alerts.settings", "setting", settingsKey, map[string]any{
			"disk_percent": in.DiskPercent, "load_per_core": in.LoadPerCore, "mail_queue": in.MailQueue,
			"ssl_days": in.SSLDays, "bans_per_hour": in.BansPerHour, "off": in.Off,
			"auto_restart": in.AutoRestart, "no_restart": in.NoRestart,
		}))
	})
	return in, err
}

// View is an alert as the panel shows it.
type View struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Key        string     `json:"key"`
	Severity   string     `json:"severity"`
	Subject    string     `json:"subject"`
	Detail     string     `json:"detail"`
	OpenedAt   time.Time  `json:"opened_at"`
	LastSeen   time.Time  `json:"last_seen"`
	ResolvedAt *time.Time `json:"resolved_at"`
}

func view(a store.Alert) View {
	return View{ID: a.ID, Kind: a.Kind, Key: a.Key, Severity: a.Severity, Subject: a.Subject, Detail: a.Detail, OpenedAt: a.OpenedAt, LastSeen: a.LastSeen, ResolvedAt: a.ResolvedAt}
}

// Overview is the open alerts and those resolved in the last week.
type Overview struct {
	Open      []View     `json:"open"`
	Resolved  []View     `json:"resolved"`
	CheckedAt *time.Time `json:"checked_at"` // the last look since xcp-api started
}

// List returns the alerts.
func (s *Service) List(ctx context.Context, p *auth.Principal) (Overview, error) {
	if err := admin(p); err != nil {
		return Overview{}, err
	}
	open, err := store.OpenAlerts(ctx, s.db.R)
	if err != nil {
		return Overview{}, err
	}
	done, err := store.ResolvedAlerts(ctx, s.db.R, s.Now().Add(-7*24*time.Hour), 100)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Open: make([]View, 0, len(open)), Resolved: make([]View, 0, len(done))}
	for _, a := range open {
		o.Open = append(o.Open, view(a))
	}
	for _, a := range done {
		o.Resolved = append(o.Resolved, view(a))
	}
	s.mu.Lock()
	if !s.checkedAt.IsZero() {
		t := s.checkedAt
		o.CheckedAt = &t
	}
	s.mu.Unlock()
	return o, nil
}

// CheckNow queues a look at once.
func (s *Service) CheckNow(ctx context.Context, p *auth.Principal) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	id, err := s.jobs.Enqueue(ctx, JobCheck, struct{}{}, jobs.EnqueueOptions{LockKey: "alerts", Unique: true, CreatedBy: p.Login.ID})
	if errors.Is(err, jobs.ErrDuplicate) {
		return "", apperr.NewConflict("running", "a check is running already")
	}
	return id, err
}

// errPartial is a check that found something but could not look at all of
// its kind (the agent does not answer): its other open alerts stay open.
var errPartial = errors.New("partial check")

// Result is what one look did.
type Result struct {
	Found    int      `json:"found"`
	Opened   []string `json:"opened"`
	Resolved []string `json:"resolved"`
	Failed   []string `json:"failed"` // checks that could not run
}

func (s *Service) checkJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	res, err := s.Check(ctx)
	for _, f := range res.Failed {
		r.Logf("could not check: %s", f)
	}
	return res, err
}

// Check looks at the server once: findings seen in two looks in a row
// open an alert (contacts are told), open alerts not found any more are
// resolved (told too). A check that fails leaves its alerts as they are.
func (s *Service) Check(ctx context.Context) (Result, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return Result{}, err
	}
	var found []Finding
	checked := map[string]bool{}
	res := Result{Opened: []string{}, Resolved: []string{}, Failed: []string{}}
	c := &cycle{s: s}
	for _, ch := range s.checks() {
		if slices.Contains(set.Off, ch.kind) {
			checked[ch.kind] = true // switched off: its alerts resolve
			continue
		}
		fs, err := ch.run(ctx, c, set)
		found = append(found, fs...)
		switch {
		case err == nil:
			checked[ch.kind] = true
		case errors.Is(err, errPartial):
		default:
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", ch.kind, err))
		}
	}
	res.Found = len(found)
	now := s.Now().UTC()

	s.mu.Lock()
	seen := map[string]int{}
	for _, f := range found {
		k := f.Kind + "/" + f.Key
		seen[k] = s.seen[k] + 1
	}
	s.seen, s.checkedAt = seen, now
	s.mu.Unlock()

	open, err := store.OpenAlerts(ctx, s.db.R)
	if err != nil {
		return res, err
	}
	byKey := map[string]store.Alert{}
	for _, a := range open {
		byKey[a.Kind+"/"+a.Key] = a
	}
	type note struct{ id, event string }
	var notes []note
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, f := range found {
			k := f.Kind + "/" + f.Key
			if a, ok := byKey[k]; ok {
				worse := a.Severity == Warning && f.Severity == Critical
				a.Severity, a.Subject, a.Detail, a.LastSeen = f.Severity, f.Subject, f.Detail, now
				if err := store.SeeAlert(ctx, tx, &a); err != nil {
					return err
				}
				if worse {
					notes = append(notes, note{a.ID, EventWorse})
				}
				continue
			}
			if seen[k] < 2 && !strings.HasSuffix(f.Key, RestartedSuffix) {
				continue
			}
			a := store.Alert{ID: ids.New(), Kind: f.Kind, Key: f.Key, Severity: f.Severity, Subject: f.Subject, Detail: f.Detail, OpenedAt: now, LastSeen: now}
			if err := store.InsertAlert(ctx, tx, &a); err != nil {
				return err
			}
			res.Opened = append(res.Opened, a.Subject)
			notes = append(notes, note{a.ID, EventOpened})
		}
		for k, a := range byKey {
			if !checked[a.Kind] || seen[k] > 0 {
				continue
			}
			if err := store.ResolveAlert(ctx, tx, a.ID, now); err != nil {
				return err
			}
			res.Resolved = append(res.Resolved, a.Subject)
			notes = append(notes, note{a.ID, EventResolved})
		}
		if _, err := store.PurgeAlerts(ctx, tx, now.Add(-Keep)); err != nil {
			return err
		}
		for _, n := range notes {
			if err := s.enqueueNotes(ctx, tx, n.id, n.event); err != nil {
				return err
			}
		}
		return nil
	})
	return res, err
}
