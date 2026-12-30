package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Statuses of an app install.
const (
	InstallInstalling = "installing"
	InstallOK         = "ok"
	InstallFailed     = "failed"
	InstallRemoving   = "removing"
)

// AppInstall is an app installed from a recipe (USR-APP-01).
type AppInstall struct {
	ID         string
	AccountID  string
	DomainID   string // "" when the domain is gone
	Recipe     string
	Version    string
	Folder     string
	URL        string
	DatabaseID string
	DBUserID   string
	Status     string
	Detail     string
	Touched    bool   // the install wrote into the folder; uninstalling empties it
	CronID     string // the cron job the installer made for it, ""
	CloneOf    string // the install it was copied from, ""
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

const appInstallColumns = `id, account_id, COALESCE(domain_id, ''), recipe, version, folder, url, COALESCE(database_id, ''), COALESCE(db_user_id, ''), status, detail, touched, cron_id, clone_of, created_at, updated_at`

func scanAppInstall(sc scanner) (*AppInstall, error) {
	var a AppInstall
	var created, updated string
	err := sc.Scan(&a.ID, &a.AccountID, &a.DomainID, &a.Recipe, &a.Version, &a.Folder, &a.URL, &a.DatabaseID, &a.DBUserID, &a.Status, &a.Detail, &a.Touched, &a.CronID, &a.CloneOf, &created, &updated)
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

// ListAppInstalls returns an account's installs, oldest first.
func ListAppInstalls(ctx context.Context, q querier, accountID string) ([]AppInstall, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+appInstallColumns+` FROM app_installs WHERE account_id = ? ORDER BY created_at, id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppInstall
	for rows.Next() {
		a, err := scanAppInstall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// AppInstallByID returns one install.
func AppInstallByID(ctx context.Context, q querier, id string) (*AppInstall, error) {
	return scanAppInstall(q.QueryRowContext(ctx, `SELECT `+appInstallColumns+` FROM app_installs WHERE id = ?`, id))
}

// InsertAppInstall adds an install; ErrConflict: the folder has one.
func InsertAppInstall(ctx context.Context, q querier, a *AppInstall) error {
	now := FormatTime(time.Now().UTC())
	_, err := q.ExecContext(ctx, `INSERT INTO app_installs (id, account_id, domain_id, recipe, version, folder, url, database_id, db_user_id, status, clone_of, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ID, a.AccountID, nullIfEmpty(a.DomainID), a.Recipe, a.Version, a.Folder, a.URL,
		nullIfEmpty(a.DatabaseID), nullIfEmpty(a.DBUserID), a.Status, a.CloneOf, now, now)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// SetAppInstallStatus records how an install, update or removal went.
func SetAppInstallStatus(ctx context.Context, q querier, id, status, detail, version string) error {
	if version != "" {
		return execOne(ctx, q, `UPDATE app_installs SET status = ?, detail = ?, version = ?, updated_at = ? WHERE id = ?`,
			status, detail, version, FormatTime(time.Now().UTC()), id)
	}
	return execOne(ctx, q, `UPDATE app_installs SET status = ?, detail = ?, updated_at = ? WHERE id = ?`, status, detail, FormatTime(time.Now().UTC()), id)
}

// SetAppInstallTouched records that the install wrote into its folder.
func SetAppInstallTouched(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `UPDATE app_installs SET touched = 1 WHERE id = ?`, id)
}

// DomainAppInstalls counts the installs on a domain.
func DomainAppInstalls(ctx context.Context, q querier, domainID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_installs WHERE domain_id = ?`, domainID).Scan(&n)
	return n, err
}

// SetAppInstallCron records the cron job made for an install.
func SetAppInstallCron(ctx context.Context, q querier, id, cronID string) error {
	return execOne(ctx, q, `UPDATE app_installs SET cron_id = ? WHERE id = ?`, cronID, id)
}

// DeleteAppInstall forgets an install.
func DeleteAppInstall(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `DELETE FROM app_installs WHERE id = ?`, id)
}
