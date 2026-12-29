package serverinfo_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/serverinfo"
	"github.com/siyamex/XCP/internal/store"
)

// parseMetrics checks the text exposition format and returns the series by
// name{labels}: each family has one HELP and one TYPE line before its
// samples, samples of a family are together, no series twice.
func parseMetrics(t *testing.T, text string) map[string]string {
	t.Helper()
	series := map[string]string{}
	help, typ, done := map[string]int{}, map[string]int{}, map[string]bool{}
	current := ""
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "# HELP "):
			help[strings.Fields(line)[2]]++
		case strings.HasPrefix(line, "# TYPE "):
			f := strings.Fields(line)
			typ[f[2]]++
			if current != "" && current != f[2] {
				done[current] = true
			}
			current = f[2]
			if done[current] {
				t.Errorf("family %s is split", current)
			}
		default:
			i := strings.LastIndex(line, " ")
			key, val := line[:i], line[i+1:]
			name, _, _ := strings.Cut(key, "{")
			if name != current {
				t.Errorf("sample %q outside its family %q", line, current)
			}
			if !slices.Contains(serverinfo.MetricFamilies, name) {
				t.Errorf("%s is not in MetricFamilies", name)
			}
			if _, dup := series[key]; dup {
				t.Errorf("series %s twice", key)
			}
			series[key] = val
		}
	}
	for n, c := range help {
		if c != 1 || typ[n] != 1 {
			t.Errorf("family %s: %d HELP, %d TYPE", n, c, typ[n])
		}
	}
	return series
}

func TestMetrics(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Metrics(ctx, e.user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("a customer: %v", err)
	}
	now := time.Now()
	e.svc.Now = func() time.Time { return now }
	text, err := e.svc.Metrics(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	s := parseMetrics(t, text)
	for key, want := range map[string]string{
		`xcp_agent_up`:                  "1",
		`xcp_cpu_cores`:                 "4",
		`xcp_cpu_usage_ratio`:           "0.125",
		`xcp_load_average{period="5m"}`: "0.4",
		`xcp_memory_available_bytes`:    "6.442450944e+09",
		`xcp_filesystem_used_bytes{mount="/",device="/dev/fake1",fstype="ext4"}`: "4.294967296e+10",
		`xcp_network_transmit_bytes_total{interface="eth0"}`:                     "2.147483648e+09",
		`xcp_account_disk_bytes{account="alice"}`:                                "5.36870912e+09",
		`xcp_uptime_seconds`:            "5400",
		`xcp_build_info{version="dev"}`: "1",
	} {
		if s[key] != want {
			t.Errorf("%s = %q, want %q", key, s[key], want)
		}
	}
	if _, ok := s[`xcp_service_up{service="web"}`]; !ok {
		t.Errorf("no service series: %v", s)
	}
	for key := range s {
		if strings.Contains(key, "pid") || strings.Contains(key, "systemd") {
			t.Errorf("a process in the metrics: %s", key)
		}
	}

	// Jobs: queued now, and the others over the last day.
	if _, err := e.q.Enqueue(ctx, "x.kind", struct{}{}, jobs.EnqueueOptions{}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Second) // past the cache
	s = parseMetrics(t, mustText(t, e))
	if s[`xcp_jobs_active{status="queued"}`] != "1" {
		t.Errorf("queued jobs: %v", s)
	}
}

func TestMetricsAccountsAndCache(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	e.svc.Now = func() time.Time { return now }
	add := func(id string, uid int, status string) {
		err := e.db.Tx(ctx, func(tx *sql.Tx) error {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F" + id, Name: id}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + id, Name: id, FeatureListID: "F" + id, Limits: []byte("{}")}, true); err != nil {
				return err
			}
			return store.InsertAccount(ctx, tx, &store.Account{ID: id, Username: id, UID: uid, PackageID: "P" + id, PrimaryDomain: id + ".example", Status: status})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("alice", 10001, store.AccountActive)
	first := mustText(t, e)
	if s := parseMetrics(t, first); s[`xcp_accounts{status="active"}`] != "1" {
		t.Fatalf("accounts: %v", s)
	}
	add("bob", 10002, store.AccountSuspended)
	if mustText(t, e) != first {
		t.Error("a second scrape within ten seconds was not answered from the kept text")
	}
	now = now.Add(11 * time.Second)
	s := parseMetrics(t, mustText(t, e))
	if s[`xcp_accounts{status="active"}`] != "1" || s[`xcp_accounts{status="suspended"}`] != "1" {
		t.Errorf("after the cache: %v", s)
	}
}

// downAgent is an agent that does not answer about the host.
type downAgent struct{ agentrpc.Client }

func (downAgent) ServerStatus(context.Context, *agentv1.ServerStatusRequest, ...grpc.CallOption) (*agentv1.ServerStatusResponse, error) {
	return nil, errors.New("agent: connection refused")
}

func TestMetricsWithTheAgentDown(t *testing.T) {
	e := newEnv(t)
	svc := serverinfo.NewService(e.db, e.rec, e.q, downAgent{agentrpc.NewFake()})
	text, err := svc.Metrics(ctx, e.admin)
	if err != nil {
		t.Fatalf("a scrape must be answered: %v", err)
	}
	s := parseMetrics(t, text)
	if s["xcp_agent_up"] != "0" {
		t.Errorf("agent_up = %q", s["xcp_agent_up"])
	}
	if _, ok := s[`xcp_uptime_seconds`]; ok {
		t.Error("host metrics without the agent")
	}
	if _, ok := s[`xcp_service_up{service="web"}`]; ok {
		t.Error("services without the agent")
	}
}

func mustText(t *testing.T, e *env) string {
	t.Helper()
	text, err := e.svc.Metrics(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestMetricsPerAccountQueueAndCertificates(t *testing.T) {
	e := newEnv(t)
	fake := agentrpc.NewFake()
	fake.SetResources(
		&agentv1.AccountResources{Username: "alice", CpuUsec: 2_500_000, MemBytes: 1 << 20, MemLimitBytes: 1 << 30, Pids: 7, MemHits: 3, OomKills: 1},
		&agentv1.AccountResources{Username: "bob", CpuUsec: -1, MemBytes: -1, Pids: -1, MemHits: -1, OomKills: -1, PidHits: -1},
	)
	end := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.PutCertificate(ctx, tx, &store.Certificate{ID: "C", Source: "upload", Names: []string{"panel.example"}, NotBefore: end.AddDate(0, -3, 0), NotAfter: end, CertPEM: "x", KeyEnc: []byte("x"), CreatedAt: end})
	}); err != nil {
		t.Fatal(err)
	}
	svc := serverinfo.NewService(e.db, e.rec, e.q, fake)
	text, err := svc.Metrics(ctx, e.admin)
	if err != nil {
		t.Fatal(err)
	}
	s := parseMetrics(t, text)
	for key, want := range map[string]string{
		`xcp_account_cpu_seconds_total{account="alice"}`:                      "2.5",
		`xcp_account_memory_bytes{account="alice"}`:                           "1.048576e+06",
		`xcp_account_memory_limit_bytes{account="alice"}`:                     "1.073741824e+09",
		`xcp_account_processes{account="alice"}`:                              "7",
		`xcp_account_limit_hits_total{account="alice",limit="memory"}`:        "3",
		`xcp_account_limit_hits_total{account="alice",limit="out_of_memory"}`: "1",
		`xcp_mail_queue_messages`:                                             "0",
		`xcp_certificate_expiry_timestamp_seconds{domain=""}`:                 "1.8038592e+09",
	} {
		if s[key] != want {
			t.Errorf("%s = %q, want %q", key, s[key], want)
		}
	}
	if strings.Contains(text, `account="bob"`) {
		t.Error("what was not measured has a series")
	}
}
