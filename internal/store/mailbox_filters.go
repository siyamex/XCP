package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MailboxFilters returns a mailbox's filters as stored (JSON); "" when it has none.
func (db *DB) MailboxFilters(ctx context.Context, mailboxID string) (string, error) {
	var data string
	err := db.R.QueryRowContext(ctx, `SELECT data FROM mailbox_filters WHERE mailbox_id = ?`, mailboxID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return data, err
}

// SetMailboxFilters stores a mailbox's filters; "" removes them.
func SetMailboxFilters(ctx context.Context, q querier, mailboxID, data string, t time.Time) error {
	if data == "" {
		_, err := q.ExecContext(ctx, `DELETE FROM mailbox_filters WHERE mailbox_id = ?`, mailboxID)
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO mailbox_filters (mailbox_id, data, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (mailbox_id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`, mailboxID, data, FormatTime(t))
	return err
}

// AccountWideFilters returns the rules for every mailbox of an account (JSON); "" when there are none.
func AccountWideFilters(ctx context.Context, q querier, accountID string) (string, error) {
	var data string
	err := q.QueryRowContext(ctx, `SELECT data FROM account_mail_filters WHERE account_id = ?`, accountID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return data, err
}

// SetAccountWideFilters stores them; "" removes them.
func SetAccountWideFilters(ctx context.Context, q querier, accountID, data string, t time.Time) error {
	if data == "" {
		_, err := q.ExecContext(ctx, `DELETE FROM account_mail_filters WHERE account_id = ?`, accountID)
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO account_mail_filters (account_id, data, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (account_id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`, accountID, data, FormatTime(t))
	return err
}

// AccountFilters returns the filters of an account's mailboxes (JSON), by mailbox ID.
func AccountFilters(ctx context.Context, q querier, accountID string) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT f.mailbox_id, f.data FROM mailbox_filters f
		JOIN mailboxes m ON m.id = f.mailbox_id JOIN domains d ON d.id = m.domain_id WHERE d.account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		out[id] = data
	}
	return out, rows.Err()
}
