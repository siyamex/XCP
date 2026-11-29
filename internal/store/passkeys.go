package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Passkey is a WebAuthn credential of a login (ADR-0048).
type Passkey struct {
	ID           string
	LoginID      string
	Name         string
	CredentialID []byte
	Credential   string // JSON
	RPID         string
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

const passkeyColumns = `id, login_id, name, credential_id, credential, rp_id, created_at, last_used_at` //nolint:gosec // G101: column names, not a secret

func scanPasskey(sc interface{ Scan(...any) error }) (*Passkey, error) {
	var p Passkey
	var created string
	var used sql.NullString
	err := sc.Scan(&p.ID, &p.LoginID, &p.Name, &p.CredentialID, &p.Credential, &p.RPID, &created, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.CreatedAt, err = ParseTime(created); err != nil {
		return nil, err
	}
	if used.Valid {
		t, err := ParseTime(used.String)
		if err != nil {
			return nil, err
		}
		p.LastUsedAt = &t
	}
	return &p, nil
}

// LoginPasskeys returns a login's passkeys, oldest first.
func LoginPasskeys(ctx context.Context, q querier, loginID string) ([]Passkey, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+passkeyColumns+` FROM passkeys WHERE login_id = ? ORDER BY created_at, id`, loginID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// CountPasskeys counts a login's passkeys.
func CountPasskeys(ctx context.Context, q querier, loginID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE login_id = ?`, loginID).Scan(&n)
	return n, err
}

// PasskeyByCredentialID finds a passkey by the authenticator's credential ID.
func PasskeyByCredentialID(ctx context.Context, q querier, credID []byte) (*Passkey, error) {
	return scanPasskey(q.QueryRowContext(ctx, `SELECT `+passkeyColumns+` FROM passkeys WHERE credential_id = ?`, credID))
}

// InsertPasskey adds a passkey. ErrConflict: the credential is registered already.
func InsertPasskey(ctx context.Context, q querier, p *Passkey) error {
	_, err := q.ExecContext(ctx, `INSERT INTO passkeys (`+passkeyColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, NULL)`,
		p.ID, p.LoginID, p.Name, p.CredentialID, p.Credential, p.RPID, FormatTime(p.CreatedAt))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// UsePasskey stores the credential after a sign-in (its new sign count) and when.
func UsePasskey(ctx context.Context, q querier, id, credential string, at time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE passkeys SET credential = ?, last_used_at = ? WHERE id = ?`, credential, FormatTime(at), id)
	return err
}

// DeletePasskey removes one of a login's passkeys.
func DeletePasskey(ctx context.Context, q querier, loginID, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND login_id = ?`, id, loginID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteLoginPasskeys removes all of a login's passkeys.
func DeleteLoginPasskeys(ctx context.Context, q querier, loginID string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM passkeys WHERE login_id = ?`, loginID)
	return err
}

// CountRecoveryCodes counts a login's unused recovery codes.
func CountRecoveryCodes(ctx context.Context, q querier, loginID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE login_id = ? AND used_at IS NULL`, loginID).Scan(&n)
	return n, err
}
