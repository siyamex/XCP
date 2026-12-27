package store

import (
	"context"
	"time"
)

// FTPAnonymous reports whether an account has anonymous FTP on (ADR-0197).
func FTPAnonymous(ctx context.Context, q querier, accountID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM ftp_anonymous WHERE account_id = ?`, accountID).Scan(&n)
	return n > 0, err
}

// SetFTPAnonymous turns an account's anonymous FTP on or off.
func SetFTPAnonymous(ctx context.Context, q querier, accountID string, on bool, t time.Time) error {
	var err error
	if on {
		_, err = q.ExecContext(ctx, `INSERT INTO ftp_anonymous (account_id, created_at) VALUES (?, ?) ON CONFLICT DO NOTHING`, accountID, FormatTime(t))
	} else {
		_, err = q.ExecContext(ctx, `DELETE FROM ftp_anonymous WHERE account_id = ?`, accountID)
	}
	return err
}

// FTPAnonymousAccounts lists the accounts with anonymous FTP on.
func FTPAnonymousAccounts(ctx context.Context, q querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT account_id FROM ftp_anonymous ORDER BY account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
