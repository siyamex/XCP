package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DomainPHP is a domain's own PHP version and php.ini values.
type DomainPHP struct {
	Version string
	Ini     map[string]string
}

// DomainPHPOf returns a domain's PHP choice; the zero value without one.
func (db *DB) DomainPHPOf(ctx context.Context, domainID string) (DomainPHP, error) {
	var p DomainPHP
	var ini string
	err := db.R.QueryRowContext(ctx, `SELECT version, ini FROM domain_php WHERE domain_id = ?`, domainID).Scan(&p.Version, &ini)
	if errors.Is(err, sql.ErrNoRows) {
		return DomainPHP{Ini: map[string]string{}}, nil
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal([]byte(ini), &p.Ini)
}

// SetDomainPHP saves a domain's PHP choice; an empty one is removed.
func SetDomainPHP(ctx context.Context, q querier, domainID string, p DomainPHP) error {
	if p.Version == "" && len(p.Ini) == 0 {
		_, err := q.ExecContext(ctx, `DELETE FROM domain_php WHERE domain_id = ?`, domainID)
		return err
	}
	ini, err := json.Marshal(p.Ini)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO domain_php (domain_id, version, ini, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (domain_id) DO UPDATE SET version = excluded.version, ini = excluded.ini, updated_at = excluded.updated_at`,
		domainID, p.Version, string(ini), FormatTime(time.Now()))
	return err
}

// AccountDomainPHP returns the PHP choices of an account's domains, by domain ID.
func (db *DB) AccountDomainPHP(ctx context.Context, accountID string) (map[string]DomainPHP, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT p.domain_id, p.version, p.ini FROM domain_php p
		JOIN domains d ON d.id = p.domain_id WHERE d.account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DomainPHP{}
	for rows.Next() {
		var id, ini string
		var p DomainPHP
		if err := rows.Scan(&id, &p.Version, &ini); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(ini), &p.Ini); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}
