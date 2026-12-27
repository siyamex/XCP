package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DomainWebTx is DomainWeb inside a transaction.
func DomainWebTx(ctx context.Context, q querier, domainID string) (string, error) {
	var o string
	err := q.QueryRowContext(ctx, `SELECT options FROM domain_web WHERE domain_id = ?`, domainID).Scan(&o)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return o, err
}

// LeechLogin records that a user of a protected folder signed in from ip at
// t, and returns from how many addresses since since (ADR-0196).
func LeechLogin(ctx context.Context, q querier, domainID, folder, user, ip string, t, since time.Time) (int, error) {
	if _, err := q.ExecContext(ctx, `INSERT INTO leech_logins (domain_id, folder, user, ip, last_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (domain_id, folder, user, ip) DO UPDATE SET last_at = max(last_at, excluded.last_at)`,
		domainID, folder, user, ip, FormatTime(t)); err != nil {
		return 0, err
	}
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM leech_logins WHERE domain_id = ? AND folder = ? AND user = ? AND last_at >= ?`,
		domainID, folder, user, FormatTime(since)).Scan(&n)
	return n, err
}

// ForgetLeechLogins deletes the addresses last seen before before.
func ForgetLeechLogins(ctx context.Context, q querier, before time.Time) error {
	_, err := q.ExecContext(ctx, `DELETE FROM leech_logins WHERE last_at < ?`, FormatTime(before))
	return err
}

// ForgetLeechUser deletes a user's addresses (when it is locked).
func ForgetLeechUser(ctx context.Context, q querier, domainID, folder, user string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM leech_logins WHERE domain_id = ? AND folder = ? AND user = ?`, domainID, folder, user)
	return err
}
