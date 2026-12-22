package accounts

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// UsageRow is one account's disk and this month's traffic against its
// package (RSL-ACC-08). Shares are percentages; nil when the package has no
// limit (or the disk use is not known yet).
type UsageRow struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	Domain           string `json:"domain"`
	Status           string `json:"status"`
	DiskBytes        *int64 `json:"disk_bytes"`
	DiskMB           *int64 `json:"disk_mb"`
	DiskShare        *int64 `json:"disk_share"`
	BandwidthBytes   int64  `json:"bandwidth_bytes"`
	BandwidthMB      *int64 `json:"bandwidth_mb"`
	BandwidthShare   *int64 `json:"bandwidth_share"`
	DiskMeasuredAt   string `json:"disk_measured_at"` // "" when not measured yet
	BandwidthStarted string `json:"bandwidth_since"`  // the month's first day
}

// Usage lists the caller's accounts with their disk and monthly traffic,
// fullest first. min > 0 keeps the accounts at or over min percent of either
// limit (100: over quota or over bandwidth).
func (s *Service) Usage(ctx context.Context, p *auth.Principal, minPercent int64) ([]UsageRow, error) {
	own, err := visible(p)
	if err != nil {
		return nil, err
	}
	list, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: own})
	if err != nil {
		return nil, err
	}
	// Disk use is measured by the agent every few minutes; without it the
	// list still shows traffic.
	disk, at := agentrpc.AccountDisk(ctx, s.agent, nodeIDs(list))
	measured := ""
	if at > 0 {
		measured = time.Unix(at, 0).UTC().Format(time.RFC3339)
	}
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	out := make([]UsageRow, 0, len(list))
	for i := range list {
		a := &list[i]
		row := UsageRow{ID: a.ID, Username: a.Username, Domain: a.PrimaryDomain, Status: a.Status, DiskMeasuredAt: measured, BandwidthStarted: first}
		lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return nil, err
		}
		if b, ok := disk[a.Username]; ok {
			row.DiskBytes = &b
		}
		row.DiskMB, row.BandwidthMB = positive(lim.DiskMB), positive(lim.BandwidthMB)
		us, err := store.AccountUsage(ctx, s.db.R, a.ID, first, now.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		for _, u := range us {
			row.BandwidthBytes += u.Web + u.Mail + u.FTP
		}
		if row.DiskMB != nil && row.DiskBytes != nil {
			row.DiskShare = share(*row.DiskBytes, *row.DiskMB)
		}
		if row.BandwidthMB != nil {
			row.BandwidthShare = share(row.BandwidthBytes, *row.BandwidthMB)
		}
		if minPercent > 0 && peak(row) < minPercent {
			continue
		}
		out = append(out, row)
	}
	slices.SortStableFunc(out, func(x, y UsageRow) int {
		return cmp.Or(cmp.Compare(peak(y), peak(x)), cmp.Compare(x.Username, y.Username))
	})
	return out, nil
}

func positive(v *int64) *int64 {
	if v == nil || *v <= 0 {
		return nil
	}
	return v
}

func share(used, limitMB int64) *int64 {
	v := used * 100 / (limitMB << 20)
	return &v
}

// peak is the higher of the two shares, -1 without limits.
func peak(r UsageRow) int64 {
	m := int64(-1)
	for _, v := range []*int64{r.DiskShare, r.BandwidthShare} {
		if v != nil && *v > m {
			m = *v
		}
	}
	return m
}

// nodeIDs are the nodes the accounts live on, each once.
func nodeIDs(list []store.Account) []string {
	var out []string
	for i := range list {
		if n := list[i].NodeID; n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}
