package store

import "context"

// SetUsageDisk records an account's disk use for a day (UTC date); a later
// measure of the same day replaces an earlier one.
func SetUsageDisk(ctx context.Context, q querier, accountID, day string, bytes int64) error {
	_, err := q.ExecContext(ctx, `INSERT INTO usage_disk (account_id, day, bytes) VALUES (?, ?, ?)
		ON CONFLICT (account_id, day) DO UPDATE SET bytes = excluded.bytes`, accountID, day, bytes)
	return err
}

// UsageDisk returns an account's disk use by day from a day on, as day -> bytes.
func UsageDisk(ctx context.Context, q querier, accountID, first string) (map[string]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT day, bytes FROM usage_disk WHERE account_id = ? AND day >= ?`, accountID, first)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var d string
		var b int64
		if err := rows.Scan(&d, &b); err != nil {
			return nil, err
		}
		out[d] = b
	}
	return out, rows.Err()
}

// PruneUsageDisk removes rows older than a day (UTC date).
func PruneUsageDisk(ctx context.Context, q querier, before string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM usage_disk WHERE day < ?`, before)
	return err
}
