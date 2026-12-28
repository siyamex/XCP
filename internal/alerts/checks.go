package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/store"
)

// Services the service check looks at: those of the service manager.
var Services = []string{"panel-api", "agent", "logd", "web", "mta", "imap", "spam", "dns", "db", "ftp", "ftpauth", "ssh", "cron"}

// cycle holds what one look fetched once for several checks.
type cycle struct {
	s      *Service
	status *agentv1.ServerStatusResponse
	err    error
	done   bool
}

func (c *cycle) server(ctx context.Context) (*agentv1.ServerStatusResponse, error) {
	if !c.done {
		c.status, c.err = c.s.agent.ServerStatus(ctx, &agentv1.ServerStatusRequest{})
		c.done = true
	}
	return c.status, c.err
}

type check struct {
	kind string
	run  func(ctx context.Context, c *cycle, set Settings) ([]Finding, error)
}

func (s *Service) checks() []check {
	out := []check{
		{KindService, s.checkServices},
		{KindDisk, checkDisks},
		{KindLoad, checkLoad},
		{KindMailQueue, s.checkMailQueue},
		{KindSSL, s.checkCertificates},
		{KindBackup, s.checkBackups},
		{KindBans, s.checkBans},
		{KindQuota, s.checkQuota},
		{KindBandwidth, s.checkBandwidth},
		{KindJobs, s.checkJobs},
	}
	if s.Updates != nil {
		out = append(out, check{KindUpdate, s.checkUpdate})
	}
	if s.Store != nil {
		out = append(out, check{KindStore, s.checkStore})
	}
	return out
}

// checkServices finds services that are switched on (enabled) but not
// running. When the agent does not answer, that is the finding.
func (s *Service) checkServices(ctx context.Context, _ *cycle, set Settings) ([]Finding, error) {
	var out []Finding
	for _, id := range Services {
		r, err := s.agent.ServiceStatus(ctx, &agentv1.ServiceStatusRequest{Service: id})
		switch status.Code(err) {
		case codes.OK:
		case codes.NotFound, codes.InvalidArgument:
			continue // not installed, or not known to this agent
		case codes.Unavailable, codes.DeadlineExceeded:
			return []Finding{{
				KindService, "agent", Critical, "The agent does not answer",
				"xcp-agent, which makes every change on the server, cannot be reached: " + err.Error(),
			}}, errPartial
		default:
			return nil, err
		}
		if !r.GetEnabled() || slices.Contains([]string{"active", "activating", "reloading"}, r.GetActiveState()) {
			continue
		}
		detail := fmt.Sprintf("%s is switched on but %s (%s).", r.GetUnit(), r.GetActiveState(), r.GetSubState())
		if f, done, err := s.autoRestart(ctx, set, id, detail); err != nil {
			return out, err
		} else if done {
			out = append(out, f)
			continue
		}
		out = append(out, Finding{KindService, id, Critical, fmt.Sprintf("Service %s is not running", id), detail})
	}
	return out, nil
}

func checkDisks(ctx context.Context, c *cycle, set Settings) ([]Finding, error) {
	st, err := c.server(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, d := range st.GetDisks() {
		space, inodes := share(d.GetUsed(), d.GetTotal()), share(d.GetFilesUsed(), d.GetFiles())
		pct, what := space, "space"
		if inodes > pct {
			pct, what = inodes, "inodes (files)"
		}
		if pct < set.DiskPercent {
			continue
		}
		sev := Warning
		if pct >= 98 {
			sev = Critical
		}
		out = append(out, Finding{
			KindDisk, d.GetMount(), sev, fmt.Sprintf("Disk %s is %d %% full", d.GetMount(), pct),
			fmt.Sprintf("%s (%s) has used %d %% of its %s: %s of %s.", d.GetMount(), d.GetDevice(), pct, what, size(d.GetUsed()), size(d.GetTotal())),
		})
	}
	return out, nil
}

func share(used, total uint64) int {
	if total == 0 {
		return 0
	}
	return int(used * 100 / total) //nolint:gosec // G115: at most 100
}

func size(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}

func checkLoad(ctx context.Context, c *cycle, set Settings) ([]Finding, error) {
	st, err := c.server(ctx)
	if err != nil {
		return nil, err
	}
	cores := max(st.GetCores(), 1)
	per := st.GetLoad5() / float64(cores)
	if per < set.LoadPerCore {
		return nil, nil
	}
	return []Finding{{
		KindLoad, "load", Warning, fmt.Sprintf("High load: %.1f on %d cores", st.GetLoad5(), cores),
		fmt.Sprintf("The 5-minute load is %.2f, %.1f per core (alert from %.1f). The busiest processes are on the server information page.", st.GetLoad5(), per, set.LoadPerCore),
	}}, nil
}

func (s *Service) checkMailQueue(ctx context.Context, _ *cycle, set Settings) ([]Finding, error) {
	r, err := s.agent.MailQueueList(ctx, &agentv1.MailQueueListRequest{})
	if c := status.Code(err); c == codes.NotFound || c == codes.FailedPrecondition {
		return nil, nil // no mail server here
	}
	if err != nil {
		return nil, err
	}
	n := len(r.GetMessages())
	if n < set.MailQueue {
		return nil, nil
	}
	count := fmt.Sprint(n)
	if n >= 500 {
		count = "500 or more"
	}
	return []Finding{{
		KindMailQueue, "queue", Warning, fmt.Sprintf("%s messages wait in the mail queue", count),
		fmt.Sprintf("Postfix holds %s messages (alert from %d). Mail to some places may be refused, or an account may be sending spam: see the mail queue and delivery tracking.", count, set.MailQueue),
	}}, nil
}

// checkCertificates finds automatic certificates close to expiry: they are
// renewed 30 days before, so these failed to renew. Uploaded ones are the
// customers' to renew.
func (s *Service) checkCertificates(ctx context.Context, _ *cycle, set Settings) ([]Finding, error) {
	now := s.Now().UTC()
	rows, err := s.db.R.QueryContext(ctx, `SELECT names, not_after FROM certificates
		WHERE source = 'acme' AND not_after < ? ORDER BY not_after`, store.FormatTime(now.AddDate(0, 0, set.SSLDays)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	worst := Warning
	for rows.Next() {
		var raw, na string
		if err := rows.Scan(&raw, &na); err != nil {
			return nil, err
		}
		var ns []string
		_ = json.Unmarshal([]byte(raw), &ns)
		t, _ := store.ParseTime(na)
		days := int(t.Sub(now).Hours() / 24)
		if days < 3 {
			worst = Critical
		}
		name := "?"
		if len(ns) > 0 {
			name = ns[0]
		}
		if days < 0 {
			names = append(names, name+" (expired)")
		} else {
			names = append(names, fmt.Sprintf("%s (%d days)", name, days))
		}
	}
	if err := rows.Err(); err != nil || len(names) == 0 {
		return nil, err
	}
	return []Finding{{
		KindSSL, "certificates", worst, fmt.Sprintf("%d certificates were not renewed", len(names)),
		"These automatic certificates expire soon or have expired; renewal starts 30 days before, so it has been failing (often DNS that no longer points here): " + list(names, 20) + ".",
	}}, nil
}

func list(items []string, most int) string {
	if len(items) <= most {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:most], ", ") + fmt.Sprintf(" and %d more", len(items)-most)
}

func (s *Service) checkBackups(ctx context.Context, _ *cycle, _ Settings) ([]Finding, error) {
	since := store.FormatTime(s.Now().UTC().Add(-24 * time.Hour))
	rows, err := s.db.R.QueryContext(ctx, `
		SELECT DISTINCT username FROM backups WHERE status = 'failed' AND COALESCE(finished_at, created_at) >= ?
		UNION
		SELECT DISTINCT b.username || ' (copy to ' || d.name || ')' FROM backup_remote r
			JOIN backups b ON b.id = r.backup_id JOIN backup_destinations d ON d.id = r.destination_id
			WHERE r.status = 'failed' AND r.at >= ?
		UNION
		SELECT 'the system backup' FROM system_backups WHERE status = 'failed' AND COALESCE(finished_at, created_at) >= ?
		UNION
		SELECT 'the system backup (copy off the server)' FROM system_backups WHERE remote_status = 'failed' AND COALESCE(finished_at, created_at) >= ?
		ORDER BY 1`, since, since, since, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var failed []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		if u == "" {
			u = "server"
		}
		failed = append(failed, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Finding
	if len(failed) > 0 {
		out = append(out, Finding{
			KindBackup, "backups", Critical, fmt.Sprintf("%d backups failed in the last day", len(failed)),
			"Backups that failed since yesterday: " + list(failed, 20) + ". The backups page and the task queue say why.",
		})
	}
	stale, err := s.staleBackups(ctx)
	if err != nil {
		return nil, err
	}
	if len(stale) > 0 {
		out = append(out, Finding{
			KindBackup, "backups-stale", Warning, fmt.Sprintf("%d accounts have no recent backup", len(stale)),
			"The backup schedule is on, but these accounts have no good backup from its last run: " + list(stale, 20) + ". The backup report on the backups page shows each account's.",
		})
	}
	return out, nil
}

// staleBackups lists the active accounts whose newest good backup is older
// than the schedule's period and a day (while the schedule is on).
func (s *Service) staleBackups(ctx context.Context) ([]string, error) {
	var sched struct {
		Enabled   bool   `json:"enabled"`
		Frequency string `json:"frequency"`
	}
	if err := s.db.GetSetting(ctx, "backups.schedule", &sched); err != nil || !sched.Enabled {
		return nil, nil //nolint:nilerr // no schedule saved: nothing is expected
	}
	cutoff := store.FormatTime(s.Now().UTC().Add(-backups.StaleAfter(backups.Schedule{Frequency: sched.Frequency})))
	rows, err := s.db.R.QueryContext(ctx, `SELECT a.username FROM accounts a WHERE a.status = 'active' AND a.created_at < ?
		AND NOT EXISTS (SELECT 1 FROM backups b WHERE b.account_id = a.id AND b.status = 'ok' AND b.finished_at >= ?)
		ORDER BY a.username`, cutoff, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Service) checkBans(ctx context.Context, _ *cycle, set Settings) ([]Finding, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT source, COUNT(*) FROM fw_bans WHERE source <> 'manual' AND created_at >= ?
		GROUP BY source ORDER BY 2 DESC`, store.FormatTime(s.Now().UTC().Add(-time.Hour)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := 0
	var by []string
	for rows.Next() {
		var src string
		var n int
		if err := rows.Scan(&src, &n); err != nil {
			return nil, err
		}
		total += n
		by = append(by, fmt.Sprintf("%s %d", src, n))
	}
	if err := rows.Err(); err != nil || total < set.BansPerHour {
		return nil, err
	}
	return []Finding{{
		KindBans, "bans", Warning, fmt.Sprintf("%d addresses banned in the last hour", total),
		fmt.Sprintf("Failed logins got %d addresses banned in the last hour (%s; alert from %d): the server may be under a password-guessing attack. The firewall page lists them.", total, strings.Join(by, ", "), set.BansPerHour),
	}}, nil
}

// checkQuota finds active accounts at or over their package's disk space.
func (s *Service) checkQuota(ctx context.Context, c *cycle, _ Settings) ([]Finding, error) {
	accts, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return nil, err
	}
	var nodes []string
	for _, a := range accts {
		if a.NodeID != "" && !slices.Contains(nodes, a.NodeID) {
			nodes = append(nodes, a.NodeID)
		}
	}
	if _, err := c.server(ctx); err != nil { // no measure at all: the check fails and leaves its alerts alone
		return nil, err
	}
	used, _ := agentrpc.AccountDisk(ctx, s.agent, nodes)
	var out []Finding
	for _, a := range accts {
		if a.Status != store.AccountActive || s.plans == nil {
			continue
		}
		lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil || lim.DiskMB == nil || *lim.DiskMB <= 0 {
			continue
		}
		u, ok := used[a.Username]
		if limit := *lim.DiskMB << 20; !ok || u < limit {
			continue
		}
		out = append(out, Finding{
			KindQuota, a.Username, Warning, fmt.Sprintf("Account %s has used all its disk space", a.Username),
			fmt.Sprintf("%s uses %s of the %d MB its package gives.", a.Username, size(uint64(u)), *lim.DiskMB), //nolint:gosec // G115: u >= 0
		})
	}
	return out, nil
}

// checkBandwidth finds active accounts at or over their package's monthly
// traffic.
func (s *Service) checkBandwidth(ctx context.Context, _ *cycle, _ Settings) ([]Finding, error) {
	accts, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return nil, err
	}
	now := s.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	var out []Finding
	for _, a := range accts {
		if a.Status != store.AccountActive || s.plans == nil {
			continue
		}
		lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil || lim.BandwidthMB == nil || *lim.BandwidthMB <= 0 {
			continue
		}
		us, err := store.AccountUsage(ctx, s.db.R, a.ID, first, now.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		var total int64
		for _, u := range us {
			total += u.Web + u.Mail + u.FTP
		}
		if total < *lim.BandwidthMB<<20 {
			continue
		}
		out = append(out, Finding{
			KindBandwidth, a.Username, Warning, fmt.Sprintf("Account %s has used all its traffic this month", a.Username),
			fmt.Sprintf("%s has used %s of the %d MB a month its package gives.", a.Username, size(uint64(total)), *lim.BandwidthMB),
		}) //nolint:gosec // G115: total >= 0
	}
	return out, nil
}

func (s *Service) checkUpdate(ctx context.Context, _ *cycle, _ Settings) ([]Finding, error) {
	latest, available, err := s.Updates(ctx)
	if err != nil || !available {
		return nil, err
	}
	return []Finding{{
		KindUpdate, latest, Warning, "XCP " + latest + " is available",
		"A newer release of XCP is out: " + latest + ". The server settings page links to it.",
	}}, nil
}

// checkStore opens an alert for each thing the store needs a person for: they resolve by themselves when the count is back to zero.
func (s *Service) checkStore(ctx context.Context, _ *cycle, _ Settings) ([]Finding, error) {
	attention, disputes, domains, unsuspended, err := s.Store(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	if attention > 0 {
		out = append(out, Finding{
			KindStore, "needs_attention", Warning, fmt.Sprintf("%d store order(s) need attention", attention),
			"A paid order could not be turned into an account, or a payment did not match its order. Open Store and billing, fix the cause and press Try again.",
		})
	}
	if disputes > 0 {
		out = append(out, Finding{
			KindStore, "disputes", Critical, fmt.Sprintf("%d disputed payment(s) in the store", disputes),
			"A customer disputed a payment with their bank. Answer it in the Stripe dashboard before its deadline.",
		})
	}
	if domains > 0 {
		out = append(out, Finding{
			KindStore, "domains", Warning, fmt.Sprintf("%d paid domain order(s) wait to be registered", domains),
			"Register the names at your registrar, then mark them registered in Store and billing.",
		})
	}
	if unsuspended > 0 {
		out = append(out, Finding{
			KindStore, "suspend_failed", Warning, fmt.Sprintf("%d unpaid account(s) could not be suspended", unsuspended),
			"The daily billing run could not suspend them (an offline node, say) and goes on trying each day. The reason is in the billing job's log.",
		})
	}
	return out, nil
}

// checkJobs opens an alert for each kind of background job that failed for good in the last day, with the last error: nobody
// watches the jobs page, and a failed backup copy, mail or provisioning should reach a person (ADR-0214).
func (s *Service) checkJobs(ctx context.Context, _ *cycle, _ Settings) ([]Finding, error) {
	since := store.FormatTime(s.Now().Add(-24 * time.Hour))
	rows, err := s.db.R.QueryContext(ctx, `SELECT kind, COUNT(*), (SELECT COALESCE(error, '') FROM jobs j2 WHERE j2.kind = j.kind AND j2.status = 'failed'
		ORDER BY finished_at DESC LIMIT 1) FROM jobs j WHERE status = 'failed' AND finished_at >= ? GROUP BY kind ORDER BY kind`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var kind, last string
		var n int
		if err := rows.Scan(&kind, &n, &last); err != nil {
			return nil, err
		}
		if r := []rune(last); len(r) > 300 {
			last = string(r[:300]) + "…"
		}
		out = append(out, Finding{
			KindJobs, kind, Warning, fmt.Sprintf("%d %s job(s) failed in the last day", n, kind),
			"They were tried and gave up. The last error: " + last + " — the Jobs page has each one.",
		})
	}
	return out, rows.Err()
}
