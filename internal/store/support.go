package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

// A helper's login of a support link has a name of this shape (ADR-0101); nobody else may take one.
var supportLoginRe = regexp.MustCompile(`^support[0-9a-f]{8}$`)

// IsSupportLogin reports whether a login name is one made for a support link.
func IsSupportLogin(username string) bool { return supportLoginRe.MatchString(username) }

// SupportLink is a link that gives a helper time-limited access.
type SupportLink struct {
	ID        string
	TokenHash []byte
	LoginID   string
	Note      string
	Areas     []string
	CreatedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	UsedIP    string
	RevokedAt *time.Time
}

const supportColumns = `id, token_hash, login_id, note, areas, created_by, created_at, expires_at, used_at, used_ip, revoked_at`

func scanSupport(s scanner) (*SupportLink, error) {
	var l SupportLink
	var areas, created, expires string
	var used, revoked sql.NullString
	err := s.Scan(&l.ID, &l.TokenHash, &l.LoginID, &l.Note, &areas, &l.CreatedBy, &created, &expires, &used, &l.UsedIP, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(areas), &l.Areas); err != nil {
		return nil, err
	}
	var errs [4]error
	l.CreatedAt, errs[0] = ParseTime(created)
	l.ExpiresAt, errs[1] = ParseTime(expires)
	l.UsedAt, errs[2] = NullTime(used)
	l.RevokedAt, errs[3] = NullTime(revoked)
	return &l, errors.Join(errs[:]...)
}

// InsertSupportLink stores a link.
func InsertSupportLink(ctx context.Context, q querier, l *SupportLink) error {
	areas, _ := json.Marshal(l.Areas)
	l.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO support_links (`+supportColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, '', NULL)`,
		l.ID, l.TokenHash, l.LoginID, l.Note, string(areas), l.CreatedBy, FormatTime(l.CreatedAt), FormatTime(l.ExpiresAt))
	return err
}

// SupportLinks lists links, newest first.
func SupportLinks(ctx context.Context, q querier) ([]SupportLink, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+supportColumns+` FROM support_links ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SupportLink
	for rows.Next() {
		l, err := scanSupport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// SupportLinkByID returns one.
func SupportLinkByID(ctx context.Context, q querier, id string) (*SupportLink, error) {
	return scanSupport(q.QueryRowContext(ctx, `SELECT `+supportColumns+` FROM support_links WHERE id = ?`, id))
}

// SupportLinkByHash returns the link of a token's hash.
func SupportLinkByHash(ctx context.Context, q querier, hash []byte) (*SupportLink, error) {
	return scanSupport(q.QueryRowContext(ctx, `SELECT `+supportColumns+` FROM support_links WHERE token_hash = ?`, hash))
}

// UseSupportLink marks a link used, once: false when it was used or revoked already.
func UseSupportLink(ctx context.Context, q querier, id, ip string, at time.Time) (bool, error) {
	res, err := q.ExecContext(ctx, `UPDATE support_links SET used_at = ?, used_ip = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
		FormatTime(at), ip, id, FormatTime(at))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RevokeSupportLink ends a link.
func RevokeSupportLink(ctx context.Context, q querier, id string, at time.Time) error {
	return execOne(ctx, q, `UPDATE support_links SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, FormatTime(at), id)
}

// DeleteSupportLink removes a link's row.
func DeleteSupportLink(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM support_links WHERE id = ?`, id)
	return err
}
