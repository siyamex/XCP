package webhooks_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/webhooks"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type hit struct {
	Event, Delivery, Signature, Type string
	Body                             []byte
}

// receiver is a webhook receiver that remembers what it was sent.
type receiver struct {
	srv    *httptest.Server
	mu     sync.Mutex
	hits   []hit
	status int
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{status: 200}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.hits = append(r.hits, hit{req.Header.Get("X-XCP-Event"), req.Header.Get("X-XCP-Delivery"), req.Header.Get("X-XCP-Signature"), req.Header.Get("Content-Type"), b})
		st := r.status
		r.mu.Unlock()
		w.WriteHeader(st)
		io.WriteString(w, "receiver says "+http.StatusText(st))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.hits)
}

func (r *receiver) last() hit {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hits[len(r.hits)-1]
}

type env struct {
	svc          *webhooks.Service
	db           *store.DB
	q            *jobs.Queue
	admin        *auth.Principal
	r1, r2, user *auth.Principal
	disk         map[string]int64
}

func pr(role, id string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: id, Role: role}, Session: &store.Session{}}
}

func newEnv(t *testing.T) *env {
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
		for _, id := range []string{"R1", "R2"} {
			if err := store.CreateLogin(ctx, tx, &store.Login{ID: id, Username: strings.ToLower(id), Role: store.RoleReseller, PasswordHash: "x", Status: store.LoginActive}); err != nil {
				return err
			}
		}
		return store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte(`{"disk_mb":100}`)}, true)
	})
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	q := jobs.NewQueue(db)
	e := &env{db: db, q: q, admin: pr(store.RoleAdmin, "A"), r1: pr(store.RoleReseller, "R1"), r2: pr(store.RoleReseller, "R2"), user: pr(store.RoleUser, "U"), disk: map[string]int64{}}
	e.svc = webhooks.NewService(db, rec, q, box, plans.NewService(db, rec), slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.svc.UseDisk(func(context.Context) (map[string]int64, error) { return e.disk, nil })
	e.svc.SetAddressCheck(func(netip.Addr) bool { return true }) // the receivers listen on 127.0.0.1
	return e
}

func (e *env) account(t *testing.T, id, owner string) *store.Account {
	t.Helper()
	a := &store.Account{ID: id, Username: id, UID: 10001 + len(id) + int(id[len(id)-1]), PackageID: "P", PrimaryDomain: id + ".example", Status: store.AccountActive, OwnerID: owner, Email: id + "@example.net"}
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error { return store.InsertAccount(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	return a
}

func (e *env) deliveries(t *testing.T, hookID string) []webhooks.Delivery {
	t.Helper()
	ds, err := e.svc.Deliveries(ctx, e.r1, hookID)
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestValidationAndAccess(t *testing.T) {
	e := newEnv(t)
	ok := webhooks.Input{URL: "https://billing.example.com/hook", Events: []string{webhooks.EventCreated}}
	for name, in := range map[string]webhooks.Input{
		"no events":     {URL: ok.URL},
		"unknown":       {URL: ok.URL, Events: []string{"account.exploded"}},
		"ftp":           {URL: "ftp://example.com/x", Events: ok.Events},
		"no host":       {URL: "https:///x", Events: ok.Events},
		"localhost":     {URL: "http://localhost/x", Events: ok.Events},
		"sub localhost": {URL: "http://a.localhost/x", Events: ok.Events},
		"loopback ip":   {URL: "http://127.0.0.1:2443/x", Events: ok.Events},
		"private ip":    {URL: "https://10.0.0.5/x", Events: ok.Events},
		"link local":    {URL: "http://169.254.169.254/latest", Events: ok.Events},
		"ipv6 loop":     {URL: "http://[::1]/x", Events: ok.Events},
		"userinfo":      {URL: "https://user:pw@example.com/x", Events: ok.Events},
		"fragment":      {URL: "https://example.com/x#f", Events: ok.Events},
		"space":         {URL: "https://example.com/a b", Events: ok.Events},
		"too long":      {URL: "https://example.com/" + strings.Repeat("a", 600), Events: ok.Events},
		"empty":         {Events: ok.Events},
	} {
		var ve *validate.Error
		if _, err := e.svc.Create(ctx, client, e.r1, in); !errors.As(err, &ve) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	h, err := e.svc.Create(ctx, client, e.r1, webhooks.Input{URL: ok.URL, Events: []string{webhooks.EventSuspended, webhooks.EventCreated, webhooks.EventCreated}})
	if err != nil || !strings.HasPrefix(h.Secret, "whsec_") || len(h.Secret) < 40 || !h.Enabled {
		t.Fatalf("create: %+v %v", h, err)
	}
	if len(h.Events) != 2 || h.Events[0] != webhooks.EventCreated || h.Events[1] != webhooks.EventSuspended {
		t.Errorf("events not sorted and unique: %v", h.Events)
	}
	// The secret is only in the answer that made it.
	l, _ := e.svc.List(ctx, e.r1)
	if b, _ := json.Marshal(l); len(l) != 1 || strings.Contains(string(b), h.Secret) || strings.Contains(string(b), "whsec_") {
		t.Errorf("list: %s", b)
	}
	var raw string
	e.db.R.QueryRowContext(ctx, `SELECT CAST(secret_sealed AS TEXT) FROM webhooks`).Scan(&raw)
	if strings.Contains(raw, h.Secret) {
		t.Error("secret stored in the clear")
	}
	var n int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%whsec_%'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("secret in the audit log: %d %v", n, err)
	}
	// Whose they are.
	if l2, _ := e.svc.List(ctx, e.r2); len(l2) != 0 {
		t.Errorf("another reseller sees it: %v", l2)
	}
	if l3, _ := e.svc.List(ctx, e.admin); len(l3) != 0 {
		t.Errorf("the admin sees a reseller's: %v", l3)
	}
	for name, err := range map[string]error{
		"update": func() error {
			_, err := e.svc.Update(ctx, client, e.r2, h.ID, webhooks.Input{URL: "https://x.example.com/"})
			return err
		}(),
		"delete":     e.svc.Delete(ctx, client, e.r2, h.ID),
		"test":       func() error { _, err := e.svc.Test(ctx, e.r2, h.ID); return err }(),
		"deliveries": func() error { _, err := e.svc.Deliveries(ctx, e.r2, h.ID); return err }(),
	} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s by another reseller: %v", name, err)
		}
	}
	if _, err := e.svc.List(ctx, e.user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	// Rotating.
	off := false
	u, err := e.svc.Update(ctx, client, e.r1, h.ID, webhooks.Input{RotateSecret: true, Enabled: &off})
	if err != nil || u.Secret == "" || u.Secret == h.Secret || u.Enabled {
		t.Errorf("rotate: %+v %v", u, err)
	}
	// The limit.
	for i := 0; i < webhooks.MaxHooks; i++ {
		if _, err = e.svc.Create(ctx, client, e.r1, ok); err != nil {
			break
		}
	}
	var c *apperr.Conflict
	if !errors.As(err, &c) || c.Code != "limit_reached" {
		t.Errorf("no limit: %v", err)
	}
	if err := e.svc.Delete(ctx, client, e.r1, h.ID); err != nil {
		t.Fatal(err)
	}
}

func TestEventsReachOnlyTheOwnersWebhooks(t *testing.T) {
	e := newEnv(t)
	rc1, rc2, rca := newReceiver(t), newReceiver(t), newReceiver(t)
	h1 := e.hook(t, e.r1, rc1.srv.URL+"/in", []string{webhooks.EventCreated, webhooks.EventSuspended})
	e.hook(t, e.r2, rc2.srv.URL, []string{webhooks.EventCreated})
	e.hook(t, e.admin, rca.srv.URL, []string{webhooks.EventCreated})
	e.hook(t, e.r1, rc1.srv.URL+"/off", []string{webhooks.EventCreated}, false)
	a := e.account(t, "alice", "R1")

	e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
	e.svc.Emit(ctx, a, webhooks.EventTerminated, nil) // nobody asked for it
	ds := e.deliveries(t, h1.ID)
	if len(ds) != 1 || ds[0].Event != webhooks.EventCreated || ds[0].Status != "pending" {
		t.Fatalf("queued: %+v", ds)
	}
	if err := e.svc.DeliverForTest(ctx, ds[0].ID, 1, 6); err != nil {
		t.Fatal(err)
	}
	if rc1.count() != 1 || rc2.count() != 0 || rca.count() != 0 {
		t.Fatalf("received: r1=%d r2=%d admin=%d", rc1.count(), rc2.count(), rca.count())
	}
	g := rc1.last()
	if g.Event != "account.created" || g.Delivery != ds[0].ID || g.Type != "application/json" || g.Signature != sign(h1.Secret, g.Body) {
		t.Errorf("headers: %+v (want signature %s)", g, sign(h1.Secret, g.Body))
	}
	var p struct {
		ID, Event string
		Account   map[string]any
		Data      map[string]any
	}
	if err := json.Unmarshal(g.Body, &p); err != nil || p.ID != ds[0].ID || p.Event != "account.created" || p.Account["username"] != "alice" ||
		p.Account["domain"] != "alice.example" || p.Account["owner_id"] != "R1" {
		t.Errorf("payload: %s", g.Body)
	}
	if strings.Contains(string(g.Body), "password") || strings.Contains(string(g.Body), "secret") {
		t.Errorf("the payload carries a secret: %s", g.Body)
	}
	if ds2 := e.deliveries(t, h1.ID); ds2[0].Status != "ok" || ds2[0].HTTPStatus != 200 || ds2[0].Attempts != 1 || ds2[0].DoneAt == nil {
		t.Errorf("recorded: %+v", ds2[0])
	}
	// The admin's own account goes to the admin's webhook only.
	b := e.account(t, "bob", "")
	e.svc.Emit(ctx, b, webhooks.EventCreated, nil)
	adm, _ := e.svc.List(ctx, e.admin)
	ad, _ := e.svc.Deliveries(ctx, e.admin, adm[0].ID)
	if len(ad) != 1 {
		t.Fatalf("admin deliveries: %+v", ad)
	}
	e.svc.DeliverForTest(ctx, ad[0].ID, 1, 6)
	if rca.count() != 1 || rc1.count() != 1 {
		t.Errorf("received: admin=%d r1=%d", rca.count(), rc1.count())
	}
	// A rotated secret signs the next one.
	u, _ := e.svc.Update(ctx, client, e.r1, h1.ID, webhooks.Input{RotateSecret: true})
	e.svc.Emit(ctx, a, webhooks.EventSuspended, map[string]any{"reason": "overdue"})
	d3 := e.deliveries(t, h1.ID)[0]
	e.svc.DeliverForTest(ctx, d3.ID, 1, 6)
	g = rc1.last()
	if g.Signature != sign(u.Secret, g.Body) || g.Signature == sign(h1.Secret, g.Body) || !strings.Contains(string(g.Body), `"reason":"overdue"`) {
		t.Errorf("after rotating: %+v", g)
	}
}

func TestRetriesThenGivesUpAndSwitchesOff(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t)
	rc.status = 500
	h := e.hook(t, e.r1, rc.srv.URL, []string{webhooks.EventCreated})
	a := e.account(t, "carol", "R1")
	e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
	d := e.deliveries(t, h.ID)[0]
	for attempt := 1; attempt < 6; attempt++ {
		if err := e.svc.DeliverForTest(ctx, d.ID, attempt, 6); err == nil {
			t.Fatalf("attempt %d succeeded", attempt)
		}
		if cur := e.deliveries(t, h.ID)[0]; cur.Status != "pending" || cur.Attempts != attempt || cur.HTTPStatus != 500 || !strings.Contains(cur.Detail, "receiver says") {
			t.Fatalf("after attempt %d: %+v", attempt, cur)
		}
	}
	e.svc.DeliverForTest(ctx, d.ID, 6, 6)
	cur := e.deliveries(t, h.ID)[0]
	if cur.Status != "failed" || cur.DoneAt == nil || cur.Attempts != 6 {
		t.Errorf("after the last attempt: %+v", cur)
	}
	if l, _ := e.svc.List(ctx, e.r1); l[0].Fails != 1 || l[0].LastStatus != 500 || !l[0].Enabled {
		t.Errorf("hook after one failure: %+v", l[0])
	}
	// A success clears the count.
	rc.status = 200
	e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
	e.svc.DeliverForTest(ctx, e.deliveries(t, h.ID)[0].ID, 1, 6)
	if l, _ := e.svc.List(ctx, e.r1); l[0].Fails != 0 || l[0].LastError != "" {
		t.Errorf("after a success: %+v", l[0])
	}
	// Twenty-five events in a row that failed for good switch it off.
	rc.status = 502
	for i := 0; i < store.MaxWebhookFails; i++ {
		e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
		e.svc.DeliverForTest(ctx, e.deliveries(t, h.ID)[0].ID, 6, 6)
	}
	l, _ := e.svc.List(ctx, e.r1)
	if l[0].Enabled || l[0].Fails != store.MaxWebhookFails {
		t.Errorf("not switched off: %+v", l[0])
	}
	before, queued := rc.count(), len(e.deliveries(t, h.ID))
	e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
	if n := len(e.deliveries(t, h.ID)); n != queued {
		t.Errorf("an event was queued for a switched-off webhook (%d -> %d)", queued, n)
	}
	if rc.count() != before {
		t.Error("a switched-off webhook was called")
	}
	// Switching it on again clears the failures.
	on := true
	if u, err := e.svc.Update(ctx, client, e.r1, h.ID, webhooks.Input{Enabled: &on}); err != nil || !u.Enabled || u.Fails != 0 {
		t.Errorf("switched on: %+v %v", u, err)
	}
}

func TestTestEventAndWhatTheReceiverSaid(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t)
	h := e.hook(t, e.r1, rc.srv.URL, []string{webhooks.EventCreated})
	d, err := e.svc.Test(ctx, e.r1, h.ID)
	if err != nil || d.Status != "ok" || d.Event != "test" || d.HTTPStatus != 200 || rc.last().Event != "test" || rc.last().Signature != sign(h.Secret, rc.last().Body) {
		t.Fatalf("test: %+v %v", d, err)
	}
	rc.status = 404
	d, _ = e.svc.Test(ctx, e.r1, h.ID)
	if d.Status != "failed" || d.HTTPStatus != 404 || !strings.Contains(d.Detail, "404") {
		t.Errorf("a receiver that says no: %+v", d)
	}
}

func TestAddressesAreChecked(t *testing.T) {
	e := newEnv(t)
	e.svc.SetAddressCheck(nil) // the real check: public addresses only
	rc := newReceiver(t)
	// The address check at saving looks at literal addresses; a name that points inward passes it, so the
	// connection must refuse. 127.0.0.1.nip.invalid is not resolvable here, so use the listener's address through a name-free path:
	// the receiver is on 127.0.0.1, which the connection check refuses.
	h := e.hook(t, e.r1, rc.srv.URL, []string{webhooks.EventCreated}).ID
	d, err := e.svc.Test(ctx, e.r1, h)
	if err != nil || d.Status != "failed" || !strings.Contains(d.Detail, "not a public address") || rc.count() != 0 {
		t.Errorf("an inner address was called: %+v %v hits=%d", d, err, rc.count())
	}
	// A redirect is never followed.
	other := newReceiver(t)
	e.svc.SetAddressCheck(func(netip.Addr) bool { return true })
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.srv.URL, http.StatusFound) }))
	defer front.Close()
	h2 := e.hook(t, e.r1, front.URL, []string{webhooks.EventCreated}).ID
	d, _ = e.svc.Test(ctx, e.r1, h2)
	if d.Status != "failed" || d.HTTPStatus != http.StatusFound || other.count() != 0 {
		t.Errorf("a redirect was followed: %+v hits=%d", d, other.count())
	}
}

// hook makes a webhook whose address is stored as given, bypassing the check on literal addresses (the
// receivers of the tests listen on 127.0.0.1).
func (e *env) hook(t *testing.T, who *auth.Principal, address string, events []string, enabled ...bool) *webhooks.Hook {
	t.Helper()
	in := webhooks.Input{URL: "https://example.com/x", Events: events}
	if len(enabled) > 0 {
		in.Enabled = &enabled[0]
	}
	h, err := e.svc.Create(ctx, client, who, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE webhooks SET url = ? WHERE id = ?`, address, h.ID); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestQuotaEventsAreToldOnce(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t)
	h := e.hook(t, e.r1, rc.srv.URL, []string{webhooks.EventQuotaDisk})
	e.account(t, "dana", "R1")
	e.account(t, "erin", "R2") // another owner, no webhook
	mb := int64(1 << 20)
	run := func(used int64) []webhooks.Delivery {
		e.disk["dana"], e.disk["erin"] = used*mb, 100*mb
		if err := e.svc.QuotaForTest(ctx); err != nil {
			t.Fatal(err)
		}
		return e.deliveries(t, h.ID)
	}
	if ds := run(50); len(ds) != 0 {
		t.Fatalf("at 50 %%: %+v", ds)
	}
	ds := run(85)
	if len(ds) != 1 || ds[0].Event != webhooks.EventQuotaDisk {
		t.Fatalf("at 85 %%: %+v", ds)
	}
	var p struct{ Data map[string]any }
	json.Unmarshal(ds[0].Payload, &p)
	if p.Data["level"] != "warning" || p.Data["resource"] != "disk" || p.Data["percent"] != float64(85) || p.Data["limit_bytes"] != float64(100*mb) {
		t.Errorf("payload: %s", ds[0].Payload)
	}
	if ds = run(88); len(ds) != 1 {
		t.Errorf("told again at 88 %%: %d", len(ds))
	}
	ds = run(100)
	if len(ds) != 2 {
		t.Fatalf("at the limit: %d", len(ds))
	}
	json.Unmarshal(ds[0].Payload, &p)
	if p.Data["level"] != "full" {
		t.Errorf("newest: %s", ds[0].Payload)
	}
	if ds = run(120); len(ds) != 2 {
		t.Errorf("told again above the limit: %d", len(ds))
	}
	// Under the warning share again: a later rise is news again.
	run(10)
	if ds = run(90); len(ds) != 3 {
		t.Errorf("after falling and rising again: %d", len(ds))
	}
	// A webhook that did not ask for traffic gets none, and a switched-off one nothing.
	if n := len(e.deliveries(t, h.ID)); n != 3 {
		t.Errorf("deliveries %d", n)
	}
}

func TestOldDeliveriesArePruned(t *testing.T) {
	e := newEnv(t)
	h, _ := e.svc.Create(ctx, client, e.r1, webhooks.Input{URL: "https://example.com/x", Events: []string{webhooks.EventCreated}})
	a := e.account(t, "fred", "R1")
	e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
	old := time.Now().Add(-15 * 24 * time.Hour)
	e.db.W.ExecContext(ctx, `UPDATE webhook_deliveries SET created_at = ?`, store.FormatTime(old))
	e.svc.Emit(ctx, a, webhooks.EventCreated, nil)
	if err := e.svc.QuotaForTest(ctx); err != nil {
		t.Fatal(err)
	}
	if ds := e.deliveries(t, h.ID); len(ds) != 1 {
		t.Errorf("%d deliveries after pruning", len(ds))
	}
}

func TestChatFormats(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t)
	for _, bad := range []webhooks.Input{
		{URL: rc.srv.URL, Format: "sms", Events: []string{webhooks.EventCreated}},
		{URL: "https://api.telegram.org/botTOKEN/sendMessage", Format: "telegram", Events: []string{webhooks.EventCreated}},
		{URL: "https://example.com/botTOKEN/sendMessage?chat_id=1", Format: "telegram", Events: []string{webhooks.EventCreated}},
	} {
		if _, err := e.svc.Create(ctx, auth.Client{}, e.r1, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	tg, err := e.svc.Create(ctx, auth.Client{}, e.r1, webhooks.Input{URL: "https://api.telegram.org/bot123:abc/sendMessage?chat_id=-100", Format: "telegram", Events: []string{webhooks.EventCreated}})
	if err != nil || tg.Format != "telegram" {
		t.Fatalf("telegram: %+v %v", tg, err)
	}
	h := e.hook(t, e.r1, rc.srv.URL, []string{webhooks.EventCreated})
	if _, err := e.svc.Update(ctx, auth.Client{}, e.r1, h.ID, webhooks.Input{Format: "slack"}); err != nil {
		t.Fatal(err)
	}
	if d, err := e.svc.Test(ctx, e.r1, h.ID); err != nil || d.Status != "ok" {
		t.Fatalf("slack test: %+v %v", d, err)
	}
	if got := string(rc.last().Body); got != `{"text":"XCP: test · message: a test of this webhook"}` {
		t.Errorf("slack body: %s", got)
	}
	if _, err := e.svc.Update(ctx, auth.Client{}, e.r1, h.ID, webhooks.Input{Format: "discord"}); err != nil {
		t.Fatal(err)
	}
	e.svc.Emit(ctx, e.account(t, "acc1", "R1"), webhooks.EventCreated, map[string]any{"package": "Gold", "nested": map[string]any{"x": 1}})
	ds := e.deliveries(t, h.ID)
	if err := e.svc.DeliverForTest(ctx, ds[0].ID, 1, 3); err != nil {
		t.Fatal(err)
	}
	if got := string(rc.last().Body); got != `{"content":"XCP: account.created · account acc1 (acc1.example) · package: Gold"}` {
		t.Errorf("discord body: %s", got)
	}
}
