package store

import (
	"context"
	"encoding/json"
)

// DomainWAF is a domain's firewall setting (ADR-0064).
type DomainWAF struct {
	Mode     string // "", on, detect or off; "" follows the server
	Disabled []int  // CRS rules switched off
}

// AccountDomainWAF returns the firewall settings of an account's domains, by domain ID.
func AccountDomainWAF(ctx context.Context, q querier, accountID string) (map[string]DomainWAF, error) {
	rows, err := q.QueryContext(ctx, `SELECT w.domain_id, w.mode, w.disabled FROM domain_waf w
		JOIN domains d ON d.id = w.domain_id WHERE d.account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DomainWAF{}
	for rows.Next() {
		var id, mode, disabled string
		if err := rows.Scan(&id, &mode, &disabled); err != nil {
			return nil, err
		}
		w := DomainWAF{Mode: mode}
		if err := json.Unmarshal([]byte(disabled), &w.Disabled); err != nil {
			return nil, err
		}
		out[id] = w
	}
	return out, rows.Err()
}

// SetDomainWAF stores a domain's firewall setting.
func SetDomainWAF(ctx context.Context, q querier, domainID string, w DomainWAF) error {
	if w.Disabled == nil {
		w.Disabled = []int{}
	}
	b, err := json.Marshal(w.Disabled)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO domain_waf (domain_id, mode, disabled) VALUES (?, ?, ?)
		ON CONFLICT (domain_id) DO UPDATE SET mode = excluded.mode, disabled = excluded.disabled`, domainID, w.Mode, string(b))
	return err
}
