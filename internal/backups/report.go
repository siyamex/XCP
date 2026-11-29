package backups

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// AccountReport is how an account's backups stand (ADM-BAK-06).
type AccountReport struct {
	AccountID    string     `json:"account_id"`
	Username     string     `json:"username"`
	Status       string     `json:"status"` // the account's
	LastOK       *time.Time `json:"last_ok"`
	LastOKSize   int64      `json:"last_ok_size"`
	LastFailed   *time.Time `json:"last_failed"`
	FailedDetail string     `json:"failed_detail"`
	Failures7d   int        `json:"failures_7d"`
	RemoteStatus string     `json:"remote_status"` // of the newest copy off the server: "", running, ok, failed
	Stale        bool       `json:"stale"`         // the schedule is on and no good backup is recent enough
}

// Report is the backup report.
type Report struct {
	Schedule Schedule        `json:"schedule"`
	StaleAge string          `json:"stale_after"` // how old a last good backup may be, e.g. "2 days"
	Accounts []AccountReport `json:"accounts"`
	System   *SystemBackup   `json:"system"` // the newest system backup
	OK       int             `json:"ok"`     // accounts with a good backup and no problem
	Never    int             `json:"never"`  // no backup yet (and no schedule that expects one)
	Problems int             `json:"problems"`
	TotalOK  int64           `json:"total_size"` // bytes of the newest good backup of each account
}

// StaleAfter is how old an account's last good backup may get under a
// schedule: one period and a day.
func StaleAfter(s Schedule) time.Duration {
	switch s.Frequency {
	case "weekly":
		return 8 * 24 * time.Hour
	case "monthly":
		return 32 * 24 * time.Hour
	}
	return 2 * 24 * time.Hour
}

func parseNull(s sql.NullString) *time.Time {
	if !s.Valid {
		return nil
	}
	t, err := store.ParseTime(s.String)
	if err != nil {
		return nil
	}
	return &t
}

// Report returns how every account's backups stand, problems first (admins).
func (s *Service) Report(ctx context.Context, p *auth.Principal) (Report, error) {
	if err := adminOnly(p); err != nil {
		return Report{}, err
	}
	sched, err := s.schedule(ctx)
	if err != nil {
		return Report{}, err
	}
	now := s.Now().UTC()
	maxAge := StaleAfter(sched)
	out := Report{Schedule: sched, StaleAge: strconv.Itoa(int(maxAge.Hours()/24)) + " days", Accounts: []AccountReport{}}
	rows, err := s.db.R.QueryContext(ctx, `
		SELECT a.id, a.username, a.status, a.created_at,
			(SELECT MAX(finished_at) FROM backups WHERE account_id = a.id AND status = 'ok'),
			(SELECT size FROM backups WHERE account_id = a.id AND status = 'ok' ORDER BY finished_at DESC LIMIT 1),
			(SELECT MAX(COALESCE(finished_at, created_at)) FROM backups WHERE account_id = a.id AND status = 'failed'),
			(SELECT detail FROM backups WHERE account_id = a.id AND status = 'failed' ORDER BY COALESCE(finished_at, created_at) DESC LIMIT 1),
			(SELECT COUNT(*) FROM backups WHERE account_id = a.id AND status = 'failed' AND COALESCE(finished_at, created_at) >= ?),
			(SELECT r.status FROM backup_remote r JOIN backups b ON b.id = r.backup_id WHERE b.account_id = a.id ORDER BY r.at DESC LIMIT 1)
		FROM accounts a WHERE a.status IN ('active', 'suspended') ORDER BY a.username`,
		store.FormatTime(now.Add(-7*24*time.Hour)))
	if err != nil {
		return Report{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var r AccountReport
		var created string
		var lastOK, lastFailed, detail, remote sql.NullString
		var size sql.NullInt64
		if err := rows.Scan(&r.AccountID, &r.Username, &r.Status, &created, &lastOK, &size, &lastFailed, &detail, &r.Failures7d, &remote); err != nil {
			return Report{}, err
		}
		r.LastOK, r.LastOKSize, r.LastFailed, r.FailedDetail, r.RemoteStatus = parseNull(lastOK), size.Int64, parseNull(lastFailed), detail.String, remote.String
		if sched.Enabled {
			since, _ := store.ParseTime(created)
			if r.LastOK != nil {
				since = *r.LastOK
			}
			r.Stale = now.Sub(since) > maxAge
		}
		out.TotalOK += r.LastOKSize
		switch {
		case r.problem():
			out.Problems++
		case r.LastOK == nil:
			out.Never++
		default:
			out.OK++
		}
		out.Accounts = append(out.Accounts, r)
	}
	if err := rows.Err(); err != nil {
		return Report{}, err
	}
	// Problems first, then by name.
	slices.SortStableFunc(out.Accounts, func(x, y AccountReport) int {
		switch bx, by := x.problem(), y.problem(); {
		case bx && !by:
			return -1
		case by && !bx:
			return 1
		}
		return 0
	})
	sys, err := store.SystemBackups(ctx, s.db.R)
	if err != nil {
		return Report{}, err
	}
	if len(sys) > 0 {
		v := systemView(sys[0])
		out.System = &v
	}
	return out, nil
}

// problem: no recent good backup, the newest attempt failed, or the
// newest copy off the server failed.
func (r AccountReport) problem() bool {
	return r.Stale || r.RemoteStatus == store.RemoteFailed || r.LastFailed != nil && (r.LastOK == nil || r.LastFailed.After(*r.LastOK))
}
