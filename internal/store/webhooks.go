package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Delivery states.
const (
	DeliveryPending = "pending"
	DeliveryOK      = "ok"
	DeliveryFailed  = "failed"
)

// Webhook is a receiver of events about an owner's accounts. OwnerID is the reseller's id; empty for the admin's.
type Webhook struct {
	ID           string
	OwnerID      string
	URL          string
	Format       string // json, slack, discord or telegram (ADR-0233)
	SecretSealed []byte
	Events       []string
	Enabled      bool
	Fails        int
	LastAt       *time.Time
	LastStatus   int
	LastError    string
	CreatedAt    time.Time
}

// WebhookDelivery is one event sent (or to be sent) to a webhook.
type WebhookDelivery struct {
	ID         string
	WebhookID  string
	Event      string
	Payload    string
	Status     string
	Attempts   int
	HTTPStatus int
	Detail     string
	CreatedAt  time.Time
	DoneAt     *time.Time
}

const webhookColumns = `id, owner_id, url, format, secret_sealed, events, enabled, fails, last_at, last_status, last_error, created_at`

func scanWebhook(s scanner) (*Webhook, error) {
	var w Webhook
	var events, created string
	var last sql.NullString
	var enabled int
	err := s.Scan(&w.ID, &w.OwnerID, &w.URL, &w.Format, &w.SecretSealed, &events, &enabled, &w.Fails, &last, &w.LastStatus, &w.LastError, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(events), &w.Events); err != nil {
		return nil, err
	}
	w.Enabled = enabled != 0
	var errs [2]error
	w.LastAt, errs[0] = NullTime(last)
	w.CreatedAt, errs[1] = ParseTime(created)
	return &w, errors.Join(errs[:]...)
}

func queryWebhooks(ctx context.Context, q querier, where string, args ...any) ([]Webhook, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+webhookColumns+` FROM webhooks `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	return out, rows.Err()
}

// OwnerWebhooks lists an owner's webhooks.
func (db *DB) OwnerWebhooks(ctx context.Context, ownerID string) ([]Webhook, error) {
	return queryWebhooks(ctx, db.R, `WHERE owner_id = ? ORDER BY created_at`, ownerID)
}

// WebhookByID returns one webhook.
func (db *DB) WebhookByID(ctx context.Context, id string) (*Webhook, error) {
	return scanWebhook(db.R.QueryRowContext(ctx, `SELECT `+webhookColumns+` FROM webhooks WHERE id = ?`, id))
}

// InsertWebhook stores a webhook.
func InsertWebhook(ctx context.Context, q querier, w *Webhook) error {
	w.CreatedAt = time.Now().UTC()
	ev, _ := json.Marshal(w.Events)
	if w.Format == "" {
		w.Format = "json"
	}
	_, err := q.ExecContext(ctx, `INSERT INTO webhooks (id, owner_id, url, format, secret_sealed, events, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.OwnerID, w.URL, w.Format, w.SecretSealed, string(ev), b2i(w.Enabled), FormatTime(w.CreatedAt))
	return err
}

// UpdateWebhook changes what the owner may change; a webhook switched on starts with no failures.
func UpdateWebhook(ctx context.Context, q querier, w *Webhook) error {
	ev, _ := json.Marshal(w.Events)
	_, err := q.ExecContext(ctx, `UPDATE webhooks SET url = ?, format = ?, secret_sealed = ?, events = ?, enabled = ? WHERE id = ?`,
		w.URL, w.Format, w.SecretSealed, string(ev), b2i(w.Enabled), w.ID)
	return err
}

// ResetWebhookFails clears the failure count (a webhook switched on again).
func ResetWebhookFails(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `UPDATE webhooks SET fails = 0 WHERE id = ?`, id)
	return err
}

// DeleteWebhook removes a webhook and its deliveries.
func DeleteWebhook(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id)
	return err
}

// CountWebhooks counts an owner's webhooks.
func CountWebhooks(ctx context.Context, q querier, ownerID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM webhooks WHERE owner_id = ?`, ownerID).Scan(&n)
	return n, err
}

// WebhooksForEvent lists the enabled webhooks of an owner that want an event.
func (db *DB) WebhooksForEvent(ctx context.Context, ownerID, event string) ([]Webhook, error) {
	all, err := queryWebhooks(ctx, db.R, `WHERE owner_id = ? AND enabled = 1 ORDER BY created_at`, ownerID)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, w := range all {
		for _, e := range w.Events {
			if e == event {
				out = append(out, w)
				break
			}
		}
	}
	return out, nil
}

// InsertDelivery stores an event to send.
func InsertDelivery(ctx context.Context, q querier, d *WebhookDelivery) error {
	d.CreatedAt = time.Now().UTC()
	d.Status = DeliveryPending
	_, err := q.ExecContext(ctx, `INSERT INTO webhook_deliveries (id, webhook_id, event, payload, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		d.ID, d.WebhookID, d.Event, d.Payload, d.Status, FormatTime(d.CreatedAt))
	return err
}

const deliveryColumns = `id, webhook_id, event, payload, status, attempts, http_status, detail, created_at, done_at`

func scanDelivery(s scanner) (*WebhookDelivery, error) {
	var d WebhookDelivery
	var created string
	var done sql.NullString
	err := s.Scan(&d.ID, &d.WebhookID, &d.Event, &d.Payload, &d.Status, &d.Attempts, &d.HTTPStatus, &d.Detail, &created, &done)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [2]error
	d.CreatedAt, errs[0] = ParseTime(created)
	d.DoneAt, errs[1] = NullTime(done)
	return &d, errors.Join(errs[:]...)
}

// DeliveryByID returns one delivery.
func (db *DB) DeliveryByID(ctx context.Context, id string) (*WebhookDelivery, error) {
	return scanDelivery(db.R.QueryRowContext(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE id = ?`, id))
}

// WebhookDeliveries lists a webhook's latest deliveries, newest first.
func (db *DB) WebhookDeliveries(ctx context.Context, webhookID string, limit int) ([]WebhookDelivery, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+deliveryColumns+` FROM webhook_deliveries WHERE webhook_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`, webhookID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebhookDelivery{}
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// FinishDelivery records the result of an attempt. done: no more attempts follow.
func (db *DB) FinishDelivery(ctx context.Context, id, status string, httpStatus int, detail string, done bool) error {
	return db.Tx(ctx, func(tx *sql.Tx) error {
		var doneAt any
		if done {
			doneAt = FormatTime(time.Now())
		}
		var hook string
		if err := tx.QueryRowContext(ctx, `UPDATE webhook_deliveries SET status = ?, attempts = attempts + 1, http_status = ?, detail = ?, done_at = ? WHERE id = ? RETURNING webhook_id`,
			status, httpStatus, detail, doneAt, id).Scan(&hook); err != nil {
			return err
		}
		switch {
		case status == DeliveryOK:
			_, err := tx.ExecContext(ctx, `UPDATE webhooks SET fails = 0, last_at = ?, last_status = ?, last_error = '' WHERE id = ?`, FormatTime(time.Now()), httpStatus, hook)
			return err
		case done:
			_, err := tx.ExecContext(ctx, `UPDATE webhooks SET fails = fails + 1, last_at = ?, last_status = ?, last_error = ?,
				enabled = CASE WHEN fails + 1 >= ? THEN 0 ELSE enabled END WHERE id = ?`, FormatTime(time.Now()), httpStatus, detail, MaxWebhookFails, hook)
			return err
		}
		return nil
	})
}

// MaxWebhookFails is how many events in a row may fail for good before the webhook is switched off.
const MaxWebhookFails = 25

// PruneDeliveries deletes deliveries older than a time.
func (db *DB) PruneDeliveries(ctx context.Context, before time.Time) error {
	_, err := db.W.ExecContext(ctx, `DELETE FROM webhook_deliveries WHERE created_at < ?`, FormatTime(before))
	return err
}
