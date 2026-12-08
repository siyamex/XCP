package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Language is a translation the admin added (ADM-UI-02).
type Language struct {
	Code      string
	Name      string
	Enabled   bool
	Strings   string // JSON object, key to text
	UpdatedAt time.Time
}

// Languages lists them by code; withStrings false leaves the (large) text out.
func Languages(ctx context.Context, q querier, withStrings bool) ([]Language, error) {
	col := "'{}'"
	if withStrings {
		col = "strings"
	}
	rows, err := q.QueryContext(ctx, `SELECT code, name, enabled, `+col+`, updated_at FROM languages ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Language
	for rows.Next() {
		var l Language
		var at string
		if err := rows.Scan(&l.Code, &l.Name, &l.Enabled, &l.Strings, &at); err != nil {
			return nil, err
		}
		if l.UpdatedAt, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LanguageByCode returns one; ErrNotFound if it does not exist.
func LanguageByCode(ctx context.Context, q querier, code string) (*Language, error) {
	var l Language
	var at string
	err := q.QueryRowContext(ctx, `SELECT code, name, enabled, strings, updated_at FROM languages WHERE code = ?`, code).
		Scan(&l.Code, &l.Name, &l.Enabled, &l.Strings, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	l.UpdatedAt, err = ParseTime(at)
	return &l, err
}

// PutLanguage stores one.
func PutLanguage(ctx context.Context, q querier, l *Language) error {
	_, err := q.ExecContext(ctx, `INSERT INTO languages (code, name, enabled, strings, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (code) DO UPDATE SET name = excluded.name, enabled = excluded.enabled,
		strings = excluded.strings, updated_at = excluded.updated_at`,
		l.Code, l.Name, l.Enabled, l.Strings, FormatTime(l.UpdatedAt))
	return err
}

// DeleteLanguage removes one; ErrNotFound if it does not exist.
func DeleteLanguage(ctx context.Context, q querier, code string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM languages WHERE code = ?`, code)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
