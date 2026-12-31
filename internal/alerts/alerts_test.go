package alerts_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/alerts"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.1"}
	admin  = &auth.Principal{Login: &store.Login{ID: "root", Role: store.RoleAdmin}, Session: &store.Session{}}
)

// agent is the fake agent with a server status and an outage the test sets.
type agent struct {
	*agentrpc.Fake
	mu    sync.Mutex
	used  uint64 // of 100 GiB on /
	load5 float64
	down  bool
}

func (a *agent) ServerStatus(ctx context.Context, req *agentv1.ServerStatusRequest, o ...grpc.CallOption) (*agentv1.ServerStatusResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.down {
		return nil, status.Error(codes.Unavailable, "connection refused")
	}
	r, _ := a.Fake.ServerStatus(ctx, req, o...)
	r.Disks[0].Used, r.Disks[0].Total = a.used<<30, 100<<30
	r.Load5, r.Cores = a.load5, 4
	return r, nil
}

func (a *agent) ServiceStatus(ctx context.Context, req *agentv1.ServiceStatusRequest, o ...grpc.CallOption) (*agentv1.ServiceStatusResponse, error) {
	a.mu.Lock()
	down := a.down
	a.mu.Unlock()
	if down {
		return nil, status.Error(codes.Unavailable, "connection refused")
	}
	return a.Fake.ServiceStatus(ctx, req, o...)
}

func (a *agent) set(f func(*agent)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(a)
}

type mailer struct {
	mu   sync.Mutex
	sent []string
}

func (m *mailer) Send(_ context.Context, _, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, to+" | "+subject+" | "+body)
	return nil
}

func (m *mailer) all() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

type env struct {
	svc   *alerts.Service
	db    *store.DB
	q     *jobs.Queue
	agent *agent
	mail  *mailer
	now   time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	rec := audit.NewRecorder(db)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pl := plans.NewService(db, rec)
	if err := pl.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	q := jobs.NewQueue(db)
	ag := &agent{Fake: agentrpc.NewFake(), used: 40, load5: 1}
	m := &mailer{}
	e := &env{db: db, q: q, agent: ag, mail: m, now: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)}
	e.svc = alerts.NewService(db, rec, q, ag, pl, box, m, alerts.Info{
		Hostname: func(context.Context) string { return "host.example" },
		PanelURL: func(context.Context) string { return "https://host.example:2443" },
		From:     func(context.Context) string { return "xcp@host.example" },
	}, log)
	e.svc.Now = func() time.Time { return e.now }
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	e.svc.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return e
}

func (e *env) check(t *testing.T) alerts.Result {
	t.Helper()
	e.now = e.now.Add(5 * time.Minute)
	r, err := e.svc.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) open(t *testing.T) map[string]alerts.View {
	t.Helper()
	o, err := e.svc.List(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]alerts.View{}
	for _, a := range o.Open {
		out[a.Kind+"/"+a.Key] = a
	}
	return out
}

func (e *env) waitMail(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for len(e.mail.all()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("want %d mails, have %q", n, e.mail.all())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return e.mail.all()
}

func field(err error) string {
	var ve *validate.Error
	if errors.As(err, &ve) {
		return ve.Field
	}
	return ""
}

func TestCheckOpensAndResolves(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.SaveContact(ctx, client, admin, "", alerts.ContactInput{Name: "ops", Channel: alerts.ChannelEmail, To: "ops@example.com", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveContact(ctx, client, admin, "", alerts.ContactInput{Name: "disk only", Channel: alerts.ChannelEmail, To: "disk@example.com", Kinds: []string{alerts.KindDisk}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if r := e.check(t); r.Found != 0 || len(r.Failed) != 0 {
		t.Fatalf("a healthy server: %+v", r)
	}
	set := alerts.DefaultSettings()
	set.AutoRestart = false // TestAutoRestart has those
	if _, err := e.svc.SaveSettings(ctx, client, admin, set); err != nil {
		t.Fatal(err)
	}

	// A stopped service: seen once, nothing; twice, an alert and a mail.
	if _, err := e.agent.ServiceAction(ctx, &agentv1.ServiceActionRequest{Service: "web", Action: agentv1.ServiceActionKind_SERVICE_ACTION_KIND_STOP}); err != nil {
		t.Fatal(err)
	}
	if r := e.check(t); r.Found != 1 || len(r.Opened) != 0 {
		t.Fatalf("first sighting: %+v", r)
	}
	if r := e.check(t); len(r.Opened) != 1 {
		t.Fatalf("second sighting: %+v", r)
	}
	a, ok := e.open(t)["service_down/web"]
	if !ok || a.Severity != alerts.Critical {
		t.Fatalf("open: %+v", e.open(t))
	}
	sent := e.waitMail(t, 1)
	if !strings.HasPrefix(sent[0], "ops@example.com | [host.example] CRITICAL: Service web is not running | ") || !strings.Contains(sent[0], "https://host.example:2443/alerts") {
		t.Errorf("mail %q", sent[0])
	}
	e.check(t) // still down: no new mail
	time.Sleep(100 * time.Millisecond)
	if n := len(e.mail.all()); n != 1 {
		t.Errorf("repeated: %d mails", n)
	}

	// The agent goes away: the service alert stays, the agent's opens.
	e.agent.set(func(a *agent) { a.down = true })
	e.check(t)
	r := e.check(t)
	open := e.open(t)
	if _, ok := open["service_down/agent"]; !ok {
		t.Errorf("agent down: %+v %+v", r, open)
	}
	if _, ok := open["service_down/web"]; !ok {
		t.Error("the web alert was resolved while the agent was away")
	}
	e.agent.set(func(a *agent) { a.down = false })
	if _, err := e.agent.ServiceAction(ctx, &agentv1.ServiceActionRequest{Service: "web", Action: agentv1.ServiceActionKind_SERVICE_ACTION_KIND_START}); err != nil {
		t.Fatal(err)
	}
	if r := e.check(t); len(r.Resolved) != 2 {
		t.Fatalf("back: %+v", r)
	}
	if len(e.open(t)) != 0 {
		t.Errorf("still open: %+v", e.open(t))
	}
	sent = e.waitMail(t, 4) // web, agent opened; both resolved
	if !strings.Contains(strings.Join(sent, "\n"), "Resolved: Service web is not running") {
		t.Errorf("mails %q", sent)
	}
	for _, m := range sent {
		if strings.HasPrefix(m, "disk@") {
			t.Errorf("the disk-only contact got %q", m)
		}
	}

	// A disk filling up: a warning, then critical (told again).
	before := len(e.mail.all())
	e.agent.set(func(a *agent) { a.used = 93 })
	e.check(t)
	e.check(t)
	if a := e.open(t)["disk_full//"]; a.Severity != alerts.Warning || !strings.Contains(a.Subject, "93 %") {
		t.Fatalf("disk: %+v", e.open(t))
	}
	e.agent.set(func(a *agent) { a.used = 99 })
	e.check(t)
	if a := e.open(t)["disk_full//"]; a.Severity != alerts.Critical {
		t.Fatalf("disk worse: %+v", a)
	}
	sent = e.waitMail(t, before+4) // two contacts, opened and worse
	if !strings.Contains(strings.Join(sent[before:], "\n"), "disk@example.com | [host.example] CRITICAL: Disk / is 99 % full") {
		t.Errorf("mails %q", sent[before:])
	}

	// Switched off: its alert resolves.
	set = alerts.DefaultSettings()
	set.AutoRestart = false
	set.Off = []string{alerts.KindDisk}
	if _, err := e.svc.SaveSettings(ctx, client, admin, set); err != nil {
		t.Fatal(err)
	}
	if r := e.check(t); len(r.Resolved) != 1 || len(e.open(t)) != 0 {
		t.Errorf("off: %+v", r)
	}
}

func TestChecks(t *testing.T) {
	e := newEnv(t)
	e.agent.set(func(a *agent) { a.load5 = 9 })
	now := e.now
	// A failed backup, banned addresses, a certificate that was not renewed.
	if _, err := e.db.W.Exec(`INSERT INTO backups (id, account_id, username, kind, status, file, size, sha256, detail, job_id, created_at, finished_at)
		VALUES ('b1', NULL, 'alice', 'manual', 'failed', '', 0, '', 'disk full', '', ?, ?)`, store.FormatTime(now), store.FormatTime(now)); err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		if err := store.InsertBan(ctx, e.db.W, &store.FWBan{ID: "ban" + string(rune('a'+i)), IP: "203.0.113." + string(rune('1'+i%9)), Reason: "ssh", Source: "ssh", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.W.Exec(`INSERT INTO certificates (id, domain_id, source, names, issuer, not_before, not_after, cert_pem, key_enc, created_at)
		VALUES ('c1', NULL, 'acme', '["host.example"]', 'Fake', ?, ?, '', x'00', ?)`, store.FormatTime(now.AddDate(0, -2, 0)), store.FormatTime(now.AddDate(0, 0, 2)), store.FormatTime(now)); err != nil {
		t.Fatal(err)
	}
	e.svc.Updates = func(context.Context) (string, bool, error) { return "v1.4.0", true, nil }
	e.check(t)
	e.check(t)
	open := e.open(t)
	for k, sev := range map[string]string{
		"high_load/load": alerts.Warning, "backup_failure/backups": alerts.Critical, "brute_force/bans": alerts.Warning,
		"ssl_expiry/certificates": alerts.Critical, "update_available/v1.4.0": alerts.Warning,
	} {
		if a, ok := open[k]; !ok || a.Severity != sev {
			t.Errorf("%s: %+v", k, a)
		}
	}
	if a := open["backup_failure/backups"]; !strings.Contains(a.Detail, "alice") {
		t.Errorf("backup detail %q", a.Detail)
	}
	// A day later the backup and the bans are old news.
	e.now = e.now.Add(25 * time.Hour)
	if r := e.check(t); len(r.Resolved) < 2 {
		t.Errorf("a day later: %+v", r)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	for name, mod := range map[string]func(*alerts.Settings){
		"disk_percent":  func(s *alerts.Settings) { s.DiskPercent = 99 },
		"load_per_core": func(s *alerts.Settings) { s.LoadPerCore = 0 },
		"mail_queue":    func(s *alerts.Settings) { s.MailQueue = 5000 },
		"ssl_days":      func(s *alerts.Settings) { s.SSLDays = 30 },
		"bans_per_hour": func(s *alerts.Settings) { s.BansPerHour = 0 },
		"off":           func(s *alerts.Settings) { s.Off = []string{"nope"} },
	} {
		s := alerts.DefaultSettings()
		mod(&s)
		if _, err := e.svc.SaveSettings(ctx, client, admin, s); field(err) != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.GetSettings(ctx, &auth.Principal{Login: &store.Login{Role: store.RoleUser}}); err == nil {
		t.Error("a customer read the settings")
	}
}

func TestContacts(t *testing.T) {
	e := newEnv(t)
	for name, in := range map[string]alerts.ContactInput{
		"name":    {Channel: alerts.ChannelEmail, To: "a@example.com"},
		"channel": {Name: "x", Channel: "pager"},
		"to":      {Name: "x", Channel: alerts.ChannelEmail, To: "nobody"},
		"url":     {Name: "x", Channel: alerts.ChannelWebhook, URL: "http://example.com/hook"},
		"kinds":   {Name: "x", Channel: alerts.ChannelEmail, To: "a@example.com", Kinds: []string{"nope"}},
		"token":   {Name: "x", Channel: alerts.ChannelTelegram, Token: "nope", Chat: "1"},
		"chat":    {Name: "x", Channel: alerts.ChannelTelegram, Token: "123456:" + strings.Repeat("a", 35), Chat: "x y"},
	} {
		if _, err := e.svc.SaveContact(ctx, client, admin, "", in); field(err) != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, bad := range []struct{ channel, url string }{
		{alerts.ChannelSlack, "https://example.com/services/x"},
		{alerts.ChannelDiscord, "https://discord.com/other"},
	} {
		if _, err := e.svc.SaveContact(ctx, client, admin, "", alerts.ContactInput{Name: "x", Channel: bad.channel, URL: bad.url}); field(err) != "url" {
			t.Errorf("%s %s: %v", bad.channel, bad.url, err)
		}
	}
	for _, good := range []alerts.ContactInput{
		{Name: "slack", Channel: alerts.ChannelSlack, URL: "https://hooks.slack.com/services/T0/B0/xyz"},
		{Name: "discord", Channel: alerts.ChannelDiscord, URL: "https://discord.com/api/webhooks/1/abc"},
	} {
		c, err := e.svc.SaveContact(ctx, client, admin, "", good)
		if err != nil || strings.Contains(c.Hint, "xyz") || strings.Contains(c.Hint, "abc") {
			t.Errorf("%s: %+v %v", good.Name, c, err)
		}
	}

	// A webhook with a signature, through a TLS server.
	var got struct {
		sig, event string
		body       []byte
	}
	var mu sync.Mutex
	hook := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got.body, _ = io.ReadAll(r.Body)
		got.sig, got.event = r.Header.Get("X-XCP-Signature"), r.Header.Get("X-XCP-Event")
		if strings.Contains(r.URL.Path, "/bot") && !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.Error(w, "nope", http.StatusNotFound)
		}
		if strings.Contains(r.URL.Path, "/bot123456:") {
			http.Error(w, `{"ok":false,"description":"Forbidden: bot was blocked"}`, http.StatusForbidden)
		}
	}))
	defer hook.Close()
	e.svc.HTTP, e.svc.TelegramAPI = hook.Client(), hook.URL
	c, err := e.svc.SaveContact(ctx, client, admin, "", alerts.ContactInput{Name: "hook", Channel: alerts.ChannelWebhook, URL: hook.URL + "/x?key=secret1", Secret: "s3cret", Enabled: true})
	if err != nil || strings.Contains(c.Hint, "secret1") {
		t.Fatalf("%+v %v", c, err)
	}
	jobID, err := e.svc.TestContact(ctx, admin, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, e.q, jobID)
	if j.Status != jobs.StatusSucceeded {
		t.Fatalf("test webhook: %s", j.Error)
	}
	mu.Lock()
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(got.body)
	var m map[string]any
	_ = json.Unmarshal(got.body, &m)
	if got.sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) || got.event != "test" || m["server"] != "host.example" {
		t.Errorf("webhook %q %q %s", got.sig, got.event, got.body)
	}
	mu.Unlock()

	// Changing the name keeps the stored destination.
	if c2, err := e.svc.SaveContact(ctx, client, admin, c.ID, alerts.ContactInput{Name: "hook 2", Channel: alerts.ChannelWebhook, Enabled: true}); err != nil || c2.Hint != c.Hint {
		t.Fatalf("rename: %+v %v", c2, err)
	}
	jobID, _ = e.svc.TestContact(ctx, admin, c.ID)
	if j := waitJob(t, e.q, jobID); j.Status != jobs.StatusSucceeded {
		t.Errorf("after rename: %s", j.Error)
	}

	// Telegram: a refusal says why, without the token.
	token := "123456:" + strings.Repeat("b", 35)
	tg, err := e.svc.SaveContact(ctx, client, admin, "", alerts.ContactInput{Name: "tg", Channel: alerts.ChannelTelegram, Token: token, Chat: "-100123", Enabled: true})
	if err != nil || tg.Hint != "chat -100123" {
		t.Fatalf("%+v %v", tg, err)
	}
	jobID, _ = e.svc.TestContact(ctx, admin, tg.ID)
	j = waitJob(t, e.q, jobID)
	if j.Status != jobs.StatusFailed || !strings.Contains(j.Error, "bot was blocked") || strings.Contains(j.Error, strings.Repeat("b", 35)) {
		t.Errorf("telegram: %s %q", j.Status, j.Error)
	}

	list, err := e.svc.Contacts(ctx, admin)
	if err != nil || len(list) != 4 {
		t.Fatalf("%+v %v", list, err)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "s3cret") || strings.Contains(string(raw), "secret1") || strings.Contains(string(raw), strings.Repeat("b", 35)) {
		t.Errorf("secrets in the list: %s", raw)
	}
	if err := e.svc.DeleteContact(ctx, client, admin, tg.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteContact(ctx, client, admin, tg.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("twice: %v", err)
	}
}

func waitJob(t *testing.T, q *jobs.Queue, id string) *jobs.Job {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		j, err := q.Get(ctx, id)
		if err == nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAutoRestart(t *testing.T) {
	e := newEnv(t)
	*alerts.RestartWait = 0
	stop := func(id string) {
		if _, err := e.agent.ServiceAction(ctx, &agentv1.ServiceActionRequest{Service: id, Action: agentv1.ServiceActionKind_SERVICE_ACTION_KIND_STOP}); err != nil {
			t.Fatal(err)
		}
	}
	// Restarted: an alert at once (a warning), resolved at the next look.
	stop("web")
	if r := e.check(t); len(r.Opened) != 1 || r.Opened[0] != "Service web was restarted" {
		t.Fatalf("restart: %+v", r)
	}
	if a, ok := e.open(t)["service_down/web:restarted"]; !ok || a.Severity != alerts.Warning {
		t.Errorf("open: %+v", e.open(t))
	}
	if r := e.check(t); len(r.Resolved) != 1 {
		t.Errorf("next look: %+v", r)
	}
	// At most three an hour; then it is left down, critical.
	for range 2 {
		stop("web")
		e.check(t)
	}
	stop("web")
	e.check(t)
	r := e.check(t)
	if a, ok := e.open(t)["service_down/web"]; !ok || a.Severity != alerts.Critical || !strings.Contains(a.Detail, "restarted 3 times") {
		t.Errorf("after three: %+v %+v", r, e.open(t))
	}
	// Left out of restarts: the plain alert after two looks.
	set := alerts.DefaultSettings()
	set.NoRestart = []string{"mta"}
	if _, err := e.svc.SaveSettings(ctx, client, admin, set); err != nil {
		t.Fatal(err)
	}
	stop("mta")
	if r := e.check(t); slices.Contains(r.Opened, "Service mta was restarted") {
		t.Errorf("mta restarted: %+v", r)
	}
	set.NoRestart = []string{"nope"}
	if _, err := e.svc.SaveSettings(ctx, client, admin, set); field(err) != "no_restart" {
		t.Errorf("unknown service: %v", err)
	}
	list, err := e.svc.Restarts(ctx, admin)
	if err != nil || len(list) != 3 || !list[0].OK {
		t.Errorf("restarts: %+v %v", list, err)
	}
}

func TestStoreAlerts(t *testing.T) {
	e := newEnv(t)
	attention, disputes, domains := 2, 0, 0
	e.svc.Store = func(context.Context) (int, int, int, int, error) { return attention, disputes, domains, 0, nil }
	e.check(t)
	e.check(t) // an alert opens when it is found twice in a row
	open := e.open(t)
	if a, ok := open["store/needs_attention"]; !ok || a.Severity != alerts.Warning || !strings.Contains(a.Subject, "2 store order") {
		t.Fatalf("%+v", open)
	}
	if _, ok := open["store/disputes"]; ok {
		t.Fatal("a dispute alert with none disputed")
	}
	disputes, domains = 1, 3
	e.check(t)
	e.check(t)
	open = e.open(t)
	if a := open["store/disputes"]; a.Severity != alerts.Critical {
		t.Fatalf("%+v", a)
	}
	if _, ok := open["store/domains"]; !ok {
		t.Fatal("no domains alert")
	}
	attention, disputes, domains = 0, 0, 0 // fixed: they resolve by themselves
	e.check(t)
	e.check(t)
	for k := range e.open(t) {
		if strings.HasPrefix(k, "store/") {
			t.Fatalf("%s is still open", k)
		}
	}
}

func TestFailedJobAlerts(t *testing.T) {
	e := newEnv(t)
	at := store.FormatTime(e.now.Add(-time.Hour))
	old := store.FormatTime(e.now.Add(-48 * time.Hour))
	for i, row := range []struct{ kind, status, when, err string }{
		{"billing.mail", "failed", at, "smtp: connection refused"},
		{"billing.mail", "failed", at, "smtp: connection refused"},
		{"backup.copy", "failed", old, "too old to count"},
		{"backup.copy", "succeeded", at, ""},
	} {
		if _, err := e.db.W.ExecContext(ctx, `INSERT INTO jobs (id, kind, status, run_after, created_at, finished_at, error) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			fmt.Sprint("J", i), row.kind, row.status, row.when, row.when, row.when, row.err); err != nil {
			t.Fatal(err)
		}
	}
	e.check(t)
	e.check(t)
	open := e.open(t)
	a, ok := open["job_failed/billing.mail"]
	if !ok || !strings.Contains(a.Subject, "2 billing.mail") || !strings.Contains(a.Detail, "connection refused") {
		t.Fatalf("%+v", open)
	}
	if _, ok := open["job_failed/backup.copy"]; ok {
		t.Fatal("an old or succeeded job opened an alert")
	}
}
