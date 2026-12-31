package dnsprovider_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/dnsprovider"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var client = auth.Client{IP: "192.0.2.7"}

// memProvider is an in-memory provider with one zone.
type memProvider struct {
	mu       sync.Mutex
	zones    map[string]*dnsprovider.RemoteZone // by name
	recs     map[string][]dnsprovider.Rec       // by remote zone id
	next     int
	created  []string // zones made
	calls    []string
	failWith error
}

func newMem(zones ...string) *memProvider {
	m := &memProvider{zones: map[string]*dnsprovider.RemoteZone{}, recs: map[string][]dnsprovider.Rec{}}
	for _, z := range zones {
		m.zones[z] = &dnsprovider.RemoteZone{ID: "rz-" + z, NameServers: []string{"a.ns.example", "b.ns.example"}}
	}
	return m
}

func (m *memProvider) id() string { m.next++; return fmt.Sprintf("r%d", m.next) }

func (m *memProvider) Verify(context.Context) (string, error) {
	if m.failWith != nil {
		return "", m.failWith
	}
	return "the token is active", nil
}

func (m *memProvider) FindZone(_ context.Context, name string) (*dnsprovider.RemoteZone, error) {
	if m.failWith != nil {
		return nil, m.failWith
	}
	return m.zones[name], nil
}

func (m *memProvider) CreateZone(_ context.Context, name, account string) (*dnsprovider.RemoteZone, error) {
	m.created = append(m.created, name+"@"+account)
	m.zones[name] = &dnsprovider.RemoteZone{ID: "rz-" + name, NameServers: []string{"new.ns.example"}}
	return m.zones[name], nil
}

func (m *memProvider) List(_ context.Context, zid string) ([]dnsprovider.Rec, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failWith != nil {
		return nil, m.failWith
	}
	return append([]dnsprovider.Rec{}, m.recs[zid]...), nil
}

func (m *memProvider) Create(_ context.Context, zid string, r dnsprovider.Rec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "create "+r.Type+" "+r.Name)
	r.ID = m.id()
	m.recs[zid] = append(m.recs[zid], r)
	return nil
}

func (m *memProvider) Update(_ context.Context, zid, id string, r dnsprovider.Rec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "update "+r.Type+" "+r.Name)
	for i := range m.recs[zid] {
		if m.recs[zid][i].ID == id {
			r.ID = id
			m.recs[zid][i] = r
		}
	}
	return nil
}

func (m *memProvider) Delete(_ context.Context, zid, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "delete "+id)
	out := m.recs[zid][:0]
	for _, r := range m.recs[zid] {
		if r.ID != id {
			out = append(out, r)
		}
	}
	m.recs[zid] = out
	return nil
}

type env struct {
	svc   *dnsprovider.Service
	db    *store.DB
	q     *jobs.Queue
	mem   *memProvider
	admin *auth.Principal
	user  *auth.Principal
	token string
}

func newEnv(t *testing.T, zones ...string) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"ssh"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte(`{}`)}, true); err != nil {
			return err
		}
		return store.InsertAccount(ctx, tx, &store.Account{ID: "acc", Username: "acc", UID: 10001, PackageID: "P", PrimaryDomain: "example.com", Status: store.AccountActive})
	})
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	q := jobs.NewQueue(db)
	e := &env{
		db: db, q: q, mem: newMem(zones...), svc: dnsprovider.NewService(db, audit.NewRecorder(db), q, box),
		admin: &auth.Principal{Login: &store.Login{ID: "A", Role: store.RoleAdmin}, Session: &store.Session{}},
		user:  &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "acc"}, Session: &store.Session{}},
	}
	e.svc.SetBackendFactory(func(_, token string) dnsprovider.Backend { e.token = token; return e.mem })
	_ = io.Discard
	_ = slog.Default
	return e
}

func (e *env) zone(t *testing.T, name string, recs ...store.ZoneRecord) *store.Zone {
	t.Helper()
	z := &store.Zone{ID: "zone-" + name, AccountID: "acc", Name: name, MailRouting: "local"}
	err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertZone(ctx, tx, z); err != nil {
			return err
		}
		for i, r := range recs {
			r.ID, r.ZoneID = fmt.Sprintf("%s-rec%d", name, i), z.ID
			if err := store.InsertRecord(ctx, tx, &r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func (e *env) provider(t *testing.T, account string) *dnsprovider.Provider {
	t.Helper()
	p, err := e.svc.Create(ctx, client, e.admin, dnsprovider.Input{Name: "CF " + account, Kind: "cloudflare", APIToken: "secret-token-1", AccountID: &account})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProvidersAreSealedAndAdminOnly(t *testing.T) {
	e := newEnv(t)
	empty := ""
	p, err := e.svc.Create(ctx, client, e.admin, dnsprovider.Input{Name: "Main", Kind: "cloudflare", APIToken: "secret-token-1", AccountID: &empty})
	if err != nil || p.Zones != 0 || p.Kind != "cloudflare" {
		t.Fatalf("create: %+v %v", p, err)
	}
	var raw string
	e.db.R.QueryRowContext(ctx, `SELECT CAST(token_sealed AS TEXT) FROM dns_providers`).Scan(&raw)
	if strings.Contains(raw, "secret-token-1") {
		t.Error("token stored in the clear")
	}
	var leaked int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%secret-token%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("token in the audit log: %d %v", leaked, err)
	}
	var made int
	e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'dns_provider.create'`).Scan(&made)
	if made != 1 {
		t.Errorf("%d create events", made)
	}
	l, _ := e.svc.List(ctx, e.admin)
	if len(l) != 1 || l[0].Name != "Main" {
		t.Errorf("list: %+v", l)
	}
	for name, in := range map[string]dnsprovider.Input{
		"no name":                      {Kind: "cloudflare", APIToken: "x"},
		"bad kind":                     {Name: "X", Kind: "godaddy", APIToken: "x"},
		"route53 token that is no key": {Name: "X", Kind: "route53", APIToken: "AKIAEXAMPLE"},
		"no token":                     {Name: "X", Kind: "cloudflare"},
		"space token":                  {Name: "X", Kind: "cloudflare", APIToken: "a b"},
		"control":                      {Name: "X\x00", Kind: "cloudflare", APIToken: "x"},
	} {
		var ve *validate.Error
		if _, err := e.svc.Create(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	var c *apperr.Conflict
	if _, err := e.svc.Create(ctx, client, e.admin, dnsprovider.Input{Name: "Main", Kind: "cloudflare", APIToken: "y"}); !errors.As(err, &c) || c.Code != "name_taken" {
		t.Errorf("same name twice: %v", err)
	}
	// An empty token on update keeps the saved one.
	if _, err := e.svc.Update(ctx, client, e.admin, p.ID, dnsprovider.Input{Name: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Test(ctx, e.admin, p.ID, ""); err != nil || e.token != "secret-token-1" {
		t.Errorf("test with the saved token: %v %q", err, e.token)
	}
	if _, err := e.svc.Update(ctx, client, e.admin, p.ID, dnsprovider.Input{APIToken: "second-token"}); err != nil {
		t.Fatal(err)
	}
	e.svc.Test(ctx, e.admin, p.ID, "")
	if e.token != "second-token" {
		t.Errorf("the new token was not used: %q", e.token)
	}
	e.svc.Test(ctx, e.admin, p.ID, "typed-token")
	if e.token != "typed-token" {
		t.Errorf("a typed token was not tried: %q", e.token)
	}
	// Customers have none of it.
	for name, err := range map[string]error{
		"list": func() error { _, err := e.svc.List(ctx, e.user); return err }(),
		"create": func() error {
			_, err := e.svc.Create(ctx, client, e.user, dnsprovider.Input{Name: "a", Kind: "cloudflare", APIToken: "x"})
			return err
		}(),
		"test":   func() error { _, err := e.svc.Test(ctx, e.user, p.ID, ""); return err }(),
		"assign": func() error { _, err := e.svc.Assign(ctx, client, e.user, "z", p.ID); return err }(),
		"status": func() error { _, err := e.svc.ZoneStatus(ctx, e.user, "z"); return err }(),
		"delete": e.svc.Delete(ctx, client, e.user, p.ID),
	} {
		if !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s by a customer: %v", name, err)
		}
	}
}

func TestTestSaysWhatWentWrong(t *testing.T) {
	e := newEnv(t)
	p := e.provider(t, "")
	r, err := e.svc.Test(ctx, e.admin, p.ID, "")
	if err != nil || !r.OK || r.State != "ok" {
		t.Fatalf("ok: %+v %v", r, err)
	}
	e.mem.failWith = &dnsprovider.Error{Kind: dnsprovider.KindBadToken, Detail: "Cloudflare refused the token"}
	if r, _ = e.svc.Test(ctx, e.admin, p.ID, ""); r.OK || r.State != "bad_token" || !strings.Contains(r.Detail, "refused") {
		t.Errorf("bad token: %+v", r)
	}
	e.mem.failWith = &dnsprovider.Error{Kind: dnsprovider.KindUnreachable, Detail: "could not be reached"}
	if r, _ = e.svc.Test(ctx, e.admin, p.ID, ""); r.State != "unreachable" {
		t.Errorf("unreachable: %+v", r)
	}
	if _, err := e.svc.Test(ctx, e.admin, "nope", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown provider: %v", err)
	}
}

func TestSyncPushesTheRecordsAndTouchesOnlyItsOwn(t *testing.T) {
	e := newEnv(t, "example.com")
	z := e.zone(t, "example.com",
		store.ZoneRecord{Name: "example.com", Type: "A", TTL: 3600, Content: "192.0.2.1"},
		store.ZoneRecord{Name: "www.example.com", Type: "CNAME", TTL: 300, Content: "example.com."},
		store.ZoneRecord{Name: "example.com", Type: "MX", TTL: 300, Content: "10 mail.example.com."},
		store.ZoneRecord{Name: "example.com", Type: "TXT", TTL: 300, Content: `"v=spf1 -all"`},
		store.ZoneRecord{Name: "example.com", Type: "TLSA", TTL: 300, Content: "3 1 1 abcd"},
	)
	// Something made by hand at the provider, and a record of ours that is gone from the panel.
	e.mem.recs["rz-example.com"] = []dnsprovider.Rec{
		{ID: "h1", Name: "hand.example.com", Type: "A", Content: "192.0.2.77", TTL: 1},
		{ID: "o1", Name: "old.example.com", Type: "A", Content: "192.0.2.66", TTL: 300, Comment: dnsprovider.Marker},
	}
	p := e.provider(t, "")
	st, err := e.svc.Assign(ctx, client, e.admin, z.ID, p.ID)
	if err != nil || !st.Assigned || st.JobID == "" || st.Provider != "CF" {
		t.Fatalf("assign: %+v %v", st, err)
	}
	if js, _ := e.q.List(ctx, jobs.ListFilter{Status: jobs.StatusQueued, Kind: dnsprovider.JobSync}); len(js) != 1 {
		t.Fatalf("queued jobs: %d", len(js))
	}
	res, err := e.svc.Sync(ctx, z.ID)
	if err != nil || res.Created != 4 || res.Deleted != 1 || res.Updated != 0 || res.Skipped != 1 || res.Extra != 1 || res.Records != 4 {
		t.Fatalf("sync: %+v %v", res, err)
	}
	recs := e.mem.recs["rz-example.com"]
	if len(recs) != 5 { // hand + 4 ours
		t.Fatalf("at the provider: %+v", recs)
	}
	var hand, ours int
	for _, r := range recs {
		switch {
		case r.ID == "h1":
			hand++
		case r.Comment == dnsprovider.Marker:
			ours++
		}
		if r.ID == "o1" {
			t.Error("the removed record of ours is still there")
		}
	}
	if hand != 1 || ours != 4 {
		t.Errorf("hand %d ours %d", hand, ours)
	}
	got, _ := e.svc.ZoneStatus(ctx, e.admin, z.ID)
	if got.RemoteZone != "rz-example.com" || len(got.NameServers) != 2 || got.Records != 4 || got.Extra != 1 || got.Skipped != 1 || got.LastAt == nil || got.LastError != "" {
		t.Errorf("status: %+v", got)
	}
	// Nothing changed: nothing is sent.
	e.mem.calls = nil
	if res, err = e.svc.Sync(ctx, z.ID); err != nil || res.Created+res.Updated+res.Deleted != 0 || len(e.mem.calls) != 0 {
		t.Errorf("second sync: %+v %v calls=%v", res, err, e.mem.calls)
	}
	// A record changed in the panel: removed there, added there.
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.UpdateRecord(ctx, tx, &store.ZoneRecord{ID: "example.com-rec0", ZoneID: z.ID, Name: "example.com", Type: "A", TTL: 3600, Content: "192.0.2.2"})
	}); err != nil {
		t.Fatal(err)
	}
	if res, err = e.svc.Sync(ctx, z.ID); err != nil || res.Created != 1 || res.Deleted != 1 {
		t.Errorf("after a change: %+v %v", res, err)
	}
}

func TestSyncNeedsTheZoneAtTheProviderOrAnAccount(t *testing.T) {
	e := newEnv(t)
	z := e.zone(t, "example.com", store.ZoneRecord{Name: "example.com", Type: "A", TTL: 300, Content: "192.0.2.1"})
	p := e.provider(t, "")
	e.svc.Assign(ctx, client, e.admin, z.ID, p.ID)
	if _, err := e.svc.Sync(ctx, z.ID); err == nil || !strings.Contains(err.Error(), "account id") {
		t.Fatalf("missing zone: %v", err)
	}
	if st, _ := e.svc.ZoneStatus(ctx, e.admin, z.ID); !strings.Contains(st.LastError, "example.com") || st.LastAt == nil {
		t.Errorf("the failure is not kept: %+v", st)
	}
	// With an account id the zone is made.
	acct := "acct-9"
	e.svc.Update(ctx, client, e.admin, p.ID, dnsprovider.Input{AccountID: &acct})
	res, err := e.svc.Sync(ctx, z.ID)
	if err != nil || res.Created != 1 || len(e.mem.created) != 1 || e.mem.created[0] != "example.com@acct-9" {
		t.Fatalf("with an account: %+v %v %v", res, err, e.mem.created)
	}
	if st, _ := e.svc.ZoneStatus(ctx, e.admin, z.ID); st.LastError != "" || st.NameServers[0] != "new.ns.example" {
		t.Errorf("status: %+v", st)
	}
	// A provider that is down fails the sync and says why.
	e.mem.failWith = &dnsprovider.Error{Kind: dnsprovider.KindUnreachable, Detail: "could not be reached"}
	if _, err := e.svc.Sync(ctx, z.ID); err == nil {
		t.Error("a down provider did not fail the sync")
	}
	if st, _ := e.svc.ZoneStatus(ctx, e.admin, z.ID); !strings.Contains(st.LastError, "reached") {
		t.Errorf("status: %+v", st)
	}
}

func TestAssigningAndLeaving(t *testing.T) {
	e := newEnv(t, "example.com")
	z := e.zone(t, "example.com", store.ZoneRecord{Name: "example.com", Type: "A", TTL: 300, Content: "192.0.2.1"})
	p := e.provider(t, "")
	var ve *validate.Error
	if _, err := e.svc.Assign(ctx, client, e.admin, z.ID, "nope"); !errors.As(err, &ve) {
		t.Errorf("an unknown provider: %v", err)
	}
	if _, err := e.svc.Assign(ctx, client, e.admin, "nope", p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown zone: %v", err)
	}
	var c *apperr.Conflict
	if _, err := e.svc.SyncNow(ctx, e.admin, z.ID); !errors.As(err, &c) || c.Code != "not_assigned" {
		t.Errorf("sync of a zone not at a provider: %v", err)
	}
	e.svc.Assign(ctx, client, e.admin, z.ID, p.ID)
	// Asked again while the first push waits: no error, no second job.
	if st, err := e.svc.SyncNow(ctx, e.admin, z.ID); err != nil || !st.Assigned {
		t.Errorf("a second ask while one waits: %+v %v", st, err)
	}
	if js, _ := e.q.List(ctx, jobs.ListFilter{Status: jobs.StatusQueued, Kind: dnsprovider.JobSync}); len(js) != 1 {
		t.Errorf("%d queued pushes", len(js))
	}
	e.svc.Sync(ctx, z.ID)
	l, _ := e.svc.List(ctx, e.admin)
	if l[0].Zones != 1 {
		t.Errorf("zones at the provider: %d", l[0].Zones)
	}
	if err := e.svc.Delete(ctx, client, e.admin, p.ID); !errors.As(err, &c) || c.Code != "in_use" {
		t.Errorf("deleting a provider in use: %v", err)
	}
	// ZoneChanged queues a sync only for a zone kept at a provider.
	before, _ := e.q.List(ctx, jobs.ListFilter{Status: jobs.StatusQueued, Kind: dnsprovider.JobSync})
	other := e.zone(t, "other.com")
	e.svc.ZoneChanged(ctx, other.ID, "acc")
	e.svc.ZoneChanged(ctx, z.ID, "acc")
	e.svc.ZoneChanged(ctx, z.ID, "acc") // coalesced
	after, _ := e.q.List(ctx, jobs.ListFilter{Status: jobs.StatusQueued, Kind: dnsprovider.JobSync})
	if len(after)-len(before) > 1 {
		t.Errorf("queued %d new syncs, want at most 1", len(after)-len(before))
	}
	// Leaving without cleanup keeps the records there; with cleanup removes ours only.
	e.mem.recs["rz-example.com"] = append(e.mem.recs["rz-example.com"], dnsprovider.Rec{ID: "hand", Name: "hand.example.com", Type: "A", Content: "192.0.2.50", TTL: 1})
	if err := e.svc.Detach(ctx, client, e.admin, z.ID, true); err != nil {
		t.Fatal(err)
	}
	if left := e.mem.recs["rz-example.com"]; len(left) != 1 || left[0].ID != "hand" {
		t.Errorf("after a cleanup: %+v", left)
	}
	if st, _ := e.svc.ZoneStatus(ctx, e.admin, z.ID); st.Assigned {
		t.Error("still assigned")
	}
	if err := e.svc.Detach(ctx, client, e.admin, z.ID, true); err != nil {
		t.Errorf("detaching twice: %v", err)
	}
	if err := e.svc.Delete(ctx, client, e.admin, p.ID); err != nil {
		t.Errorf("deleting the unused provider: %v", err)
	}
}

func TestSyncOfAGoneZoneIsQuiet(t *testing.T) {
	e := newEnv(t)
	if res, err := e.svc.Sync(ctx, "gone"); err != nil || res.Created != 0 {
		t.Errorf("a removed zone: %+v %v", res, err)
	}
	z := e.zone(t, "example.com")
	if res, err := e.svc.Sync(ctx, z.ID); err != nil || res.Zone != "example.com" {
		t.Errorf("a zone not at a provider: %+v %v", res, err)
	}
}
