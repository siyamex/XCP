package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// WebdiskUser is a WebDAV login of an account.
type WebdiskUser struct {
	ID           string
	AccountID    string
	Name         string
	Folder       string // relative to the home; "" is the home
	PasswordHash string
	ReadOnly     bool
	Enabled      bool
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

const webdiskColumns = `id, account_id, name, folder, password_hash, read_only, enabled, created_at, last_used_at`

func scanWebdisk(s scanner) (*WebdiskUser, error) {
	var u WebdiskUser
	var ro, en int
	var created string
	var last sql.NullString
	err := s.Scan(&u.ID, &u.AccountID, &u.Name, &u.Folder, &u.PasswordHash, &ro, &en, &created, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.ReadOnly, u.Enabled = ro != 0, en != 0
	var errs [2]error
	u.CreatedAt, errs[0] = ParseTime(created)
	u.LastUsedAt, errs[1] = NullTime(last)
	return &u, errors.Join(errs[:]...)
}

// AccountWebdiskUsers lists an account's Web Disk users.
func (db *DB) AccountWebdiskUsers(ctx context.Context, accountID string) ([]WebdiskUser, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+webdiskColumns+` FROM webdisk_users WHERE account_id = ? ORDER BY name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebdiskUser{}
	for rows.Next() {
		u, err := scanWebdisk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// WebdiskUserByID returns one user.
func (db *DB) WebdiskUserByID(ctx context.Context, id string) (*WebdiskUser, error) {
	return scanWebdisk(db.R.QueryRowContext(ctx, `SELECT `+webdiskColumns+` FROM webdisk_users WHERE id = ?`, id))
}

// WebdiskUserByLogin returns the user named name of the account with that username.
func (db *DB) WebdiskUserByLogin(ctx context.Context, accountUsername, name string) (*WebdiskUser, error) {
	return scanWebdisk(db.R.QueryRowContext(ctx, `SELECT `+webdiskColumns+` FROM webdisk_users WHERE name = ? AND account_id = (SELECT id FROM accounts WHERE username = ?)`, name, accountUsername))
}

// InsertWebdiskUser stores a user.
func InsertWebdiskUser(ctx context.Context, q querier, u *WebdiskUser) error {
	u.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO webdisk_users (id, account_id, name, folder, password_hash, read_only, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.AccountID, u.Name, u.Folder, u.PasswordHash, b2i(u.ReadOnly), b2i(u.Enabled), FormatTime(u.CreatedAt))
	return err
}

// UpdateWebdiskUser changes the folder, the switches and the password hash.
func UpdateWebdiskUser(ctx context.Context, q querier, u *WebdiskUser) error {
	_, err := q.ExecContext(ctx, `UPDATE webdisk_users SET folder = ?, password_hash = ?, read_only = ?, enabled = ? WHERE id = ?`,
		u.Folder, u.PasswordHash, b2i(u.ReadOnly), b2i(u.Enabled), u.ID)
	return err
}

// DeleteWebdiskUser removes a user.
func DeleteWebdiskUser(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM webdisk_users WHERE id = ?`, id)
	return err
}

// CountWebdiskUsers counts an account's users.
func CountWebdiskUsers(ctx context.Context, q querier, accountID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM webdisk_users WHERE account_id = ?`, accountID).Scan(&n)
	return n, err
}

// TouchWebdiskUser records that a user was just used.
func (db *DB) TouchWebdiskUser(ctx context.Context, id string, t time.Time) error {
	_, err := db.W.ExecContext(ctx, `UPDATE webdisk_users SET last_used_at = ? WHERE id = ?`, FormatTime(t), id)
	return err
}
