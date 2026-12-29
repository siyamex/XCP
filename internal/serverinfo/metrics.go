package serverinfo

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Prometheus metrics (ADM-SVC-09, ADR-0067): the host, the services, the
// jobs and the accounts in the text exposition format 0.0.4.

// MetricsContentType is the exposition format's content type.
const MetricsContentType = "text/plain; version=0.0.4; charset=utf-8"

const (
	metricsCacheTTL     = 10 * time.Second
	metricsAgentTimeout = 5 * time.Second
)

// MetricFamilies are the names of the metric families the exporter can
// emit (the Grafana dashboard may use only these).
var MetricFamilies = []string{
	"xcp_build_info", "xcp_agent_up", "xcp_uptime_seconds", "xcp_cpu_cores", "xcp_cpu_usage_ratio", "xcp_load_average",
	"xcp_memory_total_bytes", "xcp_memory_available_bytes", "xcp_swap_total_bytes", "xcp_swap_free_bytes",
	"xcp_filesystem_size_bytes", "xcp_filesystem_used_bytes", "xcp_filesystem_inodes", "xcp_filesystem_inodes_used",
	"xcp_network_receive_bytes_total", "xcp_network_transmit_bytes_total",
	"xcp_account_disk_bytes", "xcp_service_up", "xcp_jobs_active", "xcp_jobs_recent", "xcp_accounts",
	"xcp_account_cpu_seconds_total", "xcp_account_memory_bytes", "xcp_account_memory_limit_bytes", "xcp_account_processes", "xcp_account_limit_hits_total",
	"xcp_mail_queue_messages", "xcp_certificate_expiry_timestamp_seconds",
}

type metricSample struct {
	labels []string // name, value, name, value...
	value  float64
}

type metricFamily struct {
	name, typ, help string
	samples         []metricSample
}

// exposition collects samples by family, so that a family is written in
// one piece with one HELP and one TYPE line.
type exposition struct {
	fams []*metricFamily
	by   map[string]*metricFamily
}

func (e *exposition) add(name, typ, help string, value float64, labels ...string) {
	if e.by == nil {
		e.by = map[string]*metricFamily{}
	}
	f := e.by[name]
	if f == nil {
		f = &metricFamily{name: name, typ: typ, help: help}
		e.by[name] = f
		e.fams = append(e.fams, f)
	}
	f.samples = append(f.samples, metricSample{labels: labels, value: value})
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
)

func (e *exposition) String() string {
	var b strings.Builder
	for _, f := range e.fams {
		b.WriteString("# HELP " + f.name + " " + helpEscaper.Replace(f.help) + "\n")
		b.WriteString("# TYPE " + f.name + " " + f.typ + "\n")
		for _, s := range f.samples {
			b.WriteString(f.name)
			if len(s.labels) > 0 {
				b.WriteByte('{')
				for i := 0; i+1 < len(s.labels); i += 2 {
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteString(s.labels[i] + `="` + labelEscaper.Replace(s.labels[i+1]) + `"`)
				}
				b.WriteByte('}')
			}
			b.WriteByte(' ')
			b.WriteString(strconv.FormatFloat(s.value, 'g', -1, 64))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

type metricsCache struct {
	mu   sync.Mutex
	text string
	at   time.Time
}

func bool01(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// Metrics returns the metrics in the Prometheus text format (admins). A
// scrape is answered even when the agent is down: xcp_agent_up is 0 and
// the families from the panel's own database stay. The text is kept for
// ten seconds, because every scrape asks the agent about the host and the
// services.
func (s *Service) Metrics(ctx context.Context, p *auth.Principal) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	s.metrics.mu.Lock()
	defer s.metrics.mu.Unlock()
	if s.metrics.text != "" && s.Now().Sub(s.metrics.at) < metricsCacheTTL {
		return s.metrics.text, nil
	}
	var e exposition
	actx, cancel := context.WithTimeout(ctx, metricsAgentTimeout)
	defer cancel()
	st, err := s.status(actx)
	up := err == nil
	e.add("xcp_agent_up", "gauge", "1 when the agent answers.", bool01(up))
	if up {
		hostMetrics(&e, st)
		for _, id := range ServiceIDs {
			v, err := s.service(actx, id)
			if err != nil || !v.Installed {
				continue // not installed: no series, so no false alerts
			}
			e.add("xcp_service_up", "gauge", "1 when the service's unit is active.", bool01(v.State == "active"), "service", id)
		}
	}
	if up {
		// No mail server, or no cgroups to read: no series.
		if q, err := s.agent.MailQueueList(actx, &agentv1.MailQueueListRequest{}); err == nil {
			e.add("xcp_mail_queue_messages", "gauge", "Messages in the mail queue, counted up to 500.", float64(len(q.GetMessages())))
		}
		if r, err := s.agent.ResourceSample(actx, &agentv1.ResourceSampleRequest{}); err == nil && r.GetAvailable() {
			accountMetrics(&e, r.GetAccounts())
		}
	}
	certs, err := s.db.CertificateExpiries(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range certs { // domain "" is the server's own
		e.add("xcp_certificate_expiry_timestamp_seconds", "gauge", "When a certificate ends, in Unix time. An empty domain is the server's own.", float64(c.NotAfter.Unix()), "domain", c.Domain)
	}
	raw, err := s.jobs.Counts(ctx, s.Now().Add(-24*time.Hour))
	if err != nil {
		return "", err
	}
	counts := map[string]int{}
	for k, v := range raw {
		counts[string(k)] = v
	}
	for _, k := range sortedKeys(counts) {
		if k == "queued" || k == "running" {
			e.add("xcp_jobs_active", "gauge", "Jobs queued or running now.", float64(counts[k]), "status", k)
		}
	}
	for _, k := range sortedKeys(counts) {
		if k != "queued" && k != "running" {
			e.add("xcp_jobs_recent", "gauge", "Jobs that ended in the last 24 hours, by status.", float64(counts[k]), "status", k)
		}
	}
	accts, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return "", err
	}
	byStatus := map[string]int{}
	for _, a := range accts {
		byStatus[a.Status]++
	}
	for _, k := range sortedKeys(byStatus) {
		e.add("xcp_accounts", "gauge", "Hosting accounts, by status.", float64(byStatus[k]), "status", k)
	}
	s.metrics.text, s.metrics.at = e.String(), s.Now()
	return s.metrics.text, nil
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// accountMetrics adds what each account's slice has used. A counter starts
// again when the slice is made anew, as rate() expects; -1 is not measured.
func accountMetrics(e *exposition, accounts []*agentv1.AccountResources) {
	for _, a := range accounts {
		l := []string{"account", a.GetUsername()}
		if v := a.GetCpuUsec(); v >= 0 {
			e.add("xcp_account_cpu_seconds_total", "counter", "CPU time an account's processes used.", float64(v)/1e6, l...)
		}
		if v := a.GetMemBytes(); v >= 0 {
			e.add("xcp_account_memory_bytes", "gauge", "Memory an account uses, its file cache included.", float64(v), l...)
		}
		if v := a.GetMemLimitBytes(); v > 0 {
			e.add("xcp_account_memory_limit_bytes", "gauge", "An account's memory limit; no series without one.", float64(v), l...)
		}
		if v := a.GetPids(); v >= 0 {
			e.add("xcp_account_processes", "gauge", "Processes and threads of an account.", float64(v), l...)
		}
		for _, h := range []struct {
			limit string
			n     int64
		}{{"memory", a.GetMemHits()}, {"out_of_memory", a.GetOomKills()}, {"processes", a.GetPidHits()}} {
			if h.n >= 0 {
				e.add("xcp_account_limit_hits_total", "counter", "Times an account ran into a limit. out_of_memory: processes killed for it.", float64(h.n), "account", a.GetUsername(), "limit", h.limit)
			}
		}
	}
}

func hostMetrics(e *exposition, st Status) {
	e.add("xcp_build_info", "gauge", "The panel's version, as a label.", 1, "version", st.XCPVersion)
	e.add("xcp_uptime_seconds", "gauge", "Seconds since the server booted.", float64(st.UptimeSeconds))
	e.add("xcp_cpu_cores", "gauge", "CPU cores.", float64(st.Cores))
	e.add("xcp_cpu_usage_ratio", "gauge", "CPU in use, 0 to 1.", st.CPUPercent/100)
	for i, period := range []string{"1m", "5m", "15m"} {
		e.add("xcp_load_average", "gauge", "Load average.", st.Load[i], "period", period)
	}
	e.add("xcp_memory_total_bytes", "gauge", "Memory.", float64(st.MemTotal))
	e.add("xcp_memory_available_bytes", "gauge", "Memory available to programs.", float64(st.MemAvailable))
	e.add("xcp_swap_total_bytes", "gauge", "Swap.", float64(st.SwapTotal))
	e.add("xcp_swap_free_bytes", "gauge", "Swap not in use.", float64(st.SwapFree))
	for _, d := range st.Disks {
		l := []string{"mount", d.Mount, "device", d.Device, "fstype", d.FS}
		e.add("xcp_filesystem_size_bytes", "gauge", "Size of a file system.", float64(d.Total), l...)
		e.add("xcp_filesystem_used_bytes", "gauge", "Space used on a file system.", float64(d.Used), l...)
		e.add("xcp_filesystem_inodes", "gauge", "Inodes of a file system.", float64(d.Files), l...)
		e.add("xcp_filesystem_inodes_used", "gauge", "Inodes in use on a file system.", float64(d.FilesUsed), l...)
	}
	for _, n := range st.Net {
		e.add("xcp_network_receive_bytes_total", "counter", "Bytes received since boot.", float64(n.RxBytes), "interface", n.Name)
	}
	for _, n := range st.Net {
		e.add("xcp_network_transmit_bytes_total", "counter", "Bytes sent since boot.", float64(n.TxBytes), "interface", n.Name)
	}
	for _, a := range st.Accounts {
		e.add("xcp_account_disk_bytes", "gauge", "Disk used by an account's home folder.", float64(a.Bytes), "account", a.Username)
	}
}
