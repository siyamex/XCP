package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Scopes of custom Apache directives (ADM-WEB-03).
const (
	IncludeAccount = "account"
	IncludeDomain  = "domain"
)

func includeTable(scope string) string {
	if scope == IncludeAccount {
		return "account_web_includes"
	}
	return "domain_web_includes"
}

func includeKey(scope string) string {
	if scope == IncludeAccount {
		return "account_id"
	}
	return "domain_id"
}

// WebInclude returns the custom directives of an account or a domain; ""
// when there are none.
func WebInclude(ctx context.Context, q querier, scope, id string) (string, error) {
	var c string
	err := q.QueryRowContext(ctx, `SELECT content FROM `+includeTable(scope)+` WHERE `+includeKey(scope)+` = ?`, id).Scan(&c) //nolint:gosec // G202: fixed table names
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return c, err
}

// SetWebInclude saves the custom directives of an account or a domain; ""
// removes them.
func SetWebInclude(ctx context.Context, q querier, scope, id, content string, t time.Time) error {
	if content == "" {
		_, err := q.ExecContext(ctx, `DELETE FROM `+includeTable(scope)+` WHERE `+includeKey(scope)+` = ?`, id) //nolint:gosec // G202: fixed table names
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO `+includeTable(scope)+` (`+includeKey(scope)+`, content, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (`+includeKey(scope)+`) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`, id, content, FormatTime(t)) //nolint:gosec // G202: fixed table names
	return err
}

// AccountWebIncludes returns an account's custom directives and its
// domains', by domain id.
func AccountWebIncludes(ctx context.Context, q querier, accountID string) (string, map[string]string, error) {
	acct, err := WebInclude(ctx, q, IncludeAccount, accountID)
	if err != nil {
		return "", nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT i.domain_id, i.content FROM domain_web_includes i
		JOIN domains d ON d.id = i.domain_id WHERE d.account_id = ?`, accountID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, c string
		if err := rows.Scan(&id, &c); err != nil {
			return "", nil, err
		}
		out[id] = c
	}
	return acct, out, rows.Err()
}
