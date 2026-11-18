package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// AlertContact is someone told about alerts (ADR-0044).
type AlertContact struct {
	ID        string
	Name      string
	Channel   string
	TargetEnc []byte
	Hint      string
	Kinds     []string // empty: all
	Enabled   bool
	CreatedAt time.Time
}

const alertContactColumns = `id, name, channel, target_enc, hint, kinds, enabled, created_at`

func scanAlertContact(sc interface{ Scan(...any) error }) (*AlertContact, error) {
	var c AlertContact
	var kinds, at string
	err := sc.Scan(&c.ID, &c.Name, &c.Channel, &c.TargetEnc, &c.Hint, &kinds, &c.Enabled, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(kinds), &c.Kinds); err != nil {
		return nil, err
	}
	c.CreatedAt, err = ParseTime(at)
	return &c, err
}

// ListAlertContacts returns the contacts by name.
func ListAlertContacts(ctx context.Context, q querier) ([]AlertContact, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+alertContactColumns+` FROM alert_contacts ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertContact{}
	for rows.Next() {
		c, err := scanAlertContact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// AlertContactByID returns one contact.
func AlertContactByID(ctx context.Context, q querier, id string) (*AlertContact, error) {
	return scanAlertContact(q.QueryRowContext(ctx, `SELECT `+alertContactColumns+` FROM alert_contacts WHERE id = ?`, id))
}

// PutAlertContact adds or replaces a contact.
func PutAlertContact(ctx context.Context, q querier, c *AlertContact) error {
	if c.Kinds == nil {
		c.Kinds = []string{}
	}
	kinds, _ := json.Marshal(c.Kinds)
	_, err := q.ExecContext(ctx, `INSERT INTO alert_contacts (`+alertContactColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, channel = excluded.channel, target_enc = excluded.target_enc,
		hint = excluded.hint, kinds = excluded.kinds, enabled = excluded.enabled`,
		c.ID, c.Name, c.Channel, c.TargetEnc, c.Hint, string(kinds), c.Enabled, FormatTime(c.CreatedAt))
	return err
}

// DeleteAlertContact removes a contact.
func DeleteAlertContact(ctx context.Context, q querier, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM alert_contacts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Alert is something that is or was wrong.
type Alert struct {
	ID         string
	Kind       string
	Key        string
	Severity   string
	Subject    string
	Detail     string
	OpenedAt   time.Time
	LastSeen   time.Time
	ResolvedAt *time.Time
}

const alertColumns = `id, kind, key, severity, subject, detail, opened_at, last_seen, resolved_at`

func scanAlert(sc interface{ Scan(...any) error }) (*Alert, error) {
	var a Alert
	var opened, seen string
	var resolved sql.NullString
	err := sc.Scan(&a.ID, &a.Kind, &a.Key, &a.Severity, &a.Subject, &a.Detail, &opened, &seen, &resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if a.OpenedAt, err = ParseTime(opened); err != nil {
		return nil, err
	}
	if a.LastSeen, err = ParseTime(seen); err != nil {
		return nil, err
	}
	if resolved.Valid {
		t, err := ParseTime(resolved.String)
		if err != nil {
			return nil, err
		}
		a.ResolvedAt = &t
	}
	return &a, nil
}

func queryAlerts(ctx context.Context, q querier, query string, args ...any) ([]Alert, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// OpenAlerts returns the alerts not resolved, critical first, oldest first.
func OpenAlerts(ctx context.Context, q querier) ([]Alert, error) {
	return queryAlerts(ctx, q, `SELECT `+alertColumns+` FROM alerts WHERE resolved_at IS NULL
		ORDER BY severity = 'warning', opened_at`)
}

// ResolvedAlerts returns the alerts resolved since a time, newest first.
func ResolvedAlerts(ctx context.Context, q querier, since time.Time, limit int) ([]Alert, error) {
	return queryAlerts(ctx, q, `SELECT `+alertColumns+` FROM alerts WHERE resolved_at >= ?
		ORDER BY resolved_at DESC LIMIT ?`, FormatTime(since), limit)
}

// AlertByID returns one alert.
func AlertByID(ctx context.Context, q querier, id string) (*Alert, error) {
	return scanAlert(q.QueryRowContext(ctx, `SELECT `+alertColumns+` FROM alerts WHERE id = ?`, id))
}

// InsertAlert opens an alert.
func InsertAlert(ctx context.Context, q querier, a *Alert) error {
	_, err := q.ExecContext(ctx, `INSERT INTO alerts (`+alertColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
		a.ID, a.Kind, a.Key, a.Severity, a.Subject, a.Detail, FormatTime(a.OpenedAt), FormatTime(a.LastSeen))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// SeeAlert updates an open alert's text, severity and last sighting.
func SeeAlert(ctx context.Context, q querier, a *Alert) error {
	_, err := q.ExecContext(ctx, `UPDATE alerts SET severity = ?, subject = ?, detail = ?, last_seen = ? WHERE id = ?`,
		a.Severity, a.Subject, a.Detail, FormatTime(a.LastSeen), a.ID)
	return err
}

// ResolveAlert closes an alert.
func ResolveAlert(ctx context.Context, q querier, id string, at time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE alerts SET resolved_at = ? WHERE id = ? AND resolved_at IS NULL`, FormatTime(at), id)
	return err
}

// PurgeAlerts deletes alerts resolved before a time.
func PurgeAlerts(ctx context.Context, q querier, before time.Time) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM alerts WHERE resolved_at IS NOT NULL AND resolved_at < ?`, FormatTime(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
