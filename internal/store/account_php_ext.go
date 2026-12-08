package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// AccountPHPExt returns the extensions an account turns on and off (none: nil, nil).
func AccountPHPExt(ctx context.Context, q querier, accountID string) (enable, disable []string, err error) {
	var e, d string
	err = q.QueryRowContext(ctx, `SELECT enable, disable FROM account_php_ext WHERE account_id = ?`, accountID).Scan(&e, &d)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal([]byte(e), &enable); err != nil {
		return nil, nil, err
	}
	return enable, disable, json.Unmarshal([]byte(d), &disable)
}

// SetAccountPHPExt stores them; both empty removes the row.
func SetAccountPHPExt(ctx context.Context, q querier, accountID string, enable, disable []string) error {
	if len(enable)+len(disable) == 0 {
		_, err := q.ExecContext(ctx, `DELETE FROM account_php_ext WHERE account_id = ?`, accountID)
		return err
	}
	e, _ := json.Marshal(append([]string{}, enable...))
	d, _ := json.Marshal(append([]string{}, disable...))
	_, err := q.ExecContext(ctx, `INSERT INTO account_php_ext (account_id, enable, disable, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id) DO UPDATE SET enable = excluded.enable, disable = excluded.disable, updated_at = excluded.updated_at`,
		accountID, string(e), string(d), FormatTime(time.Now().UTC()))
	return err
}
