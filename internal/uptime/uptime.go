// Package uptime watches a page of a customer's domain (USR-STAT-06,
// ADR-0103). A job fetches it every minute from the server itself, keeps
// the last week of looks, and tells the account's email when the page has
// not answered twice in a row and again when it does.
package uptime

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/hostinfo"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Feature of the feature list that switches the checks on.
const Feature = "uptime"

// Limits and timings.
const (
	JobRun      = "uptime.run"
	RunSchedule = "* * * * *"
	// MaxChecks is how many pages one account may watch.
	MaxChecks = 5
	// FailsToDown is how many looks in a row must fail before the alert.
	FailsToDown = 2
	// Keep is how long the looks are kept.
	Keep = 7 * 24 * time.Hour
	// Timeout is how long one look waits for the whole answer.
	Timeout     = 10 * time.Second
	maxRedirect = 3
	parallel    = 8
)

// Result is what one look found.
type Result struct {
	OK     bool
	Status int
	MS     int
	Err    string
}

// Prober looks at a page.
type Prober func(ctx context.Context, url string) Result

// Notifier sends a customer notice.
type Notifier interface {
	Notify(ctx context.Context, a *store.Account, kind string, extra map[string]string)
}

// Service manages the checks and runs them.
type Service struct {
	db     *store.DB
	audit  *audit.Recorder
	plans  *plans.Service
	notify Notifier
	probe  Prober
	log    *slog.Logger
	now    func() time.Time
}

// NewService returns the service; notify may be nil.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, n Notifier, log *slog.Logger) *Service {
	return &Service{db: db, audit: rec, plans: pl, notify: n, probe: HTTPProber(), log: log, now: time.Now}
}

// SetProber replaces how pages are fetched (tests).
func (s *Service) SetProber(p Prober) { s.probe = p }

// SetClock replaces the clock (tests).
func (s *Service) SetClock(f func() time.Time) { s.now = f }

// Check is a watched page as the API shows it.
type Check struct {
	ID         string     `json:"id"`
	DomainID   string     `json:"domain_id"`
	Domain     string     `json:"domain"`
	Path       string     `json:"path"`
	Enabled    bool       `json:"enabled"`
	State      string     `json:"state"` // unknown, up, down
	DownSince  *time.Time `json:"down_since,omitempty"`
	LastAt     *time.Time `json:"last_at,omitempty"`
	LastStatus int        `json:"last_status"`
	LastMS     int        `json:"last_ms"`
	LastError  string     `json:"last_error"`
	Uptime24h  *float64   `json:"uptime_24h"` // percent; null before the first look
	Uptime7d   *float64   `json:"uptime_7d"`
	AvgMS24h   int        `json:"avg_ms_24h"`
}

// Sample is one look in the graph.
type Sample struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	Status int       `json:"status"`
	MS     int       `json:"ms"`
}

// Input creates or changes a check.
type Input struct {
	DomainID string `json:"domain_id"`
	Path     string `json:"path"`
	Enabled  *bool  `json:"enabled"`
}

func event(c auth.Client, p *auth.Principal, action, accountID, targetID string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "uptime_check", TargetID: targetID, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// access loads an account the caller may look at: an admin the admin-owned
// accounts, a customer its own when its feature list has the feature.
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
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		_, features, err := s.plans.Entitlements(ctx, a.PackageID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(features, Feature) {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	return a, nil
}

func (s *Service) own(ctx context.Context, a *store.Account, id string) (*store.UptimeCheck, error) {
	c, err := s.db.UptimeCheckByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.AccountID != a.ID {
		return nil, store.ErrNotFound
	}
	return c, nil
}

// cleanPath checks the page's path: it starts with a slash, has no spaces
// or control characters and no fragment.
func cleanPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/", nil
	}
	if len(p) > 200 || p[0] != '/' || strings.HasPrefix(p, "//") || strings.ContainsAny(p, " #\\") {
		return "", &validate.Error{Field: "path", Code: validate.CodeFormat, Message: "a path that starts with / and has no spaces, like /health"}
	}
	for _, r := range p {
		if r < 0x21 || r == 0x7f {
			return "", &validate.Error{Field: "path", Code: validate.CodeFormat, Message: "a path without control characters"}
		}
	}
	return p, nil
}

// pageURL is the address that is fetched: https when the domain has a
// certificate, else http.
func pageURL(d *store.UptimeCheck, https bool) string {
	scheme := "http"
	if https {
		scheme = "https"
	}
	return scheme + "://" + d.DomainName + d.Path
}

func (s *Service) view(ctx context.Context, c store.UptimeCheck) (Check, error) {
	out := Check{
		ID: c.ID, DomainID: c.DomainID, Domain: c.DomainName, Path: c.Path, Enabled: c.Enabled, State: c.State,
		DownSince: c.DownSince, LastAt: c.LastAt, LastStatus: c.LastStatus, LastMS: c.LastMS, LastError: c.LastError,
	}
	now := s.now()
	for _, w := range []struct {
		d   time.Duration
		pct **float64
	}{{24 * time.Hour, &out.Uptime24h}, {Keep, &out.Uptime7d}} {
		ss, err := s.db.UptimeSamples(ctx, c.ID, now.Add(-w.d))
		if err != nil {
			return out, err
		}
		if len(ss) == 0 {
			continue
		}
		ok, ms := 0, 0
		for _, x := range ss {
			if x.OK {
				ok++
				ms += x.MS
			}
		}
		v := float64(ok) * 100 / float64(len(ss))
		*w.pct = &v
		if w.d == 24*time.Hour && ok > 0 {
			out.AvgMS24h = ms / ok
		}
	}
	return out, nil
}

// List returns an account's checks.
func (s *Service) List(ctx context.Context, p *auth.Principal, accountID string) ([]Check, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	cs, err := s.db.AccountUptimeChecks(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Check, 0, len(cs))
	for _, c := range cs {
		v, err := s.view(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Create starts watching a page of one of the account's domains.
func (s *Service) Create(ctx context.Context, cl auth.Client, p *auth.Principal, accountID string, in Input) (*Check, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	path, err := cleanPath(in.Path)
	if err != nil {
		return nil, err
	}
	d, err := s.db.DomainByID(ctx, in.DomainID)
	if err != nil || d.AccountID != a.ID {
		return nil, &validate.Error{Field: "domain_id", Code: validate.CodeOutOfRange, Message: "one of this account's domains"}
	}
	if strings.HasPrefix(d.Name, "*.") {
		return nil, &validate.Error{Field: "domain_id", Code: validate.CodeFormat, Message: "a domain with a name of its own, not a wildcard"}
	}
	c := &store.UptimeCheck{ID: ids.New(), AccountID: a.ID, DomainID: d.ID, Path: path, Enabled: in.Enabled == nil || *in.Enabled}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		n, err := store.CountUptimeChecks(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if n >= MaxChecks {
			return apperr.NewConflict("limit_reached", fmt.Sprintf("an account may watch %d pages", MaxChecks))
		}
		if err := store.InsertUptimeCheck(ctx, tx, c); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apperr.NewConflict("exists", d.Name+" is watched already")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "uptime.create", a.ID, c.ID, map[string]any{"domain": d.Name, "path": path}))
	})
	if err != nil {
		return nil, err
	}
	return s.get(ctx, c.ID)
}

func (s *Service) get(ctx context.Context, id string) (*Check, error) {
	c, err := s.db.UptimeCheckByID(ctx, id)
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, *c)
	return &v, err
}

// Update changes the path and the switch of a check.
func (s *Service) Update(ctx context.Context, cl auth.Client, p *auth.Principal, accountID, id string, in Input) (*Check, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	c, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	path := c.Path
	if in.Path != "" {
		if path, err = cleanPath(in.Path); err != nil {
			return nil, err
		}
	}
	enabled := c.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateUptimeCheck(ctx, tx, c.ID, path, enabled); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "uptime.update", a.ID, c.ID, map[string]any{"domain": c.DomainName, "path": path, "enabled": enabled}))
	})
	if err != nil {
		return nil, err
	}
	return s.get(ctx, c.ID)
}

// Delete stops watching.
func (s *Service) Delete(ctx context.Context, cl auth.Client, p *auth.Principal, accountID, id string) error {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return err
	}
	c, err := s.own(ctx, a, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteUptimeCheck(ctx, tx, c.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(cl, p, "uptime.delete", a.ID, c.ID, map[string]any{"domain": c.DomainName}))
	})
}

// Samples returns the looks of the last hours (at most a week), oldest first.
func (s *Service) Samples(ctx context.Context, p *auth.Principal, accountID, id string, hours int) ([]Sample, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	c, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if hours < 1 || hours > int(Keep/time.Hour) {
		hours = 24
	}
	ss, err := s.db.UptimeSamples(ctx, c.ID, s.now().Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		return nil, err
	}
	out := make([]Sample, len(ss))
	for i, x := range ss {
		out[i] = Sample{At: x.At, OK: x.OK, Status: x.Status, MS: x.MS}
	}
	return out, nil
}

// CheckNow looks at the page at once and applies what it finds as the
// minutely job does.
func (s *Service) CheckNow(ctx context.Context, p *auth.Principal, accountID, id string) (*Check, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	c, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if err := s.look(ctx, c); err != nil {
		return nil, err
	}
	return s.get(ctx, c.ID)
}

// advance applies one look to a check and says what changed: "down" when
// the page has failed FailsToDown times in a row, "up" when it answers
// again after that, otherwise "".
func advance(c *store.UptimeCheck, ok bool, now time.Time) string {
	if ok {
		was := c.State
		c.State, c.Fails, c.DownSince = store.UptimeUp, 0, nil
		if was == store.UptimeDown {
			return "up"
		}
		return ""
	}
	c.Fails++
	if c.Fails >= FailsToDown && c.State != store.UptimeDown {
		t := now.UTC()
		c.State, c.DownSince = store.UptimeDown, &t
		return "down"
	}
	return ""
}

func (s *Service) look(ctx context.Context, c *store.UptimeCheck) error {
	https := s.httpsFor(ctx, c)
	r := s.probe(ctx, pageURL(c, https))
	now := s.now().UTC()
	downSince := c.DownSince
	ev := advance(c, r.OK, now)
	c.LastStatus, c.LastMS = r.Status, r.MS
	c.LastError = r.Err
	if r.OK {
		c.LastError = ""
	}
	if err := s.db.RecordUptime(ctx, c, store.UptimeSample{At: now, OK: r.OK, Status: r.Status, MS: r.MS}); err != nil {
		return err
	}
	if ev == "" || s.notify == nil {
		return nil
	}
	a, err := s.db.AccountByID(ctx, c.AccountID)
	if err != nil {
		return err
	}
	vars := map[string]string{"name": c.DomainName, "url": pageURL(c, https)}
	switch ev {
	case "down":
		reason := r.Err
		if reason == "" {
			reason = fmt.Sprintf("the server answered %d", r.Status)
		}
		vars["reason"], vars["since"] = reason, now.Format("2006-01-02 15:04 UTC")
		s.notify.Notify(ctx, a, messages.NoticeSiteDown, vars)
	case "up":
		vars["duration"] = "a short while"
		if downSince != nil {
			vars["duration"] = humanDuration(now.Sub(*downSince))
		}
		s.notify.Notify(ctx, a, messages.NoticeSiteUp, vars)
	}
	return nil
}

// httpsFor tells whether the domain has a working certificate, so the
// page is fetched the way visitors get it.
func (s *Service) httpsFor(ctx context.Context, c *store.UptimeCheck) bool {
	d, err := s.db.DomainByID(ctx, c.DomainID)
	return err == nil && d.SSLStatus == store.SSLOK
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours %d minutes", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// RegisterJobs registers the minutely job.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobRun, 1, s.runJob) }

// Schedule runs the job every minute.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every(RunSchedule, JobRun, struct{}{})
}

func (s *Service) runJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	n, err := s.RunAll(ctx)
	if err != nil {
		return nil, err
	}
	if s.now().Minute() == 17 {
		if err := s.db.PruneUptimeSamples(ctx, s.now().Add(-Keep)); err != nil {
			s.log.Warn("prune uptime samples", "err", err)
		}
	}
	r.Logf("looked at %d pages", n)
	return map[string]int{"checked": n}, nil
}

// RunAll looks at every enabled check of an active account, a few at a time.
func (s *Service) RunAll(ctx context.Context) (int, error) {
	cs, err := s.db.EnabledUptimeChecks(ctx)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	for i := range cs {
		c := cs[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := s.look(ctx, &c); err != nil {
				s.log.Warn("uptime look", "domain", c.DomainName, "err", err)
			}
		}()
	}
	wg.Wait()
	return len(cs), nil
}

// ---- fetching ----

// publicOrOwn reports whether an address may be fetched: a public one, or
// one of the server's own (where the sites live). Loopback, private,
// link-local, shared-address and other special ranges are refused, so the
// check cannot be used to knock on the server's inner network.
func publicOrOwn(ip netip.Addr, own []string) bool {
	ip = ip.Unmap()
	for _, o := range own {
		if a, err := netip.ParseAddr(o); err == nil && a.Unmap() == ip {
			return true
		}
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range specialRanges {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var specialRanges = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "0.0.0.0/8", "64:ff9b::/96", "2001:db8::/32", "fc00::/7"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// serverIPs tells the server's own addresses (replaced in tests).
var serverIPs = hostinfo.ServerIPs

// HTTPProber fetches a page with a GET: up when the answer is below 500,
// following at most three redirects. Every connection, redirects included,
// is checked with publicOrOwn before it is made.
func HTTPProber() Prober {
	return func(ctx context.Context, url string) Result {
		ctx, cancel := context.WithTimeout(ctx, Timeout)
		defer cancel()
		d := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			if !publicOrOwn(ip, serverIPs()) {
				return fmt.Errorf("%s is not a public address", ip)
			}
			return nil
		}}
		tr := &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: Timeout, Proxy: nil}
		defer tr.CloseIdleConnections()
		cl := &http.Client{Transport: tr, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) > maxRedirect {
				return fmt.Errorf("more than %d redirects", maxRedirect)
			}
			return nil
		}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return Result{Err: err.Error()}
		}
		req.Header.Set("User-Agent", "XCP-uptime/1")
		start := time.Now()
		resp, err := cl.Do(req)
		ms := int(time.Since(start) / time.Millisecond)
		if err != nil {
			return Result{MS: ms, Err: shortErr(err)}
		}
		_ = resp.Body.Close()
		r := Result{Status: resp.StatusCode, MS: ms, OK: resp.StatusCode < 500}
		if !r.OK {
			r.Err = fmt.Sprintf("the server answered %d", resp.StatusCode)
		}
		return r
	}
}

// shortErr keeps the part of a network error a customer can use.
func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, "\": "); i >= 0 {
		s = s[i+3:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
