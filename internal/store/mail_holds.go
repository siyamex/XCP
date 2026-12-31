package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// HeldAuto is held_by for a hold the panel set by itself.
const HeldAuto = "auto"

// MailHold is an account whose outgoing mail is held.
type MailHold struct {
	AccountID string
	Username  string
	Reason    string
	HeldBy    string
	HeldAt    time.Time
}

// MailHolds returns the held accounts, newest first.
func (db *DB) MailHolds(ctx context.Context) ([]MailHold, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT h.account_id, a.username, h.reason, h.held_by, h.held_at
		FROM mail_holds h JOIN accounts a ON a.id = h.account_id ORDER BY h.held_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MailHold{}
	for rows.Next() {
		var h MailHold
		var at string
		if err := rows.Scan(&h.AccountID, &h.Username, &h.Reason, &h.HeldBy, &at); err != nil {
			return nil, err
		}
		if h.HeldAt, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// MailHoldOf returns an account's hold; found is false without one.
func (db *DB) MailHoldOf(ctx context.Context, accountID string) (h MailHold, found bool, err error) {
	var at string
	err = db.R.QueryRowContext(ctx, `SELECT account_id, reason, held_by, held_at FROM mail_holds WHERE account_id = ?`, accountID).
		Scan(&h.AccountID, &h.Reason, &h.HeldBy, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return MailHold{}, false, nil
	}
	if err != nil {
		return MailHold{}, false, err
	}
	h.HeldAt, err = ParseTime(at)
	return h, err == nil, err
}

// SetMailHold holds an account's outgoing mail; an existing hold stays as it is.
// It reports whether the account was not held before.
func SetMailHold(ctx context.Context, q querier, h MailHold) (bool, error) {
	res, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO mail_holds (account_id, reason, held_by, held_at) VALUES (?, ?, ?, ?)`,
		h.AccountID, h.Reason, h.HeldBy, FormatTime(h.HeldAt))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteMailHold releases an account's mail; it reports whether it was held.
func DeleteMailHold(ctx context.Context, q querier, accountID string) (bool, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM mail_holds WHERE account_id = ?`, accountID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// OutgoingResult is what happened to the mail sent from one domain to other servers.
type OutgoingResult struct {
	Domain string
	Total  int
	Failed int // deferred, bounced or expired
}

// OutgoingResults counts, per sender domain, the deliveries to other
// servers since a time (deliveries into local mailboxes, refusals on
// arrival and mail waiting for the sending limit are left out).
func (db *DB) OutgoingResults(ctx context.Context, since time.Time) ([]OutgoingResult, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT sender_domain, COUNT(*),
		SUM(CASE WHEN status IN ('deferred', 'bounced', 'expired') THEN 1 ELSE 0 END)
		FROM mail_deliveries WHERE at >= ? AND sender_domain <> '' AND status <> 'rejected'
		AND instr(relay, 'dovecot-lmtp') = 0 AND relay <> 'xcpmail' GROUP BY sender_domain`, FormatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutgoingResult
	for rows.Next() {
		var r OutgoingResult
		if err := rows.Scan(&r.Domain, &r.Total, &r.Failed); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
