package store

import (
	"context"
	"time"
)

// ServiceRestart is an automatic restart of a stopped service (ADM-SVC-02).
type ServiceRestart struct {
	ID        string
	Service   string
	OK        bool
	Detail    string
	CreatedAt time.Time
}

// InsertServiceRestart records a restart; restarts older than 30 days go.
func InsertServiceRestart(ctx context.Context, q querier, r ServiceRestart) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM service_restarts WHERE created_at < ?`, FormatTime(r.CreatedAt.Add(-30*24*time.Hour))); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO service_restarts (id, service, ok, detail, created_at) VALUES (?, ?, ?, ?, ?)`,
		r.ID, r.Service, r.OK, r.Detail, FormatTime(r.CreatedAt))
	return err
}

// CountServiceRestarts counts a service's restarts since a time.
func CountServiceRestarts(ctx context.Context, q querier, service string, since time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM service_restarts WHERE service = ? AND created_at >= ?`, service, FormatTime(since)).Scan(&n)
	return n, err
}

// RecentServiceRestarts lists the latest restarts, newest first.
func RecentServiceRestarts(ctx context.Context, q querier, limit int) ([]ServiceRestart, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, service, ok, detail, created_at FROM service_restarts ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServiceRestart
	for rows.Next() {
		var r ServiceRestart
		var at string
		if err := rows.Scan(&r.ID, &r.Service, &r.OK, &r.Detail, &at); err != nil {
			return nil, err
		}
		if r.CreatedAt, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
