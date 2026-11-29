package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"
)

// SystemBackup is a backup of the panel's database and the server's
// configuration (ADM-BAK-05).
type SystemBackup struct {
	ID           string
	Kind         string // manual or scheduled
	Status       string // running, ok or failed
	File         string
	Size         int64
	SHA256       string
	Files        int
	Detail       string
	JobID        string
	RemoteStatus string
	RemoteDetail string
	CreatedAt    time.Time
	FinishedAt   *time.Time
}

const systemBackupColumns = `id, kind, status, file, size, sha256, files, detail, job_id, remote_status, remote_detail, created_at, finished_at`

func scanSystemBackup(s scanner) (*SystemBackup, error) {
	var b SystemBackup
	var created string
	var finished sql.NullString
	err := s.Scan(&b.ID, &b.Kind, &b.Status, &b.File, &b.Size, &b.SHA256, &b.Files, &b.Detail, &b.JobID, &b.RemoteStatus, &b.RemoteDetail, &created, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if b.CreatedAt, err = ParseTime(created); err != nil {
		return nil, err
	}
	if finished.Valid {
		t, err := ParseTime(finished.String)
		if err != nil {
			return nil, err
		}
		b.FinishedAt = &t
	}
	return &b, nil
}

// SystemBackups lists the system backups, newest first.
func SystemBackups(ctx context.Context, q querier) ([]SystemBackup, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+systemBackupColumns+` FROM system_backups ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SystemBackup
	for rows.Next() {
		b, err := scanSystemBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

// SystemBackupByID returns one system backup.
func (db *DB) SystemBackupByID(ctx context.Context, id string) (*SystemBackup, error) {
	return scanSystemBackup(db.R.QueryRowContext(ctx, `SELECT `+systemBackupColumns+` FROM system_backups WHERE id = ?`, id))
}

// InsertSystemBackup records a system backup that is starting.
func InsertSystemBackup(ctx context.Context, q querier, b *SystemBackup) error {
	b.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO system_backups (id, kind, status, job_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		b.ID, b.Kind, b.Status, b.JobID, FormatTime(b.CreatedAt))
	return err
}

// FinishSystemBackup records how a system backup ended.
func FinishSystemBackup(ctx context.Context, q querier, b *SystemBackup) error {
	now := time.Now().UTC()
	b.FinishedAt = &now
	return execOne(ctx, q, `UPDATE system_backups SET status = ?, file = ?, size = ?, sha256 = ?, files = ?, detail = ?, finished_at = ? WHERE id = ?`,
		b.Status, b.File, b.Size, b.SHA256, b.Files, b.Detail, FormatTime(now), b.ID)
}

// SetSystemBackupRemote records the copy of a system backup off the server.
func SetSystemBackupRemote(ctx context.Context, q querier, id, status, detail string) error {
	return execOne(ctx, q, `UPDATE system_backups SET remote_status = ?, remote_detail = ? WHERE id = ?`, status, detail, id)
}

// DeleteSystemBackup removes a system backup's record.
func DeleteSystemBackup(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `DELETE FROM system_backups WHERE id = ?`, id)
}

// Snapshot writes a consistent copy of the database to path (replacing a
// file left there), readable by its owner only.
func (db *DB) Snapshot(ctx context.Context, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := db.W.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
