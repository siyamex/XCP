package store

import (
	"context"
)

// UsageSample is what an account used of the server in one interval
// (ADR-0073). Memory and processes are as they were at the end of it;
// -1 is not measured.
type UsageSample struct {
	AccountID   string
	At          int64 // unix seconds
	Seconds     int64 // the interval
	CPUMs       int64
	ThrottledMs int64
	MemBytes    int64
	MemHits     int64
	OOMKills    int64
	Pids        int64
	PidHits     int64
	ReadBytes   int64
	WriteBytes  int64
}

const usageColumns = `account_id, at, seconds, cpu_ms, throttled_ms, mem_bytes, mem_hits, oom_kills, pids, pid_hits, read_bytes, write_bytes`

// InsertUsageSamples adds samples, replacing one at the same second.
func InsertUsageSamples(ctx context.Context, q querier, samples []UsageSample) error {
	for _, s := range samples {
		if _, err := q.ExecContext(ctx, `INSERT OR REPLACE INTO usage_samples (`+usageColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			s.AccountID, s.At, s.Seconds, s.CPUMs, s.ThrottledMs, s.MemBytes, s.MemHits, s.OOMKills, s.Pids, s.PidHits, s.ReadBytes, s.WriteBytes); err != nil {
			return err
		}
	}
	return nil
}

// UsageSamples returns an account's samples from a time on, oldest first.
func UsageSamples(ctx context.Context, q querier, accountID string, from int64) ([]UsageSample, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+usageColumns+` FROM usage_samples WHERE account_id = ? AND at >= ? ORDER BY at`, accountID, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageSample
	for rows.Next() {
		var s UsageSample
		if err := rows.Scan(&s.AccountID, &s.At, &s.Seconds, &s.CPUMs, &s.ThrottledMs, &s.MemBytes, &s.MemHits, &s.OOMKills, &s.Pids, &s.PidHits, &s.ReadBytes, &s.WriteBytes); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// UsageTotal is an account's use over a period.
type UsageTotal struct {
	AccountID   string
	Username    string
	Seconds     int64
	CPUMs       int64
	ThrottledMs int64
	MemPeak     int64
	PidsPeak    int64
	Hits        int64 // memory, process and out-of-memory events together
	ReadBytes   int64
	WriteBytes  int64
}

// UsageTotals adds up every account's samples from a time on.
func UsageTotals(ctx context.Context, q querier, from int64) ([]UsageTotal, error) {
	rows, err := q.QueryContext(ctx, `SELECT u.account_id, a.username, SUM(u.seconds), SUM(u.cpu_ms), SUM(u.throttled_ms),
			MAX(u.mem_bytes), MAX(u.pids), SUM(u.mem_hits + u.oom_kills + u.pid_hits),
			SUM(MAX(u.read_bytes, 0)), SUM(MAX(u.write_bytes, 0))
		FROM usage_samples u JOIN accounts a ON a.id = u.account_id WHERE u.at >= ? GROUP BY u.account_id, a.username`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageTotal
	for rows.Next() {
		var t UsageTotal
		if err := rows.Scan(&t.AccountID, &t.Username, &t.Seconds, &t.CPUMs, &t.ThrottledMs, &t.MemPeak, &t.PidsPeak, &t.Hits, &t.ReadBytes, &t.WriteBytes); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PruneUsageSamples removes samples older than a time.
func PruneUsageSamples(ctx context.Context, q querier, before int64) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM usage_samples WHERE at < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
