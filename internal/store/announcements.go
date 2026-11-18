package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Announcement is a message on dashboards (ADR-0045).
type Announcement struct {
	ID        string
	OwnerID   string // "" = the admin
	Audience  string // customers, resellers or all
	Level     string // info or warning
	Title     string
	Body      string
	StartsAt  time.Time
	EndsAt    *time.Time
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

const announcementColumns = `id, owner_id, audience, level, title, body, starts_at, ends_at, created_by, created_at, updated_at`

func scanAnnouncement(sc interface{ Scan(...any) error }) (*Announcement, error) {
	var a Announcement
	var starts, created, updated string
	var ends sql.NullString
	err := sc.Scan(&a.ID, &a.OwnerID, &a.Audience, &a.Level, &a.Title, &a.Body, &starts, &ends, &a.CreatedBy, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [4]error
	a.StartsAt, errs[0] = ParseTime(starts)
	a.CreatedAt, errs[1] = ParseTime(created)
	a.UpdatedAt, errs[2] = ParseTime(updated)
	if ends.Valid {
		t, err := ParseTime(ends.String)
		a.EndsAt, errs[3] = &t, err
	}
	return &a, errors.Join(errs[:]...)
}

func queryAnnouncements(ctx context.Context, q querier, query string, args ...any) ([]Announcement, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func endsArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return FormatTime(*t)
}

// OwnerAnnouncements returns an owner's announcements, newest start first.
func OwnerAnnouncements(ctx context.Context, q querier, ownerID string) ([]Announcement, error) {
	return queryAnnouncements(ctx, q, `SELECT `+announcementColumns+` FROM announcements WHERE owner_id = ?
		ORDER BY starts_at DESC, created_at DESC, rowid DESC`, ownerID)
}

// AnnouncementByID returns one announcement.
func AnnouncementByID(ctx context.Context, q querier, id string) (*Announcement, error) {
	return scanAnnouncement(q.QueryRowContext(ctx, `SELECT `+announcementColumns+` FROM announcements WHERE id = ?`, id))
}

// PutAnnouncement adds or replaces an announcement.
func PutAnnouncement(ctx context.Context, q querier, a *Announcement) error {
	_, err := q.ExecContext(ctx, `INSERT INTO announcements (`+announcementColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET audience = excluded.audience, level = excluded.level, title = excluded.title,
		body = excluded.body, starts_at = excluded.starts_at, ends_at = excluded.ends_at, updated_at = excluded.updated_at`,
		a.ID, a.OwnerID, a.Audience, a.Level, a.Title, a.Body, FormatTime(a.StartsAt), endsArg(a.EndsAt),
		a.CreatedBy, FormatTime(a.CreatedAt), FormatTime(a.UpdatedAt))
	return err
}

// DeleteAnnouncement removes one.
func DeleteAnnouncement(ctx context.Context, q querier, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM announcements WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CurrentAnnouncements returns what a login sees now: the announcements of
// the given owners for one of the audiences, started and not ended, not
// dismissed by the login; warnings first, then newest.
func CurrentAnnouncements(ctx context.Context, q querier, loginID string, now time.Time, owners, audiences []string) ([]Announcement, error) {
	if len(owners) == 0 || len(audiences) == 0 {
		return []Announcement{}, nil
	}
	args := []any{FormatTime(now), FormatTime(now), loginID}
	query := `SELECT ` + announcementColumns + ` FROM announcements a
		WHERE starts_at <= ? AND (ends_at IS NULL OR ends_at > ?)
		AND NOT EXISTS (SELECT 1 FROM announcement_dismissals d WHERE d.announcement_id = a.id AND d.login_id = ?)
		AND owner_id IN (?` + repeatMark(len(owners)-1) + `) AND audience IN (?` + repeatMark(len(audiences)-1) + `)
		ORDER BY level = 'info', starts_at DESC, created_at DESC, a.rowid DESC LIMIT 20`
	for _, o := range owners {
		args = append(args, o)
	}
	for _, a := range audiences {
		args = append(args, a)
	}
	return queryAnnouncements(ctx, q, query, args...)
}

func repeatMark(n int) string {
	s := ""
	for range n {
		s += ", ?"
	}
	return s
}

// DismissAnnouncement hides an announcement from a login.
func DismissAnnouncement(ctx context.Context, q querier, id, loginID string, at time.Time) error {
	_, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO announcement_dismissals (announcement_id, login_id, at) VALUES (?, ?, ?)`,
		id, loginID, FormatTime(at))
	return err
}

// CountDismissals counts the logins that dismissed an announcement.
func CountDismissals(ctx context.Context, q querier, id string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM announcement_dismissals WHERE announcement_id = ?`, id).Scan(&n)
	return n, err
}
