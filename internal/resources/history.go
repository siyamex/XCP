package resources

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Disk and traffic history per account (RSL-USE-02, ADR-0079): the end-of-day
// disk use is recorded every hour (the last of the day stays), traffic is what
// the log reader already keeps per day.

// JobDisk records the disk use of every account.
const JobDisk = "resources.disk"

const (
	keepDisk    = 400 * 24 * time.Hour
	maxHistory  = 366
	defaultDays = 30
)

// RegisterHistoryJobs adds the disk job handler.
func (s *Service) RegisterHistoryJobs(w *jobs.Worker) { w.Register(JobDisk, 1, s.diskJob) }

// ScheduleHistory records the disk use every hour.
func (s *Service) ScheduleHistory(sched *jobs.Scheduler) error {
	return sched.Every("11 * * * *", JobDisk, struct{}{})
}

func (s *Service) diskJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	n, err := s.RecordDisk(ctx)
	if err != nil {
		return nil, err
	}
	r.Logf("recorded the disk use of %d accounts", n)
	return map[string]int{"accounts": n}, nil
}

// RecordDisk stores today's disk use for every account the agent has measured.
func (s *Service) RecordDisk(ctx context.Context) (int, error) {
	st, err := s.agent.ServerStatus(ctx, &agentv1.ServerStatusRequest{})
	if err != nil {
		return 0, err
	}
	if st.GetAccountsAtUnix() == 0 {
		return 0, nil // not measured yet
	}
	accounts, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return 0, err
	}
	byUser := map[string]string{}
	for _, a := range accounts {
		byUser[a.Username] = a.ID
	}
	now := s.Now().UTC()
	day := now.Format(time.DateOnly)
	n := 0
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, a := range st.GetAccounts() {
			id, ok := byUser[a.GetUsername()]
			if !ok || a.GetPartial() {
				continue
			}
			if err := store.SetUsageDisk(ctx, tx, id, day, a.GetBytes()); err != nil {
				return err
			}
			n++
		}
		return store.PruneUsageDisk(ctx, tx, now.Add(-keepDisk).Format(time.DateOnly))
	})
	return n, err
}

// HistoryDay is one day of an account's history. DiskBytes is nil for a day
// without a measure.
type HistoryDay struct {
	Day       string `json:"day"`
	DiskBytes *int64 `json:"disk_bytes"`
	Web       int64  `json:"web_bytes"`
	Mail      int64  `json:"mail_bytes"`
	FTP       int64  `json:"ftp_bytes"`
}

// History is an account's disk and traffic by day against its package.
type History struct {
	AccountID   string       `json:"account_id"`
	Username    string       `json:"username"`
	Days        int          `json:"days"`
	DiskMB      *int64       `json:"disk_mb"`
	BandwidthMB *int64       `json:"bandwidth_mb"` // per month
	Items       []HistoryDay `json:"items"`
}

// historyAccess: admins any account, resellers their own customers, a
// customer (or a sub-user) their own account if the package has statistics.
func (s *Service) historyAccess(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	if p.Login.Role == store.RoleReseller {
		a, err := s.db.AccountByID(ctx, accountID)
		if err != nil {
			return nil, err
		}
		if a.OwnerID != p.Login.ID {
			return nil, store.ErrNotFound
		}
		return a, nil
	}
	return s.access(ctx, p, accountID)
}

// History returns the last days days (1 to 366; 0: 30) of an account.
func (s *Service) History(ctx context.Context, p *auth.Principal, accountID string, days int) (History, error) {
	a, err := s.historyAccess(ctx, p, accountID)
	if err != nil {
		return History{}, err
	}
	if days == 0 {
		days = defaultDays
	}
	if days < 1 || days > maxHistory {
		return History{}, &validate.Error{Field: "days", Code: validate.CodeFormat, Message: "1 to 366 days"}
	}
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return History{}, err
	}
	today := s.Now().UTC()
	first := today.AddDate(0, 0, -(days - 1)).Format(time.DateOnly)
	disk, err := store.UsageDisk(ctx, s.db.R, a.ID, first)
	if err != nil {
		return History{}, err
	}
	traffic, err := store.AccountUsage(ctx, s.db.R, a.ID, first, today.Format(time.DateOnly))
	if err != nil {
		return History{}, err
	}
	byDay := map[string]*HistoryDay{}
	out := History{AccountID: a.ID, Username: a.Username, Days: days, Items: make([]HistoryDay, 0, days)}
	for i := range days {
		d := today.AddDate(0, 0, -(days - 1 - i)).Format(time.DateOnly)
		out.Items = append(out.Items, HistoryDay{Day: d})
		byDay[d] = &out.Items[len(out.Items)-1]
	}
	for d, b := range disk {
		if x := byDay[d]; x != nil {
			v := b
			x.DiskBytes = &v
		}
	}
	for _, u := range traffic {
		if x := byDay[u.Day]; x != nil {
			x.Web += u.Web
			x.Mail += u.Mail
			x.FTP += u.FTP
		}
	}
	if lim.DiskMB != nil && *lim.DiskMB > 0 {
		out.DiskMB = lim.DiskMB
	}
	if lim.BandwidthMB != nil && *lim.BandwidthMB > 0 {
		out.BandwidthMB = lim.BandwidthMB
	}
	slices.SortFunc(out.Items, func(x, y HistoryDay) int { return compareDays(x.Day, y.Day) })
	return out, nil
}

func compareDays(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
