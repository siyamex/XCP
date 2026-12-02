package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Import is an account imported from another panel's backup.
type Import struct {
	ID        string
	Source    string
	File      string
	OldUser   string
	Username  string
	AccountID string
	Status    string // running, ok, failed
	Log       []string
	Warnings  []string
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

const importColumns = `id, source, file, old_user, username, COALESCE(account_id, ''), status, log, warnings, created_by, created_at, updated_at`

func scanImport(sc scanner) (*Import, error) {
	var i Import
	var logs, warns, created, updated string
	err := sc.Scan(&i.ID, &i.Source, &i.File, &i.OldUser, &i.Username, &i.AccountID, &i.Status, &logs, &warns, &i.CreatedBy, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [4]error
	errs[0] = json.Unmarshal([]byte(logs), &i.Log)
	errs[1] = json.Unmarshal([]byte(warns), &i.Warnings)
	i.CreatedAt, errs[2] = ParseTime(created)
	i.UpdatedAt, errs[3] = ParseTime(updated)
	return &i, errors.Join(errs[:]...)
}

// InsertImport adds an import.
func InsertImport(ctx context.Context, q querier, i *Import) error {
	now := FormatTime(time.Now().UTC())
	_, err := q.ExecContext(ctx, `INSERT INTO imports (id, source, file, old_user, username, status, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, i.ID, i.Source, i.File, i.OldUser, i.Username, i.Status, i.CreatedBy, now, now)
	return err
}

// ImportByID returns an import.
func ImportByID(ctx context.Context, q querier, id string) (*Import, error) {
	return scanImport(q.QueryRowContext(ctx, `SELECT `+importColumns+` FROM imports WHERE id = ?`, id))
}

// ListImports returns the imports, newest first.
func ListImports(ctx context.Context, q querier, limit int) ([]Import, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+importColumns+` FROM imports ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Import
	for rows.Next() {
		i, err := scanImport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *i)
	}
	return out, rows.Err()
}

// SaveImport stores an import's progress.
func SaveImport(ctx context.Context, q querier, i *Import) error {
	logs, err1 := json.Marshal(i.Log)
	warns, err2 := json.Marshal(i.Warnings)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return execOne(ctx, q, `UPDATE imports SET source = ?, old_user = ?, username = ?, account_id = ?, status = ?, log = ?, warnings = ?, updated_at = ? WHERE id = ?`,
		i.Source, i.OldUser, i.Username, nullIfEmpty(i.AccountID), i.Status, string(logs), string(warns), FormatTime(time.Now().UTC()), i.ID)
}

// PendingAccountJobs counts an account's jobs that have not finished.
func PendingAccountJobs(ctx context.Context, q querier, accountID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE account_id = ? AND status IN ('queued', 'running')`, accountID).Scan(&n)
	return n, err
}
