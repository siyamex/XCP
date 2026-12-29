// Package webhooks sends a signed POST to a receiver of a reseller's (or the admin's) choosing when
// something happens to one of its accounts (RSL-DEV-02, ADR-0105): an account was made, suspended,
// reactivated or removed, or reached its disk or traffic limit.
package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/netguard"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Events a webhook can ask for.
const (
	EventCreated      = "account.created"
	EventSuspended    = "account.suspended"
	EventUnsuspended  = "account.unsuspended"
	EventTerminated   = "account.terminated"
	EventQuotaDisk    = "quota.disk"
	EventQuotaTraffic = "quota.traffic"
	EventOrderPaid    = "order.paid"      // an order or invoice of the owner's store was paid (ADR-0190)
	EventOverdue      = "invoice.overdue" // an invoice of the owner's store is 1, 3 or 7 days past due
	EventPending      = "service.pending" // a product of the owner's store waits to be delivered by hand (ADR-0230)
	eventTest         = "test"
)

// Events lists them in display order.
var Events = []string{EventCreated, EventSuspended, EventUnsuspended, EventTerminated, EventQuotaDisk, EventQuotaTraffic, EventOrderPaid, EventOverdue, EventPending}

// Limits and timings.
const (
	MaxHooks      = 10
	JobDeliver    = "webhooks.deliver"
	JobQuota      = "webhooks.quota"
	QuotaSchedule = "35 * * * *"
	keepDeliver   = 14 * 24 * time.Hour
	attempts      = 6
	timeout       = 10 * time.Second
	maxAnswer     = 300
	maxURL        = 500
	secretAD      = "webhook-secret:"
	defaultPct    = 80
)

// Service keeps the webhooks and delivers the events.
type Service struct {
	db     *store.DB
	audit  *audit.Recorder
	jobs   *jobs.Queue
	box    *secretbox.Box
	plans  *plans.Service
	disk   func(ctx context.Context) (map[string]int64, error)
	log    *slog.Logger
	allow  func(netip.Addr) bool
	Now    func() time.Time
	client *http.Client
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, box *secretbox.Box, pl *plans.Service, log *slog.Logger) *Service {
	s := &Service{db: db, audit: rec, jobs: q, box: box, plans: pl, log: log, Now: time.Now}
	s.client = s.newClient()
	return s
}

// UseDisk sets where the disk use of the accounts (bytes by username) comes from.
func (s *Service) UseDisk(f func(ctx context.Context) (map[string]int64, error)) { s.disk = f }

// SetAddressCheck replaces which addresses may be connected to (tests; nothing in the API reaches it).
func (s *Service) SetAddressCheck(f func(netip.Addr) bool) {
	s.allow = f
	s.client = s.newClient()
}

func (s *Service) newClient() *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: netguard.Control(s.allow)}
	tr := &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: timeout}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Hook is a webhook as its owner sees it. The secret is only in the answer that made or changed it.
type Hook struct {
	ID         string     `json:"id"`
	URL        string     `json:"url"`
	Format     string     `json:"format"`
	Events     []string   `json:"events"`
	Enabled    bool       `json:"enabled"`
	Fails      int        `json:"fails"`
	LastAt     *time.Time `json:"last_at,omitempty"`
	LastStatus int        `json:"last_status"`
	LastError  string     `json:"last_error"`
	CreatedAt  time.Time  `json:"created_at"`
	Secret     string     `json:"secret,omitempty"`
}

// Input makes or changes a webhook.
type Input struct {
	URL          string   `json:"url"`
	Format       string   `json:"format"` // empty: json when made, unchanged when changed
	Events       []string `json:"events"`
	Enabled      *bool    `json:"enabled"`
	RotateSecret bool     `json:"rotate_secret"`
}

// Delivery is one event sent to a webhook.
type Delivery struct {
	ID         string          `json:"id"`
	Event      string          `json:"event"`
	Status     string          `json:"status"` // pending, ok, failed
	Attempts   int             `json:"attempts"`
	HTTPStatus int             `json:"http_status"`
	Detail     string          `json:"detail"`
	CreatedAt  time.Time       `json:"created_at"`
	DoneAt     *time.Time      `json:"done_at,omitempty"`
	Payload    json.RawMessage `json:"payload"`
}

func toHook(w store.Webhook) Hook {
	return Hook{ID: w.ID, URL: w.URL, Format: w.Format, Events: w.Events, Enabled: w.Enabled, Fails: w.Fails, LastAt: w.LastAt, LastStatus: w.LastStatus, LastError: w.LastError, CreatedAt: w.CreatedAt}
}

func toDelivery(d store.WebhookDelivery) Delivery {
	return Delivery{ID: d.ID, Event: d.Event, Status: d.Status, Attempts: d.Attempts, HTTPStatus: d.HTTPStatus, Detail: d.Detail, CreatedAt: d.CreatedAt, DoneAt: d.DoneAt, Payload: json.RawMessage(d.Payload)}
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "webhook", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

// owner says whose webhooks a caller works on: the admin's, or its own as a reseller.
func owner(p *auth.Principal) (string, error) {
	if p == nil {
		return "", apperr.ErrForbidden
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		return "", nil
	case store.RoleReseller:
		return p.Login.ID, nil
	}
	return "", apperr.ErrForbidden
}

func (s *Service) own(ctx context.Context, p *auth.Principal, id string) (*store.Webhook, error) {
	o, err := owner(p)
	if err != nil {
		return nil, err
	}
	w, err := s.db.WebhookByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.OwnerID != o {
		return nil, store.ErrNotFound
	}
	return w, nil
}

// checkURL accepts an http or https address with a host, no login in it and no fragment. A host
// that is an address must be a public one; names are checked again at every connection.
func checkURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	const hint = "an http or https address like https://example.com/hook"
	if err != nil || len(raw) > maxURL || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", bad("url", hint)
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return "", bad("url", "a public address: localhost is not one")
	}
	if ip, err := netip.ParseAddr(h); err == nil && !netguard.Public(ip) {
		return "", bad("url", "a public address: "+h+" is not one")
	}
	return u.String(), nil
}

func checkEvents(evs []string) ([]string, error) {
	if len(evs) == 0 {
		return nil, bad("events", "at least one event")
	}
	out := []string{}
	for _, e := range evs {
		if !slices.Contains(Events, e) {
			return nil, bad("events", "unknown event "+e)
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Index(Events, a) - slices.Index(Events, b) })
	return out, nil
}

func newSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "whsec_" + hex.EncodeToString(b)
}

// List returns the caller's webhooks.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Hook, error) {
	o, err := owner(p)
	if err != nil {
		return nil, err
	}
	ws, err := s.db.OwnerWebhooks(ctx, o)
	if err != nil {
		return nil, err
	}
	out := make([]Hook, len(ws))
	for i, w := range ws {
		out[i] = toHook(w)
	}
	return out, nil
}

// Create makes a webhook; the answer carries its secret, once.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in Input) (*Hook, error) {
	o, err := owner(p)
	if err != nil {
		return nil, err
	}
	u, err := checkURL(in.URL)
	if err != nil {
		return nil, err
	}
	evs, err := checkEvents(in.Events)
	if err != nil {
		return nil, err
	}
	if in.Format == "" {
		in.Format = formatJSON
	}
	if err := checkFormat(in.Format, u); err != nil {
		return nil, err
	}
	secret := newSecret()
	w := &store.Webhook{ID: ids.New(), OwnerID: o, URL: u, Format: in.Format, SecretSealed: s.box.Seal([]byte(secret), []byte(secretAD)), Events: evs, Enabled: in.Enabled == nil || *in.Enabled}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		n, err := store.CountWebhooks(ctx, tx, o)
		if err != nil {
			return err
		}
		if n >= MaxHooks {
			return apperr.NewConflict("limit_reached", fmt.Sprintf("at most %d webhooks", MaxHooks))
		}
		if err := store.InsertWebhook(ctx, tx, w); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "webhook.create", w.ID, map[string]any{"events": evs, "host": hostOf(u)}))
	})
	if err != nil {
		return nil, err
	}
	h := toHook(*w)
	h.Secret = secret
	return &h, nil
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return ""
}

// Update changes a webhook. A new secret is in the answer, once.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Input) (*Hook, error) {
	w, err := s.own(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if in.URL != "" {
		if w.URL, err = checkURL(in.URL); err != nil {
			return nil, err
		}
	}
	if in.Events != nil {
		if w.Events, err = checkEvents(in.Events); err != nil {
			return nil, err
		}
	}
	if in.Format != "" {
		w.Format = in.Format
	}
	if err := checkFormat(w.Format, w.URL); err != nil {
		return nil, err
	}
	reset := false
	if in.Enabled != nil {
		reset = *in.Enabled && !w.Enabled
		w.Enabled = *in.Enabled
	}
	secret := ""
	if in.RotateSecret {
		secret = newSecret()
		w.SecretSealed = s.box.Seal([]byte(secret), []byte(secretAD))
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateWebhook(ctx, tx, w); err != nil {
			return err
		}
		if reset {
			if err := store.ResetWebhookFails(ctx, tx, w.ID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "webhook.update", w.ID, map[string]any{"events": w.Events, "enabled": w.Enabled, "host": hostOf(w.URL), "rotated": in.RotateSecret}))
	})
	if err != nil {
		return nil, err
	}
	cur, err := s.db.WebhookByID(ctx, w.ID)
	if err != nil {
		return nil, err
	}
	h := toHook(*cur)
	h.Secret = secret
	return &h, nil
}

// Delete removes a webhook with its deliveries.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	w, err := s.own(ctx, p, id)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteWebhook(ctx, tx, w.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "webhook.delete", w.ID, map[string]any{"host": hostOf(w.URL)}))
	})
}

// Deliveries lists the latest events sent to a webhook.
func (s *Service) Deliveries(ctx context.Context, p *auth.Principal, id string) ([]Delivery, error) {
	w, err := s.own(ctx, p, id)
	if err != nil {
		return nil, err
	}
	ds, err := s.db.WebhookDeliveries(ctx, w.ID, 50)
	if err != nil {
		return nil, err
	}
	out := make([]Delivery, len(ds))
	for i, d := range ds {
		out[i] = toDelivery(d)
	}
	return out, nil
}

// accountView is what an event says about the account.
func accountView(a *store.Account) map[string]any {
	return map[string]any{"id": a.ID, "username": a.Username, "domain": a.PrimaryDomain, "email": a.Email, "status": a.Status, "package_id": a.PackageID, "owner_id": a.OwnerID}
}

func (s *Service) payload(id, ev string, a *store.Account, data map[string]any) string {
	m := map[string]any{"id": id, "event": ev, "created_at": s.Now().UTC().Format(time.RFC3339)}
	if a != nil {
		m["account"] = accountView(a)
	}
	if data != nil {
		m["data"] = data
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// Emit queues an event for every webhook of the account's owner that asked for it. It never fails the caller.
func (s *Service) Emit(ctx context.Context, a *store.Account, ev string, data map[string]any) {
	s.emit(ctx, a.OwnerID, a, ev, data)
}

// EmitOwner is Emit for an event of an owner's store, not of an account: "" is the admins', else a reseller's login id.
func (s *Service) EmitOwner(ctx context.Context, ownerID, ev string, data map[string]any) {
	s.emit(ctx, ownerID, nil, ev, data)
}

func (s *Service) emit(ctx context.Context, ownerID string, a *store.Account, ev string, data map[string]any) {
	ws, err := s.db.WebhooksForEvent(ctx, ownerID, ev)
	if err != nil {
		s.log.Warn("webhooks: look up", "event", ev, "err", err)
		return
	}
	for _, w := range ws {
		d := &store.WebhookDelivery{ID: ids.New(), WebhookID: w.ID, Event: ev}
		d.Payload = s.payload(d.ID, ev, a, data)
		if err := store.InsertDelivery(ctx, s.db.W, d); err != nil {
			s.log.Warn("webhooks: store", "event", ev, "err", err)
			continue
		}
		if _, err := s.jobs.Enqueue(ctx, JobDeliver, map[string]string{"delivery_id": d.ID}, jobs.EnqueueOptions{MaxAttempts: attempts}); err != nil {
			s.log.Warn("webhooks: queue", "event", ev, "err", err)
		}
	}
}

// Test sends an event "test" to a webhook at once and returns what came of it.
func (s *Service) Test(ctx context.Context, p *auth.Principal, id string) (*Delivery, error) {
	w, err := s.own(ctx, p, id)
	if err != nil {
		return nil, err
	}
	d := &store.WebhookDelivery{ID: ids.New(), WebhookID: w.ID, Event: eventTest}
	d.Payload = s.payload(d.ID, eventTest, nil, map[string]any{"message": "a test of this webhook"})
	if err := store.InsertDelivery(ctx, s.db.W, d); err != nil {
		return nil, err
	}
	status, detail, err := s.send(ctx, w, d)
	st := store.DeliveryOK
	if err != nil {
		st = store.DeliveryFailed
		detail = err.Error()
	}
	if err := s.db.FinishDelivery(ctx, d.ID, st, status, detail, true); err != nil {
		return nil, err
	}
	cur, err := s.db.DeliveryByID(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	out := toDelivery(*cur)
	return &out, nil
}

// send posts a delivery. It returns the receiver's status and what it said.
func (s *Service) send(ctx context.Context, w *store.Webhook, d *store.WebhookDelivery) (int, string, error) {
	secret, err := s.box.Open(w.SecretSealed, []byte(secretAD))
	if err != nil {
		return 0, "", errors.New("the secret cannot be read")
	}
	body, to := []byte(d.Payload), w.URL
	if w.Format != formatJSON && w.Format != "" {
		body, to = chatMessage(w.Format, w.URL, d.Payload)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(body))
	if err != nil {
		return 0, "", errors.New("the address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "XCP-webhooks/1")
	req.Header.Set("X-XCP-Event", d.Event)
	req.Header.Set("X-XCP-Delivery", d.ID)
	req.Header.Set("X-XCP-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address, which the owner knows
		}
		return 0, "", fmt.Errorf("sending failed: %w", err)
	}
	defer resp.Body.Close()
	ans, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	text := strings.Join(strings.Fields(string(ans)), " ")
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, text, fmt.Errorf("the receiver answered %s", resp.Status)
	}
	return resp.StatusCode, text, nil
}

// RegisterJobs registers the delivery and quota jobs.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobDeliver, 4, s.deliverJob)
	w.Register(JobQuota, 1, s.quotaJob)
}

// Schedule runs the quota look every hour.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every(QuotaSchedule, JobQuota, struct{}{})
}

func (s *Service) deliverJob(ctx context.Context, j *jobs.Job, _ jobs.Reporter) (any, error) {
	var p struct {
		DeliveryID string `json:"delivery_id"`
	}
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.DeliveryID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	d, err := s.db.DeliveryByID(ctx, p.DeliveryID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "delivery removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	w, err := s.db.WebhookByID(ctx, d.WebhookID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "webhook removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if !w.Enabled {
		_ = s.db.FinishDelivery(ctx, d.ID, store.DeliveryFailed, 0, "the webhook is switched off", true)
		return map[string]string{"skipped": "webhook switched off"}, nil
	}
	status, detail, sendErr := s.send(ctx, w, d)
	if sendErr == nil {
		if err := s.db.FinishDelivery(ctx, d.ID, store.DeliveryOK, status, detail, true); err != nil {
			return nil, err
		}
		return map[string]int{"status": status}, nil
	}
	if detail == "" {
		detail = sendErr.Error()
	} else {
		detail = sendErr.Error() + ": " + detail
	}
	last := j.Attempts >= j.MaxAttempts
	if err := s.db.FinishDelivery(ctx, d.ID, map[bool]string{true: store.DeliveryFailed, false: store.DeliveryPending}[last], status, detail, last); err != nil {
		return nil, err
	}
	return nil, sendErr
}

// quotaJob looks at every active account whose owner has a webhook for the quota events, and tells each
// event once: at the warning share of the package, at its limit, again after the use fell below the
// warning share (disk) or in a new month (traffic). It uses its own marks, apart from the email notices.
func (s *Service) quotaJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	if err := s.db.PruneDeliveries(ctx, s.Now().Add(-keepDeliver)); err != nil {
		r.Logf("prune: %v", err)
	}
	if s.plans == nil {
		return map[string]string{"skipped": "no plans"}, nil
	}
	pct := defaultPct
	var set int
	if err := s.db.GetSetting(ctx, "settings.notices.percent", &set); err == nil && set > 0 && set < 100 {
		pct = set
	}
	accts, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return nil, err
	}
	var disk map[string]int64
	if s.disk != nil {
		if disk, err = s.disk(ctx); err != nil {
			r.Logf("disk use: %v", err)
		}
	}
	now := s.Now().UTC()
	month := now.Format("2006-01")
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	sent := 0
	for i := range accts {
		a := &accts[i]
		if a.Status != store.AccountActive {
			continue
		}
		wantDisk, wantTraffic := s.wants(ctx, a.OwnerID, EventQuotaDisk), s.wants(ctx, a.OwnerID, EventQuotaTraffic)
		if !wantDisk && !wantTraffic {
			continue
		}
		lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			continue
		}
		if wantDisk && lim.DiskMB != nil && *lim.DiskMB > 0 {
			if used, ok := disk[a.Username]; ok {
				sent += s.quota(ctx, a, EventQuotaDisk, "disk", used, *lim.DiskMB<<20, "", pct, now)
			}
		}
		if wantTraffic && lim.BandwidthMB != nil && *lim.BandwidthMB > 0 {
			if us, err := store.AccountUsage(ctx, s.db.R, a.ID, first, now.Format(time.DateOnly)); err == nil {
				var total int64
				for _, u := range us {
					total += u.Web + u.Mail + u.FTP
				}
				sent += s.quota(ctx, a, EventQuotaTraffic, "traffic", total, *lim.BandwidthMB<<20, month, pct, now)
			}
		}
	}
	return map[string]int{"events": sent}, nil
}

func (s *Service) wants(ctx context.Context, ownerID, ev string) bool {
	ws, err := s.db.WebhooksForEvent(ctx, ownerID, ev)
	return err == nil && len(ws) > 0
}

// quota tells one account's use of one resource, once per level (and per period for traffic).
func (s *Service) quota(ctx context.Context, a *store.Account, ev, resource string, used, limit int64, period string, pct int, now time.Time) int {
	warn, full := "hook_"+resource+"_warning", "hook_"+resource+"_full"
	share := used * 100 / limit
	level, kind := "", ""
	switch {
	case used >= limit:
		level, kind = "full", full
	case share >= int64(pct):
		level, kind = "warning", warn
	}
	if level == "" {
		if period == "" { // under the warning share again: a later rise is news again
			_ = s.db.ClearNoticeSent(ctx, a.ID, warn)
			_ = s.db.ClearNoticeSent(ctx, a.ID, full)
		}
		return 0
	}
	if level == "warning" && period == "" {
		_ = s.db.ClearNoticeSent(ctx, a.ID, full)
	}
	if done, err := s.db.NoticeSent(ctx, a.ID, kind, period); err != nil || done {
		return 0
	}
	if level == "warning" { // once "full" was told, the warning is not told again
		if done, _ := s.db.NoticeSent(ctx, a.ID, full, period); done {
			return 0
		}
	}
	if err := s.db.MarkNoticeSent(ctx, a.ID, kind, period, now); err != nil {
		return 0
	}
	s.Emit(ctx, a, ev, map[string]any{"resource": resource, "level": level, "used_bytes": used, "limit_bytes": limit, "percent": share})
	return 1
}
