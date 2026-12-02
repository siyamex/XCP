package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// TransferSource is a server accounts are transferred from (ADM-MIG-04).
type TransferSource struct {
	ID          string
	Name        string
	Host        string
	Port        int
	Username    string
	PublicKey   string
	KeyEnc      []byte
	PasswordEnc []byte
	HostKey     string
	CreatedAt   time.Time
}

const transferSourceColumns = `id, name, host, port, username, public_key, key_enc, password_enc, host_key, created_at`

func scanTransferSource(sc scanner) (*TransferSource, error) {
	var s TransferSource
	var created string
	err := sc.Scan(&s.ID, &s.Name, &s.Host, &s.Port, &s.Username, &s.PublicKey, &s.KeyEnc, &s.PasswordEnc, &s.HostKey, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.CreatedAt, err = ParseTime(created)
	return &s, err
}

// ListTransferSources returns the sources by name.
func ListTransferSources(ctx context.Context, q querier) ([]TransferSource, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+transferSourceColumns+` FROM transfer_sources ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TransferSource
	for rows.Next() {
		s, err := scanTransferSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// TransferSourceByID returns one source.
func TransferSourceByID(ctx context.Context, q querier, id string) (*TransferSource, error) {
	return scanTransferSource(q.QueryRowContext(ctx, `SELECT `+transferSourceColumns+` FROM transfer_sources WHERE id = ?`, id))
}

// InsertTransferSource adds a source; ErrConflict: the name is taken.
func InsertTransferSource(ctx context.Context, q querier, s *TransferSource) error {
	_, err := q.ExecContext(ctx, `INSERT INTO transfer_sources (id, name, host, port, username, public_key, key_enc, password_enc, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, s.Name, s.Host, s.Port, s.Username, s.PublicKey, s.KeyEnc, s.PasswordEnc, FormatTime(s.CreatedAt))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// SetTransferHostKey pins (or, with "", forgets) a source's host key.
func SetTransferHostKey(ctx context.Context, q querier, id, key string) error {
	return execOne(ctx, q, `UPDATE transfer_sources SET host_key = ? WHERE id = ?`, key, id)
}

// DeleteTransferSource removes a source.
func DeleteTransferSource(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `DELETE FROM transfer_sources WHERE id = ?`, id)
}

// Transfer is one account brought over from a source.
type Transfer struct {
	ID         string
	SourceID   string
	SourceName string
	RemoteUser string
	Username   string
	ImportID   string
	Status     string
	Log        []string
	CreatedBy  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

const transferColumns = `id, COALESCE(source_id, ''), source_name, remote_user, username, import_id, status, log, created_by, created_at, updated_at`

func scanTransfer(sc scanner) (*Transfer, error) {
	var t Transfer
	var logs, created, updated string
	err := sc.Scan(&t.ID, &t.SourceID, &t.SourceName, &t.RemoteUser, &t.Username, &t.ImportID, &t.Status, &logs, &t.CreatedBy, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [3]error
	errs[0] = json.Unmarshal([]byte(logs), &t.Log)
	t.CreatedAt, errs[1] = ParseTime(created)
	t.UpdatedAt, errs[2] = ParseTime(updated)
	return &t, errors.Join(errs[:]...)
}

// InsertTransfer adds a transfer.
func InsertTransfer(ctx context.Context, q querier, t *Transfer) error {
	now := FormatTime(time.Now().UTC())
	_, err := q.ExecContext(ctx, `INSERT INTO transfers (id, source_id, source_name, remote_user, username, status, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, t.ID, nullIfEmpty(t.SourceID), t.SourceName, t.RemoteUser, t.Username, t.Status, t.CreatedBy, now, now)
	return err
}

// TransferByID returns one transfer.
func TransferByID(ctx context.Context, q querier, id string) (*Transfer, error) {
	return scanTransfer(q.QueryRowContext(ctx, `SELECT `+transferColumns+` FROM transfers WHERE id = ?`, id))
}

// ListTransfers returns the latest transfers.
func ListTransfers(ctx context.Context, q querier, limit int) ([]Transfer, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+transferColumns+` FROM transfers ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transfer
	for rows.Next() {
		t, err := scanTransfer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// SaveTransfer stores a transfer's progress.
func SaveTransfer(ctx context.Context, q querier, t *Transfer) error {
	logs, err := json.Marshal(t.Log)
	if err != nil {
		return err
	}
	return execOne(ctx, q, `UPDATE transfers SET import_id = ?, status = ?, log = ?, updated_at = ? WHERE id = ?`,
		t.ImportID, t.Status, string(logs), FormatTime(time.Now().UTC()), t.ID)
}
