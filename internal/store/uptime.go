package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Uptime states of a check.
const (
	UptimeUnknown = "unknown" // not looked at yet
	UptimeUp      = "up"
	UptimeDown    = "down"
)

// UptimeCheck is one watched page of a domain.
type UptimeCheck struct {
	ID         string
	AccountID  string
	DomainID   string
	DomainName string
	Path       string
	Enabled    bool
	State      string
	Fails      int
	DownSince  *time.Time
	LastAt     *time.Time
	LastStatus int
	LastMS     int
	LastError  string
	CreatedAt  time.Time
}

// UptimeSample is one look.
type UptimeSample struct {
	At     time.Time
	OK     bool
	Status int
	MS     int
}

const uptimeColumns = `c.id, c.account_id, c.domain_id, d.name, c.path, c.enabled, c.state, c.fails,
	c.down_since, c.last_at, c.last_status, c.last_ms, c.last_error, c.created_at`

const uptimeFrom = ` FROM uptime_checks c JOIN domains d ON d.id = c.domain_id `

func scanUptime(s scanner) (*UptimeCheck, error) {
	var c UptimeCheck
	var down, last sql.NullString
	var created string
	var enabled int
	err := s.Scan(&c.ID, &c.AccountID, &c.DomainID, &c.DomainName, &c.Path, &enabled, &c.State, &c.Fails,
		&down, &last, &c.LastStatus, &c.LastMS, &c.LastError, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.Enabled = enabled != 0
	var errs [3]error
	c.DownSince, errs[0] = NullTime(down)
	c.LastAt, errs[1] = NullTime(last)
	c.CreatedAt, errs[2] = ParseTime(created)
	return &c, errors.Join(errs[:]...)
}

func queryUptime(ctx context.Context, q querier, where string, args ...any) ([]UptimeCheck, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+uptimeColumns+uptimeFrom+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UptimeCheck{}
	for rows.Next() {
		c, err := scanUptime(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// AccountUptimeChecks lists an account's checks.
func (db *DB) AccountUptimeChecks(ctx context.Context, accountID string) ([]UptimeCheck, error) {
	return queryUptime(ctx, db.R, `WHERE c.account_id = ? ORDER BY d.name`, accountID)
}

// EnabledUptimeChecks lists the checks to run, of accounts that are active.
func (db *DB) EnabledUptimeChecks(ctx context.Context) ([]UptimeCheck, error) {
	return queryUptime(ctx, db.R, `JOIN accounts a ON a.id = c.account_id WHERE c.enabled = 1 AND a.status = 'active' ORDER BY c.id`)
}

// UptimeCheckByID returns one check.
func (db *DB) UptimeCheckByID(ctx context.Context, id string) (*UptimeCheck, error) {
	cs, err := queryUptime(ctx, db.R, `WHERE c.id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, ErrNotFound
	}
	return &cs[0], nil
}

// InsertUptimeCheck stores a check.
func InsertUptimeCheck(ctx context.Context, q querier, c *UptimeCheck) error {
	c.CreatedAt = time.Now().UTC()
	c.State = UptimeUnknown
	_, err := q.ExecContext(ctx, `INSERT INTO uptime_checks (id, account_id, domain_id, path, enabled, state, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, c.ID, c.AccountID, c.DomainID, c.Path, b2i(c.Enabled), c.State, FormatTime(c.CreatedAt))
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// CountUptimeChecks counts an account's checks.
func CountUptimeChecks(ctx context.Context, q querier, accountID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM uptime_checks WHERE account_id = ?`, accountID).Scan(&n)
	return n, err
}

// UpdateUptimeCheck changes the path and the switch; a changed page, or one
// switched off, starts over.
func UpdateUptimeCheck(ctx context.Context, q querier, id, path string, enabled bool) error {
	// In an UPDATE the right-hand sides see the row as it was, so the new
	// switch is passed in again.
	_, err := q.ExecContext(ctx, `UPDATE uptime_checks SET path = ?, enabled = ?,
		state = CASE WHEN path != ? OR ? = 0 THEN 'unknown' ELSE state END,
		fails = CASE WHEN path != ? OR ? = 0 THEN 0 ELSE fails END,
		down_since = CASE WHEN path != ? OR ? = 0 THEN NULL ELSE down_since END
		WHERE id = ?`, path, b2i(enabled), path, b2i(enabled), path, b2i(enabled), path, b2i(enabled), id)
	return err
}

// DeleteUptimeCheck removes a check and its samples.
func DeleteUptimeCheck(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM uptime_checks WHERE id = ?`, id)
	return err
}

// RecordUptime saves a look and the check's new state.
func (db *DB) RecordUptime(ctx context.Context, c *UptimeCheck, s UptimeSample) error {
	return db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO uptime_samples (check_id, at, ok, status, ms) VALUES (?, ?, ?, ?, ?)`,
			c.ID, FormatTime(s.At), b2i(s.OK), s.Status, s.MS); err != nil {
			return err
		}
		var down any
		if c.DownSince != nil {
			down = FormatTime(*c.DownSince)
		}
		_, err := tx.ExecContext(ctx, `UPDATE uptime_checks SET state = ?, fails = ?, down_since = ?, last_at = ?,
			last_status = ?, last_ms = ?, last_error = ? WHERE id = ?`,
			c.State, c.Fails, down, FormatTime(s.At), s.Status, s.MS, c.LastError, c.ID)
		return err
	})
}

// UptimeSamples returns a check's looks since a time, oldest first.
func (db *DB) UptimeSamples(ctx context.Context, checkID string, since time.Time) ([]UptimeSample, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT at, ok, status, ms FROM uptime_samples WHERE check_id = ? AND at >= ? ORDER BY at`,
		checkID, FormatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UptimeSample{}
	for rows.Next() {
		var s UptimeSample
		var at string
		var ok int
		if err := rows.Scan(&at, &ok, &s.Status, &s.MS); err != nil {
			return nil, err
		}
		s.OK = ok != 0
		if s.At, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// PruneUptimeSamples deletes the looks older than a time.
func (db *DB) PruneUptimeSamples(ctx context.Context, before time.Time) error {
	_, err := db.W.ExecContext(ctx, `DELETE FROM uptime_samples WHERE at < ?`, FormatTime(before))
	return err
}
