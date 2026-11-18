package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// SSHKey is a public key of an account.
type SSHKey struct {
	ID          string
	AccountID   string
	Name        string
	PublicKey   string
	Fingerprint string
	CreatedAt   time.Time
}

// AccountSSHKeys returns an account's keys, oldest first.
func AccountSSHKeys(ctx context.Context, q querier, accountID string) ([]SSHKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, account_id, name, public_key, fingerprint, created_at FROM ssh_keys
		WHERE account_id = ? ORDER BY created_at, id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SSHKey{}
	for rows.Next() {
		var k SSHKey
		var at string
		if err := rows.Scan(&k.ID, &k.AccountID, &k.Name, &k.PublicKey, &k.Fingerprint, &at); err != nil {
			return nil, err
		}
		if k.CreatedAt, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SSHKeyByID returns one key.
func (db *DB) SSHKeyByID(ctx context.Context, id string) (*SSHKey, error) {
	var k SSHKey
	var at string
	err := db.R.QueryRowContext(ctx, `SELECT id, account_id, name, public_key, fingerprint, created_at FROM ssh_keys WHERE id = ?`, id).
		Scan(&k.ID, &k.AccountID, &k.Name, &k.PublicKey, &k.Fingerprint, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	k.CreatedAt, err = ParseTime(at)
	return &k, err
}

// InsertSSHKey adds a key. ErrConflict means the account has it already.
func InsertSSHKey(ctx context.Context, q querier, k *SSHKey) error {
	k.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO ssh_keys (id, account_id, name, public_key, fingerprint, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		k.ID, k.AccountID, k.Name, k.PublicKey, k.Fingerprint, FormatTime(k.CreatedAt))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrConflict
	}
	return err
}

// DeleteSSHKey removes a key.
func DeleteSSHKey(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `DELETE FROM ssh_keys WHERE id = ?`, id)
}
