package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// WebApp is a Node.js or Python app of an account (USR-APP-03, 04).
type WebApp struct {
	ID        string
	AccountID string
	DomainID  string
	Kind      string
	Mode      string
	Root      string
	Entry     string
	Port      int
	EnvEnc    []byte
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

const webAppColumns = `id, account_id, domain_id, kind, mode, root, entry, port, env_enc, enabled, created_at, updated_at`

func scanWebApp(sc scanner) (*WebApp, error) {
	var a WebApp
	var created, updated string
	err := sc.Scan(&a.ID, &a.AccountID, &a.DomainID, &a.Kind, &a.Mode, &a.Root, &a.Entry, &a.Port, &a.EnvEnc, &a.Enabled, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [2]error
	a.CreatedAt, errs[0] = ParseTime(created)
	a.UpdatedAt, errs[1] = ParseTime(updated)
	return &a, errors.Join(errs[:]...)
}

// ListWebApps returns an account's apps, oldest first.
func ListWebApps(ctx context.Context, q querier, accountID string) ([]WebApp, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+webAppColumns+` FROM web_apps WHERE account_id = ? ORDER BY created_at, id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebApp
	for rows.Next() {
		a, err := scanWebApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// WebAppByID returns one app.
func WebAppByID(ctx context.Context, q querier, id string) (*WebApp, error) {
	return scanWebApp(q.QueryRowContext(ctx, `SELECT `+webAppColumns+` FROM web_apps WHERE id = ?`, id))
}

// FreeAppPort returns the lowest port no app has, from min to max; 0: none.
func FreeAppPort(ctx context.Context, q querier, minPort, maxPort int) (int, error) {
	rows, err := q.QueryContext(ctx, `SELECT port FROM web_apps ORDER BY port`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	next := minPort
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return 0, err
		}
		if p > next {
			break
		}
		if p == next {
			next++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if next > maxPort {
		return 0, nil
	}
	return next, nil
}

// InsertWebApp adds an app; ErrConflict: the domain has one, or the port is taken.
func InsertWebApp(ctx context.Context, q querier, a *WebApp) error {
	now := FormatTime(time.Now().UTC())
	_, err := q.ExecContext(ctx, `INSERT INTO web_apps (id, account_id, domain_id, kind, mode, root, entry, port, env_enc, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ID, a.AccountID, a.DomainID, a.Kind, a.Mode, a.Root, a.Entry, a.Port, a.EnvEnc, a.Enabled, now, now)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// UpdateWebApp saves an app's settings.
func UpdateWebApp(ctx context.Context, q querier, a *WebApp) error {
	return execOne(ctx, q, `UPDATE web_apps SET mode = ?, root = ?, entry = ?, env_enc = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		a.Mode, a.Root, a.Entry, a.EnvEnc, a.Enabled, FormatTime(time.Now().UTC()), a.ID)
}

// DeleteWebApp removes an app.
func DeleteWebApp(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `DELETE FROM web_apps WHERE id = ?`, id)
}

// HomePagePort is where the panel answers with a provider's home page (site.Addr, ADR-0247).
const HomePagePort = 880

// AccountAppPorts maps an account's domains that have an app, or show a provider's home page, to the port that answers.
func AccountAppPorts(ctx context.Context, q querier, accountID string) (map[string]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT domain_id, port FROM web_apps WHERE account_id = ?1
		UNION ALL SELECT d.id, ?2 FROM provider_sites s JOIN domains d ON d.id = s.domain_id WHERE d.account_id = ?1 AND s.enabled = 1`, accountID, HomePagePort)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var d string
		var p int
		if err := rows.Scan(&d, &p); err != nil {
			return nil, err
		}
		out[d] = p
	}
	return out, rows.Err()
}
