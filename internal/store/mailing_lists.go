package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MailingList is a Mailman list of an account.
type MailingList struct {
	ID        string
	AccountID string
	Domain    string
	Name      string
	Archive   string // never, private or public (ADR-0158)
	CreatedAt time.Time
}

const listColumns = `id, account_id, domain, name, archive, created_at`

func scanList(s scanner) (*MailingList, error) {
	var l MailingList
	var created string
	err := s.Scan(&l.ID, &l.AccountID, &l.Domain, &l.Name, &l.Archive, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	l.CreatedAt, err = ParseTime(created)
	return &l, err
}

// AccountMailingLists lists an account's lists.
func (db *DB) AccountMailingLists(ctx context.Context, accountID string) ([]MailingList, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+listColumns+` FROM mailing_lists WHERE account_id = ? ORDER BY domain, name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MailingList{}
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// MailingListByID returns a list; ErrNotFound if there is none.
func (db *DB) MailingListByID(ctx context.Context, id string) (*MailingList, error) {
	return scanList(db.R.QueryRowContext(ctx, `SELECT `+listColumns+` FROM mailing_lists WHERE id = ?`, id))
}

// DomainMailingListCount counts the lists on a domain, of any account.
func (db *DB) DomainMailingListCount(ctx context.Context, q querier, domain string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM mailing_lists WHERE domain = ?`, domain).Scan(&n)
	return n, err
}

// CountAccountMailingLists counts an account's lists.
func CountAccountMailingLists(ctx context.Context, q querier, accountID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM mailing_lists WHERE account_id = ?`, accountID).Scan(&n)
	return n, err
}

// InsertMailingList stores a list.
func InsertMailingList(ctx context.Context, q querier, l *MailingList) error {
	l.CreatedAt = time.Now().UTC()
	if l.Archive == "" {
		l.Archive = "never"
	}
	_, err := q.ExecContext(ctx, `INSERT INTO mailing_lists (`+listColumns+`) VALUES (?, ?, ?, ?, ?, ?)`, l.ID, l.AccountID, l.Domain, l.Name, l.Archive, FormatTime(l.CreatedAt))
	return err
}

// DeleteMailingList removes a list's record.
func DeleteMailingList(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM mailing_lists WHERE id = ?`, id)
	return err
}

// MailingListByAddress returns the list name@domain; ErrNotFound if there is none.
func (db *DB) MailingListByAddress(ctx context.Context, name, domain string) (*MailingList, error) {
	return scanList(db.R.QueryRowContext(ctx, `SELECT `+listColumns+` FROM mailing_lists WHERE name = ? AND domain = ?`, name, domain))
}

// AllMailingLists lists every list, for keeping Mailman's settings in line with the panel's.
func (db *DB) AllMailingLists(ctx context.Context) ([]MailingList, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+listColumns+` FROM mailing_lists ORDER BY domain, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MailingList{}
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// SetMailingListArchive records a list's archive setting.
func SetMailingListArchive(ctx context.Context, q querier, id, archive string) error {
	_, err := q.ExecContext(ctx, `UPDATE mailing_lists SET archive = ? WHERE id = ?`, archive, id)
	return err
}
