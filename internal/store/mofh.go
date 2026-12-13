package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Statuses of an account at the remote host.
const (
	MofhActive    = "active"
	MofhSuspended = "suspended"
)

// MofhAccount is an account made at a MyOwnFreeHost reseller.
type MofhAccount struct {
	ID         string
	Username   string // the name given when it was made; the API's calls use it
	VPUsername string // the host's own name (hname_12345678)
	Domain     string
	Plan       string
	Email      string
	Status     string
	CreatedBy  string
	CreatedAt  time.Time
}

const mofhColumns = `id, username, vp_username, domain, plan, email, status, created_by, created_at`

func scanMofh(s scanner) (*MofhAccount, error) {
	var a MofhAccount
	var created string
	err := s.Scan(&a.ID, &a.Username, &a.VPUsername, &a.Domain, &a.Plan, &a.Email, &a.Status, &a.CreatedBy, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.CreatedAt, err = ParseTime(created)
	return &a, err
}

// MofhAccounts lists the accounts, newest first.
func (db *DB) MofhAccounts(ctx context.Context) ([]MofhAccount, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+mofhColumns+` FROM mofh_accounts ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MofhAccount{}
	for rows.Next() {
		a, err := scanMofh(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// MofhAccountByID returns one account.
func (db *DB) MofhAccountByID(ctx context.Context, id string) (*MofhAccount, error) {
	return scanMofh(db.R.QueryRowContext(ctx, `SELECT `+mofhColumns+` FROM mofh_accounts WHERE id = ?`, id))
}

// InsertMofhAccount stores an account.
func InsertMofhAccount(ctx context.Context, q querier, a *MofhAccount) error {
	a.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO mofh_accounts (`+mofhColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Username, a.VPUsername, a.Domain, a.Plan, a.Email, a.Status, a.CreatedBy, FormatTime(a.CreatedAt))
	return err
}

// SetMofhStatus changes the status of an account.
func SetMofhStatus(ctx context.Context, q querier, id, status string) error {
	_, err := q.ExecContext(ctx, `UPDATE mofh_accounts SET status = ? WHERE id = ?`, status, id)
	return err
}

// SetMofhPlan changes the plan of an account.
func SetMofhPlan(ctx context.Context, q querier, id, plan string) error {
	_, err := q.ExecContext(ctx, `UPDATE mofh_accounts SET plan = ? WHERE id = ?`, plan, id)
	return err
}

// DeleteMofhAccount forgets an account.
func DeleteMofhAccount(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM mofh_accounts WHERE id = ?`, id)
	return err
}
