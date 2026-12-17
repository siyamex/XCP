package dnsprovider

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// KindCloudflare is the provider the panel can push to.
const KindCloudflare = "cloudflare"

// Jobs.
const (
	JobSync       = "dnsprovider.sync"
	JobSweep      = "dnsprovider.sweep"
	SweepSchedule = "*/15 * * * *"
	secretAD      = "dns-provider:"
	maxName       = 60
	maxToken      = 400
)

// Service keeps the providers and the zones kept at them.
type Service struct {
	db      *store.DB
	audit   *audit.Recorder
	jobs    *jobs.Queue
	box     *secretbox.Box
	factory func(kind, token string) Backend
	Now     func() time.Time
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, box *secretbox.Box) *Service {
	return &Service{db: db, audit: rec, jobs: q, box: box, Now: time.Now, factory: func(kind, token string) Backend {
		if kind == KindRoute53 {
			return NewRoute53(token)
		}
		return NewCloudflare(token)
	}}
}

// SetBackendFactory replaces how a provider is reached (tests).
func (s *Service) SetBackendFactory(f func(kind, token string) Backend) { s.factory = f }

// Provider is a provider as the admin sees it; the token is never shown.
type Provider struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	AccountID string    `json:"account_id"`
	Zones     int       `json:"zones"`
	CreatedAt time.Time `json:"created_at"`
}

// Input makes or changes a provider. An empty token keeps the saved one.
type Input struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	APIToken  string  `json:"api_token"`
	AccountID *string `json:"account_id"`
}

// TestResult is what a test of a provider found.
type TestResult struct {
	OK     bool   `json:"ok"`
	State  string `json:"state"` // ok, or a kind of failure
	Detail string `json:"detail"`
}

// ZoneStatus is how a zone stands with its provider.
type ZoneStatus struct {
	Assigned    bool       `json:"assigned"`
	ProviderID  string     `json:"provider_id,omitempty"`
	Provider    string     `json:"provider,omitempty"`
	RemoteZone  string     `json:"remote_zone_id,omitempty"`
	NameServers []string   `json:"name_servers"`
	LastAt      *time.Time `json:"last_at,omitempty"`
	LastError   string     `json:"last_error"`
	Records     int        `json:"records"`
	Extra       int        `json:"extra"`
	Skipped     int        `json:"skipped"`
	JobID       string     `json:"job_id,omitempty"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "dns_provider", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func toProvider(p store.DNSProvider, zones int) Provider {
	return Provider{ID: p.ID, Name: p.Name, Kind: p.Kind, AccountID: p.AccountID, Zones: zones, CreatedAt: p.CreatedAt}
}

func cleanText(field, s string, limit int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > limit || strings.ContainsFunc(s, unicode.IsControl) {
		return "", bad(field, "a short text without control characters")
	}
	return s, nil
}

// List returns the providers.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Provider, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ps, err := s.db.DNSProviders(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.db.ProviderZoneCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Provider, len(ps))
	for i, x := range ps {
		out[i] = toProvider(x, counts[x.ID])
	}
	return out, nil
}

func (s *Service) checkInput(in Input, creating bool) (name, token, account string, err error) {
	if creating || in.Name != "" {
		if name, err = cleanText("name", in.Name, maxName); err != nil {
			return
		}
	}
	if creating && in.Kind != KindCloudflare && in.Kind != KindRoute53 {
		err = bad("kind", "cloudflare or route53")
		return
	}
	token = strings.TrimSpace(in.APIToken)
	if (creating && token == "") || len(token) > maxToken || strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		err = bad("api_token", "the API token made at the provider")
		return
	}
	if in.Kind == KindRoute53 && token != "" {
		if k, sec, ok := strings.Cut(token, ":"); !ok || k == "" || sec == "" {
			err = bad("api_token", "ACCESSKEYID:SECRETKEY of an IAM user")
			return
		}
	}
	if in.AccountID != nil {
		account = strings.TrimSpace(*in.AccountID)
		if len(account) > 64 || strings.ContainsFunc(account, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' }) {
			err = bad("account_id", "the provider's account id (letters, digits and dashes)")
		}
	}
	return
}

// Create saves a provider.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in Input) (*Provider, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	name, token, account, err := s.checkInput(in, true)
	if err != nil {
		return nil, err
	}
	d := &store.DNSProvider{ID: ids.New(), Name: name, Kind: in.Kind, TokenSealed: s.box.Seal([]byte(token), []byte(secretAD)), AccountID: account}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertDNSProvider(ctx, tx, d); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apperr.NewConflict("name_taken", "a provider with this name exists")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns_provider.create", d.ID, map[string]any{"name": name, "kind": in.Kind}))
	})
	if err != nil {
		return nil, err
	}
	v := toProvider(*d, 0)
	return &v, nil
}

// Update changes a provider; an empty token keeps the saved one.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Input) (*Provider, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	d, err := s.db.DNSProviderByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name, token, account, err := s.checkInput(in, false)
	if err != nil {
		return nil, err
	}
	if name != "" {
		d.Name = name
	}
	if token != "" {
		d.TokenSealed = s.box.Seal([]byte(token), []byte(secretAD))
	}
	if in.AccountID != nil {
		d.AccountID = account
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateDNSProvider(ctx, tx, d); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apperr.NewConflict("name_taken", "a provider with this name exists")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns_provider.update", d.ID, map[string]any{"name": d.Name, "token_changed": token != ""}))
	})
	if err != nil {
		return nil, err
	}
	counts, _ := s.db.ProviderZoneCounts(ctx)
	v := toProvider(*d, counts[d.ID])
	return &v, nil
}

// Delete removes a provider no zone is kept at.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	d, err := s.db.DNSProviderByID(ctx, id)
	if err != nil {
		return err
	}
	counts, err := s.db.ProviderZoneCounts(ctx)
	if err != nil {
		return err
	}
	if counts[id] > 0 {
		return apperr.NewConflict("in_use", fmt.Sprintf("%d zone(s) are kept at it: take them off first", counts[id]))
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteDNSProvider(ctx, tx, d.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns_provider.delete", d.ID, map[string]any{"name": d.Name}))
	})
}

func (s *Service) backend(d *store.DNSProvider) (Backend, error) {
	tok, err := s.box.Open(d.TokenSealed, []byte(secretAD))
	if err != nil {
		return nil, errors.New("the token cannot be read")
	}
	return s.factory(d.Kind, string(tok)), nil
}

// Test checks a saved provider's token, or one typed in.
func (s *Service) Test(ctx context.Context, p *auth.Principal, id string, token string) (TestResult, error) {
	if err := admin(p); err != nil {
		return TestResult{}, err
	}
	d, err := s.db.DNSProviderByID(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	var b Backend
	if t := strings.TrimSpace(token); t != "" {
		b = s.factory(d.Kind, t)
	} else if b, err = s.backend(d); err != nil {
		return TestResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	detail, err := b.Verify(ctx)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return TestResult{State: e.Kind, Detail: e.Detail}, nil
		}
		return TestResult{State: KindFailed, Detail: "the test could not be run"}, nil
	}
	return TestResult{OK: true, State: "ok", Detail: detail}, nil
}

// ZoneStatus says how a zone stands with its provider.
func (s *Service) ZoneStatus(ctx context.Context, p *auth.Principal, zoneID string) (*ZoneStatus, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if _, err := store.ZoneByID(ctx, s.db.R, zoneID); err != nil {
		return nil, err
	}
	return s.status(ctx, zoneID)
}

func (s *Service) status(ctx context.Context, zoneID string) (*ZoneStatus, error) {
	st := &ZoneStatus{NameServers: []string{}}
	z, err := s.db.ZoneProviderOf(ctx, zoneID)
	if errors.Is(err, store.ErrNotFound) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Assigned, st.ProviderID, st.RemoteZone, st.LastAt, st.LastError = true, z.ProviderID, z.RemoteZoneID, z.LastAt, z.LastError
	st.Records, st.Extra, st.Skipped = z.Records, z.Extra, z.Skipped
	if z.NameServers != nil {
		st.NameServers = z.NameServers
	}
	if d, err := s.db.DNSProviderByID(ctx, z.ProviderID); err == nil {
		st.Provider = d.Name
	}
	return st, nil
}

// Assign keeps a zone at a provider as well, and queues the first sync.
func (s *Service) Assign(ctx context.Context, c auth.Client, p *auth.Principal, zoneID, providerID string) (*ZoneStatus, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	z, err := store.ZoneByID(ctx, s.db.R, zoneID)
	if err != nil {
		return nil, err
	}
	d, err := s.db.DNSProviderByID(ctx, providerID)
	if err != nil {
		return nil, bad("provider_id", "one of the providers")
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetZoneProvider(ctx, tx, z.ID, d.ID); err != nil {
			return err
		}
		if jobID, err = s.enqueue(ctx, tx, z.ID, z.AccountID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns_provider.assign", z.ID, map[string]any{"zone": z.Name, "provider": d.Name}))
	})
	if err != nil {
		return nil, err
	}
	st, err := s.status(ctx, z.ID)
	if st != nil {
		st.JobID = jobID
	}
	return st, err
}

// SyncNow queues a sync of a zone.
func (s *Service) SyncNow(ctx context.Context, p *auth.Principal, zoneID string) (*ZoneStatus, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	z, err := store.ZoneByID(ctx, s.db.R, zoneID)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ZoneProviderOf(ctx, z.ID); err != nil {
		return nil, apperr.NewConflict("not_assigned", "the zone is not kept at a provider")
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		jobID, err = s.enqueue(ctx, tx, z.ID, z.AccountID)
		return err
	})
	if err != nil {
		return nil, err
	}
	st, err := s.status(ctx, z.ID)
	if st != nil {
		st.JobID = jobID
	}
	return st, err
}

// Detach takes a zone off its provider. With cleanup the records the panel made there are removed first;
// otherwise they stay where they are.
func (s *Service) Detach(ctx context.Context, c auth.Client, p *auth.Principal, zoneID string, cleanup bool) error {
	if err := admin(p); err != nil {
		return err
	}
	z, err := store.ZoneByID(ctx, s.db.R, zoneID)
	if err != nil {
		return err
	}
	zp, err := s.db.ZoneProviderOf(ctx, z.ID)
	if err != nil {
		return nil // nothing to take off
	}
	removed := 0
	if cleanup && zp.RemoteZoneID != "" {
		d, err := s.db.DNSProviderByID(ctx, zp.ProviderID)
		if err != nil {
			return err
		}
		b, err := s.backend(d)
		if err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		have, err := b.List(cctx, zp.RemoteZoneID)
		if err != nil {
			return asConflict(err)
		}
		for _, h := range have {
			if h.Comment != Marker {
				continue
			}
			if err := b.Delete(cctx, zp.RemoteZoneID, h.ID); err != nil {
				return asConflict(err)
			}
			removed++
		}
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.ClearZoneProvider(ctx, tx, z.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns_provider.detach", z.ID, map[string]any{"zone": z.Name, "cleanup": cleanup, "removed": removed}))
	})
}

func asConflict(err error) error {
	var e *Error
	if errors.As(err, &e) {
		return apperr.NewConflict("provider_"+e.Kind, e.Detail)
	}
	return err
}

func (s *Service) enqueue(ctx context.Context, tx *sql.Tx, zoneID, accountID string) (string, error) {
	id, err := s.jobs.EnqueueTx(ctx, tx, JobSync, map[string]string{"zone_id": zoneID}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "dnsprov:" + zoneID, Coalesce: true, MaxAttempts: 5,
	})
	if errors.Is(err, jobs.ErrDuplicate) {
		return "", nil // one is waiting and will see the latest records
	}
	return id, err
}

// ZoneChanged is called after the panel applied a zone: if the zone is kept at a provider, its records are pushed.
func (s *Service) ZoneChanged(ctx context.Context, zoneID, accountID string) {
	if _, err := s.db.ZoneProviderOf(ctx, zoneID); err != nil {
		return
	}
	_, _ = s.jobs.Enqueue(ctx, JobSync, map[string]string{"zone_id": zoneID}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "dnsprov:" + zoneID, Coalesce: true, MaxAttempts: 5,
	})
}

// RegisterJobs registers the sync jobs.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobSync, 2, s.syncJob)
	w.Register(JobSweep, 1, s.sweepJob)
}

// Schedule runs a look at every zone kept at a provider, so a record changed there by hand comes back.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every(SweepSchedule, JobSweep, struct{}{})
}

func (s *Service) sweepJob(ctx context.Context, _ *jobs.Job, _ jobs.Reporter) (any, error) {
	zs, err := s.db.AllZoneProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, z := range zs {
		if zone, err := store.ZoneByID(ctx, s.db.R, z.ZoneID); err == nil {
			s.ZoneChanged(ctx, z.ZoneID, zone.AccountID)
		}
	}
	return map[string]int{"zones": len(zs)}, nil
}

func (s *Service) syncJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p struct {
		ZoneID string `json:"zone_id"`
	}
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.ZoneID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	res, err := s.Sync(ctx, p.ZoneID)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Kind == KindBadToken {
			return nil, jobs.Permanent(err)
		}
		return nil, err
	}
	r.Logf("%s: %d record(s) pushed, %d left alone", res.Zone, res.Records, res.Extra)
	return res, nil
}

// SyncResult is what a sync did.
type SyncResult struct {
	Zone    string `json:"zone"`
	Records int    `json:"records"`
	Created int    `json:"created"`
	Updated int    `json:"updated"`
	Deleted int    `json:"deleted"`
	Extra   int    `json:"extra"`
	Skipped int    `json:"skipped"`
}

// Sync makes a zone at its provider hold the panel's records. What it learns, or why it failed, is kept.
func (s *Service) Sync(ctx context.Context, zoneID string) (*SyncResult, error) {
	z, err := store.ZoneByID(ctx, s.db.R, zoneID)
	if errors.Is(err, store.ErrNotFound) {
		return &SyncResult{}, nil // zone removed
	}
	if err != nil {
		return nil, err
	}
	zp, err := s.db.ZoneProviderOf(ctx, zoneID)
	if errors.Is(err, store.ErrNotFound) {
		return &SyncResult{Zone: z.Name}, nil // taken off meanwhile
	}
	if err != nil {
		return nil, err
	}
	res, err := s.push(ctx, z, zp)
	now := s.Now().UTC()
	zp.LastAt = &now
	if err != nil {
		zp.LastError = err.Error()
		_ = s.db.RecordProviderSync(ctx, zp)
		return nil, err
	}
	zp.LastError, zp.Records, zp.Extra, zp.Skipped = "", res.Records, res.Extra, res.Skipped
	if err := s.db.RecordProviderSync(ctx, zp); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) push(ctx context.Context, z *store.Zone, zp *store.ZoneProvider) (*SyncResult, error) {
	d, err := s.db.DNSProviderByID(ctx, zp.ProviderID)
	if err != nil {
		return nil, jobs.Permanent(errors.New("the provider was removed"))
	}
	b, err := s.backend(d)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if zp.RemoteZoneID == "" {
		rz, err := b.FindZone(ctx, z.Name)
		if err != nil {
			return nil, err
		}
		if rz == nil {
			if d.AccountID == "" {
				return nil, jobs.Permanent(fmt.Errorf("the provider has no zone %s: add it there, or give the provider an account id so the panel can add it", z.Name))
			}
			if rz, err = b.CreateZone(ctx, z.Name, d.AccountID); err != nil {
				return nil, err
			}
		}
		zp.RemoteZoneID, zp.NameServers = rz.ID, rz.NameServers
	}
	recs, err := store.ZoneRecords(ctx, s.db.R, z.ID)
	if err != nil {
		return nil, err
	}
	res := &SyncResult{Zone: z.Name}
	var want []Rec
	for _, r := range recs {
		rec, ok := FromZone(r)
		if !ok {
			res.Skipped++
			continue
		}
		want = append(want, rec)
	}
	have, err := b.List(ctx, zp.RemoteZoneID)
	if err != nil {
		return nil, err
	}
	plan := Diff(want, have)
	for _, h := range plan.Delete {
		if err := b.Delete(ctx, zp.RemoteZoneID, h.ID); err != nil {
			return nil, err
		}
		res.Deleted++
	}
	for _, u := range plan.Update {
		if err := b.Update(ctx, zp.RemoteZoneID, u.Have.ID, u.Want); err != nil {
			return nil, err
		}
		res.Updated++
	}
	for _, w := range plan.Create {
		if err := b.Create(ctx, zp.RemoteZoneID, w); err != nil {
			return nil, err
		}
		res.Created++
	}
	res.Records, res.Extra = len(want), plan.Extra
	return res, nil
}
